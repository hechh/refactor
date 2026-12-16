package admin

// 本文件定义 admin 模块的权威事务、锁后当前读快照和事务内审计边界。
// 调用方只能在 withTenantTx 回调内使用 tenantTx；飞书、Redis 等外部 I/O 必须在进入本边界前完成，
// 不能在持有租户写锁时等待外部服务。生产实现用 MySQL 租户串行化记录行锁序列化控制面写入；
// 进程内测试替身只验证调用顺序、提交/回滚和失败传播，不能视为 MySQL 行锁、隔离级别或吞吐已验证。

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_TABLE_TENANT_SERIALIZATIONS = "admin_tenant_serializations"
	_TABLE_ACCOUNTS              = "admin_accounts"
	_TABLE_ROLE_GROUPS           = "admin_role_groups"
	_TABLE_GROUP_PERMISSIONS     = "admin_group_permissions"
	_TABLE_GROUP_MEMBERS         = "admin_group_members"
	_TABLE_GROUP_DELEGATES       = "admin_group_delegates"
	_TABLE_SESSIONS              = "admin_sessions"
	_TABLE_SECURITY_STATES       = "admin_security_states"
	_TABLE_SECURITY_EVIDENCE     = "admin_security_evidence"
	_TABLE_AUDITS                = "admin_audits"
)

var (
	// errCommitOutcomeUnknown 表示提交是否生效无法确定；调用方不得自动重试或再次写入。
	errCommitOutcomeUnknown = errors.New("租户事务提交结果未知")
	// errAuditRequired 表示人工写入在提交前没有成功追加同事务审计。
	errAuditRequired = errors.New("人工写入缺少同事务成功审计")
	// errAuditOutsideTx 表示审计追加发生在本事务回调已经结束之后，或事务句柄为空。
	errAuditOutsideTx = errors.New("审计写入不在有效的租户事务内")
)

// dbTime 在 SQL 边界把 protobuf 的 UTC Unix 微秒 int64 与迁移的 DATETIME(6) 互转。
// 零值表示可空时间写 NULL、读回 0；非零时间以 UTC time.Time 绑定，读取保留微秒精度。
type dbTime int64

var (
	_ driver.Valuer = dbTime(0)
	_ sql.Scanner   = (*dbTime)(nil)
)

// Value 把微秒转成 UTC time.Time，避免把 16 位微秒整数直接绑定到 DATETIME 列。
func (t dbTime) Value() (driver.Value, error) {
	if t == 0 {
		return nil, nil
	}
	if t < 0 {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "SQL DATETIME 不能为负数微秒")
	}
	return time.UnixMicro(int64(t)).UTC(), nil
}

// Scan 接住驱动返回的 DATETIME 值（time.Time、MySQL 文本字节或 SQLite 时间文本）并还原为 UTC 微秒。
func (t *dbTime) Scan(src any) error {
	if src == nil {
		*t = 0
		return nil
	}
	parsed, err := parseDBTime(src)
	if err != nil {
		return err
	}
	*t = dbTime(parsed.UTC().UnixMicro())
	return nil
}

// parseDBTime 解析 SQL DATETIME(6) 的各种驱动返回形态；无时区文本按迁移约定视为 UTC。
func parseDBTime(src any) (time.Time, error) {
	switch value := src.(type) {
	case time.Time:
		return value, nil
	case []byte:
		return parseDBTimeText(string(value))
	case string:
		return parseDBTimeText(value)
	default:
		return time.Time{}, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取 SQL DATETIME 失败: 不支持的类型 %T", src)
	}
}

// parseDBTimeText 依次尝试带时区的 Go/SQLite 文本和无时区的 MySQL DATETIME(6) 文本。
func parseDBTimeText(text string) (time.Time, error) {
	for _, layout := range [...]string{
		"2006-01-02 15:04:05.999999999 -0700 MST",
		time.RFC3339Nano,
	} {
		if parsed, err := time.Parse(layout, text); err == nil {
			return parsed, nil
		}
	}
	for _, layout := range [...]string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
	} {
		if parsed, err := time.ParseInLocation(layout, text, time.UTC); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, uerror.Errorf(pb.ErrorCode_INTERNAL, "解析 SQL DATETIME 失败: %q", text)
}

// accountRow 是 accounts 的 SQL 扫描行，时间列经 dbTime 与 protobuf 的微秒整数互转。
type accountRow struct {
	Id                   string
	TenantKey            string
	UnionId              string
	Name                 string
	AvatarUrl            string
	Department           string
	JobTitle             string
	ManuallyDisabled     bool
	QualificationState   pb.AdminQualificationState
	SuperAdminState      pb.AdminSuperAdminState
	LastVerifiedAt       dbTime
	EvidenceVersion      uint64
	AccountGeneration    uint64
	SuperAdminGeneration uint64
	BindingVersion       uint64
	CreatedAt            dbTime
	UpdatedAt            dbTime
}

// toModel 把 SQL 行转换成 protobuf 持久化模型，时间字段仍然是 UTC Unix 微秒。
func (r *accountRow) toModel() *pb.AdminAccountModel {
	return &pb.AdminAccountModel{
		Id:                   r.Id,
		TenantKey:            r.TenantKey,
		UnionId:              r.UnionId,
		Name:                 r.Name,
		AvatarUrl:            r.AvatarUrl,
		Department:           r.Department,
		JobTitle:             r.JobTitle,
		ManuallyDisabled:     r.ManuallyDisabled,
		QualificationState:   r.QualificationState,
		SuperAdminState:      r.SuperAdminState,
		LastVerifiedAt:       int64(r.LastVerifiedAt),
		EvidenceVersion:      r.EvidenceVersion,
		AccountGeneration:    r.AccountGeneration,
		SuperAdminGeneration: r.SuperAdminGeneration,
		BindingVersion:       r.BindingVersion,
		CreatedAt:            int64(r.CreatedAt),
		UpdatedAt:            int64(r.UpdatedAt),
	}
}

// roleGroupRow 是 role_groups 的 SQL 扫描行。
type roleGroupRow struct {
	Id                string
	TenantKey         string
	Name              string
	BuiltinKey        string
	Enabled           bool
	PermissionVersion uint64
	DelegationVersion uint64
	CreatedAt         dbTime
	UpdatedAt         dbTime
}

// toModel 把 SQL 行转换成 protobuf 角色组模型。
func (r *roleGroupRow) toModel() *pb.AdminRoleGroupModel {
	return &pb.AdminRoleGroupModel{
		Id:                r.Id,
		TenantKey:         r.TenantKey,
		Name:              r.Name,
		BuiltinKey:        r.BuiltinKey,
		Enabled:           r.Enabled,
		PermissionVersion: r.PermissionVersion,
		DelegationVersion: r.DelegationVersion,
		CreatedAt:         int64(r.CreatedAt),
		UpdatedAt:         int64(r.UpdatedAt),
	}
}

// groupPermissionRow 是 group_permissions 的 SQL 扫描行。
type groupPermissionRow struct {
	TenantKey    string
	GroupId      string
	PermissionId string
	CreatedAt    dbTime
}

// toModel 把 SQL 行转换成 protobuf 权限项模型。
func (r *groupPermissionRow) toModel() *pb.AdminGroupPermissionModel {
	return &pb.AdminGroupPermissionModel{
		TenantKey:    r.TenantKey,
		GroupId:      r.GroupId,
		PermissionId: r.PermissionId,
		CreatedAt:    int64(r.CreatedAt),
	}
}

// groupMemberRow 是 group_members 的 SQL 扫描行。
type groupMemberRow struct {
	TenantKey string
	GroupId   string
	AccountId string
	CreatedAt dbTime
}

// toModel 把 SQL 行转换成 protobuf 成员绑定模型。
func (r *groupMemberRow) toModel() *pb.AdminGroupMemberModel {
	return &pb.AdminGroupMemberModel{
		TenantKey: r.TenantKey,
		GroupId:   r.GroupId,
		AccountId: r.AccountId,
		CreatedAt: int64(r.CreatedAt),
	}
}

// groupDelegateRow 是 group_delegates 的 SQL 扫描行。
type groupDelegateRow struct {
	TenantKey string
	GroupId   string
	AccountId string
	CreatedAt dbTime
}

// toModel 把 SQL 行转换成 protobuf 委派模型。
func (r *groupDelegateRow) toModel() *pb.AdminGroupDelegateModel {
	return &pb.AdminGroupDelegateModel{
		TenantKey: r.TenantKey,
		GroupId:   r.GroupId,
		AccountId: r.AccountId,
		CreatedAt: int64(r.CreatedAt),
	}
}

// sessionRow 是 sessions 的 SQL 扫描行；可空吊销和轮换时间使用 dbTime 的零值表示 NULL。
type sessionRow struct {
	SessionId               string
	TenantKey               string
	AccountId               string
	FirstLoginAt            dbTime
	LastQualifiedActivityAt dbTime
	AbsoluteExpiresAt       dbTime
	RevokedAt               dbTime
	RevokeReason            string
	AccountGeneration       uint64
	SuperAdminGeneration    uint64
	SecurityGeneration      uint64
	CurrentAccessDigest     []byte
	AccessExpiresAt         dbTime
	CurrentRefreshDigest    []byte
	RefreshRotatedAt        dbTime
	CreatedAt               dbTime
	UpdatedAt               dbTime
}

// toModel 把 SQL 行转换成 protobuf 会话模型并保留可空时间语义。
func (r *sessionRow) toModel() *pb.AdminSessionModel {
	return &pb.AdminSessionModel{
		SessionId:               r.SessionId,
		TenantKey:               r.TenantKey,
		AccountId:               r.AccountId,
		FirstLoginAt:            int64(r.FirstLoginAt),
		LastQualifiedActivityAt: int64(r.LastQualifiedActivityAt),
		AbsoluteExpiresAt:       int64(r.AbsoluteExpiresAt),
		RevokedAt:               int64(r.RevokedAt),
		RevokeReason:            r.RevokeReason,
		AccountGeneration:       r.AccountGeneration,
		SuperAdminGeneration:    r.SuperAdminGeneration,
		SecurityGeneration:      r.SecurityGeneration,
		CurrentAccessDigest:     r.CurrentAccessDigest,
		AccessExpiresAt:         int64(r.AccessExpiresAt),
		CurrentRefreshDigest:    r.CurrentRefreshDigest,
		RefreshRotatedAt:        int64(r.RefreshRotatedAt),
		CreatedAt:               int64(r.CreatedAt),
		UpdatedAt:               int64(r.UpdatedAt),
	}
}

// securityStateRow 是 security_states 的 SQL 扫描行。
type securityStateRow struct {
	TenantKey          string
	SecurityGeneration uint64
	ClosedAt           dbTime
	CreatedAt          dbTime
	UpdatedAt          dbTime
}

// toModel 把 SQL 行转换成 protobuf 安全门状态模型。
func (r *securityStateRow) toModel() *pb.AdminSecurityStateModel {
	return &pb.AdminSecurityStateModel{
		TenantKey:          r.TenantKey,
		SecurityGeneration: r.SecurityGeneration,
		ClosedAt:           int64(r.ClosedAt),
		CreatedAt:          int64(r.CreatedAt),
		UpdatedAt:          int64(r.UpdatedAt),
	}
}

// securityEvidenceRow 是 security_evidence 的 SQL 扫描行。
type securityEvidenceRow struct {
	TenantKey                string
	SubjectType              pb.AdminSecuritySubjectType
	SubjectId                string
	SecurityGeneration       uint64
	AcceptsTraffic           bool
	RejectsOldCredentials    bool
	CanReverifyQualification bool
	ObservedAt               dbTime
	CreatedAt                dbTime
	UpdatedAt                dbTime
}

// toModel 把 SQL 行转换成 protobuf 安全证据模型。
func (r *securityEvidenceRow) toModel() *pb.AdminSecurityEvidenceModel {
	return &pb.AdminSecurityEvidenceModel{
		TenantKey:                r.TenantKey,
		SubjectType:              r.SubjectType,
		SubjectId:                r.SubjectId,
		SecurityGeneration:       r.SecurityGeneration,
		AcceptsTraffic:           r.AcceptsTraffic,
		RejectsOldCredentials:    r.RejectsOldCredentials,
		CanReverifyQualification: r.CanReverifyQualification,
		ObservedAt:               int64(r.ObservedAt),
		CreatedAt:                int64(r.CreatedAt),
		UpdatedAt:                int64(r.UpdatedAt),
	}
}

// auditRow 是 audits 的 SQL 读写行；发生时间经 dbTime 以 time.Time 绑定和扫描。
type auditRow struct {
	Id             string
	TenantKey      string
	Source         string
	ActorType      string
	ActorId        string
	Action         string
	TargetType     string
	TargetId       string
	BeforeSnapshot string
	AfterSnapshot  string
	OccurredAt     dbTime
	TraceId        string
}

// auditRowFromModel 把已验证的 protobuf 审计模型转换成 SQL 写入行。
func auditRowFromModel(audit *pb.AdminAuditModel) auditRow {
	return auditRow{
		Id:             audit.Id,
		TenantKey:      audit.TenantKey,
		Source:         audit.Source,
		ActorType:      audit.ActorType,
		ActorId:        audit.ActorId,
		Action:         audit.Action,
		TargetType:     audit.TargetType,
		TargetId:       audit.TargetId,
		BeforeSnapshot: audit.BeforeSnapshot,
		AfterSnapshot:  audit.AfterSnapshot,
		OccurredAt:     dbTime(audit.OccurredAt),
		TraceId:        audit.TraceId,
	}
}

// toModel 把 SQL 审计行转换成 protobuf 模型，与 auditRowFromModel 保持字段一一对应。
func (r *auditRow) toModel() *pb.AdminAuditModel {
	return &pb.AdminAuditModel{
		Id:             r.Id,
		TenantKey:      r.TenantKey,
		Source:         r.Source,
		ActorType:      r.ActorType,
		ActorId:        r.ActorId,
		Action:         r.Action,
		TargetType:     r.TargetType,
		TargetId:       r.TargetId,
		BeforeSnapshot: r.BeforeSnapshot,
		AfterSnapshot:  r.AfterSnapshot,
		OccurredAt:     int64(r.OccurredAt),
		TraceId:        r.TraceId,
	}
}

// tenantSerializationRow 是 tenant_serializations 的 SQL 读写行。
type tenantSerializationRow struct {
	TenantKey string
	CreatedAt dbTime
}

// AuthoritativeSnapshot 是一次权威读取得的租户控制面事实，只在所属事务或只读快照内有效。
// 它只承载授权、会话和安全门判定所需的权威记录，不得由中间件快照或 Redis 副本填充。
type AuthoritativeSnapshot struct {
	TenantKey        string                           // 本次权威读所属租户
	ReadAt           time.Time                        // 锁后重读使用的受控 UTC 时间
	Accounts         []*pb.AdminAccountModel          // 租户内全部账号
	RoleGroups       []*pb.AdminRoleGroupModel        // 租户内全部角色组
	GroupPermissions []*pb.AdminGroupPermissionModel  // 角色组权限项
	GroupMembers     []*pb.AdminGroupMemberModel      // 账号与角色组的成员绑定
	GroupDelegates   []*pb.AdminGroupDelegateModel    // 「谁可分配」委派名单
	Sessions         []*pb.AdminSessionModel          // 服务端会话账本
	SecurityStates   []*pb.AdminSecurityStateModel    // 安全门关闭代次状态
	SecurityEvidence []*pb.AdminSecurityEvidenceModel // 写端和实例的安全代次证据
}

// ITenantTransaction 是 withTenantTx 驱动的底层租户事务原语；它不承载业务规则。
// 生产实现绑定 MySQL/GORM，测试实现使用进程内暂存状态。
type ITenantTransaction interface {
	// LockTenant 在事务内确保 tenantKey 的串行化记录存在并取得其行锁。
	LockTenant(ctx context.Context, tenantKey string, at time.Time) error
	// ReadAuthoritative 在同一事务内重读权威状态；写事务使用当前读，只读快照使用同一一致性视图。
	ReadAuthoritative(ctx context.Context, tenantKey string, at time.Time) (*AuthoritativeSnapshot, error)
	// AppendAudit 在当前事务内追加一条审计记录；失败必须使调用方回滚整个事务。
	AppendAudit(ctx context.Context, audit *pb.AdminAuditModel) error
	// Commit 提交事务；返回错误时结果可能未知，调用方不得自动重试。
	Commit(ctx context.Context) error
	// Rollback 回滚事务；只用于尚未尝试提交的路径。
	Rollback(ctx context.Context) error
}

// ITenantTransactionOpener 开启租户事务；生产实现绑定 GORM 主写端连接，测试可注入进程内替身。
type ITenantTransactionOpener interface {
	// BeginTenantTransaction 开启写事务或只读快照事务，由调用方负责提交或回滚。
	BeginTenantTransaction(ctx context.Context, readOnly bool) (ITenantTransaction, error)
}

// adminStore 是 admin 模块的权威事务入口，now 注入受控时钟。
type adminStore struct {
	opener ITenantTransactionOpener // 事务开启器：生产为 GORM，测试为进程内替身
	now    func() time.Time         // 事务读取和审计时间使用的受控时钟
}

// newAdminStore 用显式事务开启器和时钟创建事务入口；依赖为空时拒绝构造。
func newAdminStore(opener ITenantTransactionOpener, now func() time.Time) (*adminStore, error) {
	if opener == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建 admin 权威事务入口失败: 事务开启器未配置")
	}
	if now == nil {
		now = time.Now
	}
	return &adminStore{opener: opener, now: now}, nil
}

// newGormAdminStore 用 GORM 数据库句柄创建入口；db 必须来自主写端连接池。
func newGormAdminStore(db *gorm.DB, now func() time.Time) (*adminStore, error) {
	if db == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建 admin 权威事务入口失败: 数据库句柄未配置")
	}
	return newAdminStore(&GormTenantTransactionOpener{db: db}, now)
}

// tenantTx 是一次权威事务回调唯一可用的句柄；closed 之后同一句柄不得再追加审计。
type tenantTx struct {
	backend      ITenantTransaction     // 承载当前事务的底层原语
	tenant       string                 // 事务锁定的租户
	snapshot     *AuthoritativeSnapshot // 取锁后以当前读取得的权威快照
	readAt       time.Time              // 本次事务使用的受控 UTC 时间
	auditCount   int                    // 本事务内成功追加的审计条数
	requireAudit bool                   // 人工写入要求成功审计后才能提交
	closed       bool                   // 回调结束后审计入口关闭
}

// withTenantTx 在单一事务中完成租户串行化行锁、锁后当前读和业务回调，并只提交一次。
// 回调返回非 nil 错误时整笔回滚；提交返回错误时保留结果未知语义，不自动重试、不再次写入。
// 回调在事务持锁期间同步执行，不得等待飞书、Redis 等外部网络 I/O。
func (s *adminStore) withTenantTx(
	ctx context.Context,
	tenant string,
	fn func(context.Context, *tenantTx) error,
) error {
	ctx = nonNilContext(ctx)
	if err := validateTenant(tenant); err != nil {
		return err
	}
	if fn == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "租户事务回调不能为空")
	}
	if err := ctx.Err(); err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "开启租户事务失败: %w", err)
	}
	readAt := s.readTime()
	if readAt.IsZero() {
		return uerror.New(pb.ErrorCode_INTERNAL, "开启租户事务失败: 受控时钟返回零值")
	}
	backend, snapshot, err := s.beginLockedTenantTx(ctx, tenant, readAt)
	if err != nil {
		return err
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		// 回调 panic 时正常返回路径不存在，仍必须回滚已取得的资源；回滚错误不能覆盖原始 panic。
		_ = backend.Rollback(context.WithoutCancel(ctx))
	}()

	handle := &tenantTx{
		backend:  backend,
		tenant:   tenant,
		snapshot: snapshot,
		readAt:   readAt,
	}
	defer func() { handle.closed = true }()
	callErr := fn(ctx, handle)
	handle.closed = true
	if callErr != nil {
		finished = true
		return rollbackTenantTx(ctx, backend, callErr)
	}
	if handle.requireAudit && handle.auditCount == 0 {
		finished = true
		return rollbackTenantTx(
			ctx,
			backend,
			uerror.Errorf(pb.ErrorCode_INTERNAL, "人工写入必须追加同事务审计: %w", errAuditRequired),
		)
	}

	// 从准备提交起不再回滚：提交报错代表结果未知，回滚或补写都可能掩盖已生效的事实。
	finished = true
	if commitErr := backend.Commit(ctx); commitErr != nil {
		return uerror.Errorf(
			pb.ErrorCode_INTERNAL,
			"提交租户事务结果未知: %w",
			errors.Join(errCommitOutcomeUnknown, commitErr),
		)
	}
	return nil
}

// withAuditedTenantTx 是人工管理写入的强制审计边界：回调返回 nil 但未成功追加审计时整笔回滚。
func (s *adminStore) withAuditedTenantTx(
	ctx context.Context,
	tenant string,
	fn func(context.Context, *tenantTx) error,
) error {
	return s.withTenantTx(ctx, tenant, func(ctx context.Context, tx *tenantTx) error {
		tx.requireAudit = true
		return fn(ctx, tx)
	})
}

// beginLockedTenantTx 开启写事务、取得租户串行化记录的行锁，再以当前读重读权威快照。
func (s *adminStore) beginLockedTenantTx(
	ctx context.Context,
	tenant string,
	readAt time.Time,
) (ITenantTransaction, *AuthoritativeSnapshot, error) {
	backend, err := s.opener.BeginTenantTransaction(ctx, false)
	if err != nil {
		return nil, nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "开启租户事务失败: %w", err)
	}
	if backend == nil {
		return nil, nil, uerror.New(pb.ErrorCode_INTERNAL, "开启租户事务失败: 事务开启器返回空事务")
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		// 该辅助函数内发生 panic 时仍需回滚；回滚错误不能覆盖原始 panic。
		_ = backend.Rollback(context.WithoutCancel(ctx))
	}()

	if err := backend.LockTenant(ctx, tenant, readAt); err != nil {
		finished = true
		return nil, nil, rollbackTenantTx(
			ctx,
			backend,
			uerror.Errorf(pb.ErrorCode_INTERNAL, "获取租户写锁失败: %w", err),
		)
	}
	snapshot, err := backend.ReadAuthoritative(ctx, tenant, readAt)
	if err != nil {
		finished = true
		return nil, nil, rollbackTenantTx(
			ctx,
			backend,
			uerror.Errorf(pb.ErrorCode_INTERNAL, "锁后重读权威状态失败: %w", err),
		)
	}
	if err := validateAuthoritativeSnapshot(snapshot, tenant, readAt); err != nil {
		finished = true
		return nil, nil, rollbackTenantTx(ctx, backend, err)
	}
	finished = true
	return backend, snapshot, nil
}

// withTenantReadSnapshot 在一个只读事务中读取同一权威快照，供普通读取完成会话、栅栏与权限判定。
// 快照不得跨事务复用；只读事务以回滚结束，不提交任何写入。
func (s *adminStore) withTenantReadSnapshot(
	ctx context.Context,
	tenant string,
	fn func(context.Context, *AuthoritativeSnapshot) error,
) error {
	ctx = nonNilContext(ctx)
	if err := validateTenant(tenant); err != nil {
		return err
	}
	if fn == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "租户只读快照回调不能为空")
	}
	if err := ctx.Err(); err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "开启租户只读快照失败: %w", err)
	}
	readAt := s.readTime()
	if readAt.IsZero() {
		return uerror.New(pb.ErrorCode_INTERNAL, "开启租户只读快照失败: 受控时钟返回零值")
	}
	backend, err := s.opener.BeginTenantTransaction(ctx, true)
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "开启租户只读快照失败: %w", err)
	}
	if backend == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "开启租户只读快照失败: 事务开启器返回空事务")
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		// 回调 panic 时仍必须结束只读事务；回滚错误不能覆盖原始 panic。
		_ = backend.Rollback(context.WithoutCancel(ctx))
	}()

	snapshot, err := backend.ReadAuthoritative(ctx, tenant, readAt)
	if err != nil {
		finished = true
		return rollbackTenantTx(
			ctx,
			backend,
			uerror.Errorf(pb.ErrorCode_INTERNAL, "读取租户只读快照失败: %w", err),
		)
	}
	if err := validateAuthoritativeSnapshot(snapshot, tenant, readAt); err != nil {
		finished = true
		return rollbackTenantTx(ctx, backend, err)
	}

	callErr := fn(ctx, snapshot)
	finished = true
	if callErr != nil {
		return rollbackTenantTx(ctx, backend, callErr)
	}
	if rollbackErr := backend.Rollback(ctx); rollbackErr != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "结束租户只读快照失败: %w", rollbackErr)
	}
	return nil
}

// appendAudit 校验审计记录并在当前事务内写入；只有成功写入后才计入人工审计要求。
func (tx *tenantTx) appendAudit(ctx context.Context, audit *pb.AdminAuditModel) error {
	if tx == nil || tx.backend == nil || tx.closed {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %w", errAuditOutsideTx)
	}
	if err := tx.validateAudit(audit); err != nil {
		return err
	}
	if err := tx.backend.AppendAudit(nonNilContext(ctx), audit); err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %w", err)
	}
	tx.auditCount++
	return nil
}

// validateAudit 在写入前拒绝缺失契约字段、跨租户记录和可能携带凭证或原始声明的快照。
func (tx *tenantTx) validateAudit(audit *pb.AdminAuditModel) error {
	if audit == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "追加审计失败: 审计记录不能为空")
	}
	if audit.TenantKey != tx.tenant {
		return uerror.New(pb.ErrorCode_INTERNAL, "追加审计失败: 审计租户与事务租户不一致")
	}
	if !isOpaqueHexID(audit.Id) {
		return uerror.New(pb.ErrorCode_INTERNAL, "追加审计失败: 审计 ID 必须是 32 位小写十六进制值")
	}
	required := [...]struct {
		name  string
		value string
	}{
		{name: "来源", value: audit.Source},
		{name: "操作人类型", value: audit.ActorType},
		{name: "操作人 ID", value: audit.ActorId},
		{name: "动作", value: audit.Action},
		{name: "目标类型", value: audit.TargetType},
		{name: "目标 ID", value: audit.TargetId},
	}
	for _, field := range required {
		if strings.TrimSpace(field.value) == "" {
			return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %s不能为空", field.name)
		}
	}
	if audit.OccurredAt == 0 {
		audit.OccurredAt = tx.readAt.UnixMicro()
	}
	if audit.OccurredAt <= 0 {
		return uerror.New(pb.ErrorCode_INTERNAL, "追加审计失败: 发生时间必须为正数")
	}
	if err := validateAuditSnapshot("before_snapshot", audit.BeforeSnapshot); err != nil {
		return err
	}
	return validateAuditSnapshot("after_snapshot", audit.AfterSnapshot)
}

// isOpaqueHexID 判断服务端内部 ID 是否符合 32 位小写十六进制约定。
func isOpaqueHexID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for index := 0; index < len(value); index++ {
		char := value[index]
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
			return false
		}
	}
	return true
}

// validateAuditSnapshot 要求非空快照是 UTF-8 JSON 对象，且任何嵌套层都不含凭证、密钥或原始身份声明字段。
func validateAuditSnapshot(name, snapshot string) error {
	if snapshot == "" {
		return nil
	}
	if !utf8.ValidString(snapshot) {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %s 不是有效 UTF-8", name)
	}
	var value any
	if err := json.Unmarshal([]byte(snapshot), &value); err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %s 不是有效 JSON: %w", name, err)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %s 必须是 JSON 对象", name)
	}
	if key := forbiddenAuditSnapshotKey(object); key != "" {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "追加审计失败: %s 包含不允许落库的字段 %q", name, key)
	}
	return nil
}

// forbiddenAuditSnapshotKey 递归查找不允许写入审计快照的敏感字段名，返回第一个命中的原始键。
func forbiddenAuditSnapshotKey(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if isForbiddenAuditSnapshotField(key) {
				return key
			}
			if found := forbiddenAuditSnapshotKey(child); found != "" {
				return found
			}
		}
	case []any:
		for _, child := range typed {
			if found := forbiddenAuditSnapshotKey(child); found != "" {
				return found
			}
		}
	}
	return ""
}

// isForbiddenAuditSnapshotField 按字段名识别凭证、密钥、cookie、签名和原始身份声明等敏感载荷。
func isForbiddenAuditSnapshotField(field string) bool {
	lower := strings.ToLower(field)
	for _, marker := range [...]string{
		"password", "passwd", "secret", "token", "credential", "authorization",
		"cookie", "signature", "private_key", "claim", "raw_body", "raw_callback",
		"encrypt_key", "login_result_id", "raw_identity",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// validateAuthoritativeSnapshot 校验后端返回的快照确实绑定本次租户和受控读取时间。
func validateAuthoritativeSnapshot(snapshot *AuthoritativeSnapshot, tenant string, readAt time.Time) error {
	if snapshot == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "权威快照为空")
	}
	if snapshot.TenantKey != tenant {
		return uerror.New(pb.ErrorCode_INTERNAL, "权威快照租户与事务租户不一致")
	}
	if !snapshot.ReadAt.Equal(readAt) {
		return uerror.New(pb.ErrorCode_INTERNAL, "权威快照读取时间与事务时钟不一致")
	}
	return nil
}

// validateTenant 拒绝空白租户键，避免所有租户共用同一条串行化记录。
func validateTenant(tenant string) error {
	if strings.TrimSpace(tenant) == "" {
		return uerror.New(pb.ErrorCode_INTERNAL, "租户标识不能为空")
	}
	return nil
}

// readTime 返回 UTC 微秒精度的受控事务时间，与 MySQL DATETIME(6) 精度一致。
func (s *adminStore) readTime() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// nonNilContext 避免调用方传入 nil context 时在数据库驱动内部 panic。
func nonNilContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// rollbackTenantTx 尽力回滚并保留主要失败原因；回滚也失败时合并两个错误供上层排查。
func rollbackTenantTx(ctx context.Context, backend ITenantTransaction, cause error) error {
	rollbackErr := backend.Rollback(context.WithoutCancel(ctx))
	if rollbackErr == nil {
		return cause
	}
	return errors.Join(cause, uerror.Errorf(pb.ErrorCode_INTERNAL, "回滚租户事务失败: %w", rollbackErr))
}

// GormTenantTransactionOpener 从指定的主写端 GORM 连接开启租户事务。
type GormTenantTransactionOpener struct {
	db *gorm.DB // 主写端 GORM 句柄，必须连接到执行迁移的 MySQL 库
}

var _ ITenantTransactionOpener = (*GormTenantTransactionOpener)(nil)

// NewTenantTransactionOpener 用主写端 GORM 句柄创建租户事务开启器。
// 句柄必须来自已就绪的主写端连接池；构造不发起连接或 SQL。
func NewTenantTransactionOpener(db *gorm.DB) (*GormTenantTransactionOpener, error) {
	if db == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建租户事务开启器失败: 数据库句柄未配置")
	}
	return &GormTenantTransactionOpener{db: db}, nil
}

// BeginTenantTransaction 使用可重复读隔离级别开启事务；写事务的当前读由带锁读取保证。
func (o *GormTenantTransactionOpener) BeginTenantTransaction(
	ctx context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	if o == nil || o.db == nil {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "开启租户事务失败: 数据库句柄未配置")
	}
	options := &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: readOnly}
	tx := o.db.WithContext(ctx).Begin(options)
	if tx.Error != nil {
		return nil, tx.Error
	}
	return &gormTenantTransaction{
		tx:          tx,
		useRowLocks: !readOnly && o.db.Dialector.Name() == "mysql",
	}, nil
}

// gormTenantTransaction 是 MySQL 事务上的原语实现；useRowLocks 仅在写事务的 MySQL 方言上启用。
type gormTenantTransaction struct {
	tx          *gorm.DB // 当前 GORM 事务
	useRowLocks bool     // 是否追加 FOR UPDATE 的当前读锁；SQLite 替身不具备 MySQL 行锁语义
}

var _ ITenantTransaction = (*gormTenantTransaction)(nil)

// LockTenant 幂等补齐租户串行化记录，再以 SELECT ... FOR UPDATE 取得该记录的行锁。
func (t *gormTenantTransaction) LockTenant(ctx context.Context, tenantKey string, at time.Time) error {
	record := tenantSerializationRow{TenantKey: tenantKey, CreatedAt: dbTime(at.UnixMicro())}
	insert := t.tx.WithContext(ctx).
		Table(_TABLE_TENANT_SERIALIZATIONS).
		Clauses(clause.OnConflict{DoNothing: true}).
		Create(&record)
	if insert.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入租户串行化记录失败: %w", insert.Error)
	}
	query := t.tx.WithContext(ctx).
		Table(_TABLE_TENANT_SERIALIZATIONS).
		Where("tenant_key = ?", tenantKey)
	if t.useRowLocks {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var locked tenantSerializationRow
	if err := query.Take(&locked).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "锁定租户串行化记录失败: %w", err)
	}
	return nil
}

// ReadAuthoritative 在写事务中以锁后当前读、在只读事务中以同一事务快照读取核心控制面事实。
func (t *gormTenantTransaction) ReadAuthoritative(
	ctx context.Context,
	tenantKey string,
	at time.Time,
) (*AuthoritativeSnapshot, error) {
	snapshot := &AuthoritativeSnapshot{TenantKey: tenantKey, ReadAt: at}
	var accounts []accountRow
	if err := t.readAuthoritativeRows(ctx, _TABLE_ACCOUNTS, "id", tenantKey, &accounts); err != nil {
		return nil, err
	}
	snapshot.Accounts = convertAuthoritativeRows(accounts, (*accountRow).toModel)
	var groups []roleGroupRow
	if err := t.readAuthoritativeRows(ctx, _TABLE_ROLE_GROUPS, "id", tenantKey, &groups); err != nil {
		return nil, err
	}
	snapshot.RoleGroups = convertAuthoritativeRows(groups, (*roleGroupRow).toModel)
	var permissions []groupPermissionRow
	if err := t.readAuthoritativeRows(
		ctx, _TABLE_GROUP_PERMISSIONS, "group_id, permission_id", tenantKey, &permissions,
	); err != nil {
		return nil, err
	}
	snapshot.GroupPermissions = convertAuthoritativeRows(permissions, (*groupPermissionRow).toModel)
	var members []groupMemberRow
	if err := t.readAuthoritativeRows(
		ctx, _TABLE_GROUP_MEMBERS, "group_id, account_id", tenantKey, &members,
	); err != nil {
		return nil, err
	}
	snapshot.GroupMembers = convertAuthoritativeRows(members, (*groupMemberRow).toModel)
	var delegates []groupDelegateRow
	if err := t.readAuthoritativeRows(
		ctx, _TABLE_GROUP_DELEGATES, "group_id, account_id", tenantKey, &delegates,
	); err != nil {
		return nil, err
	}
	snapshot.GroupDelegates = convertAuthoritativeRows(delegates, (*groupDelegateRow).toModel)
	var sessions []sessionRow
	if err := t.readAuthoritativeRows(ctx, _TABLE_SESSIONS, "session_id", tenantKey, &sessions); err != nil {
		return nil, err
	}
	snapshot.Sessions = convertAuthoritativeRows(sessions, (*sessionRow).toModel)
	var states []securityStateRow
	if err := t.readAuthoritativeRows(ctx, _TABLE_SECURITY_STATES, "tenant_key", tenantKey, &states); err != nil {
		return nil, err
	}
	snapshot.SecurityStates = convertAuthoritativeRows(states, (*securityStateRow).toModel)
	var evidence []securityEvidenceRow
	if err := t.readAuthoritativeRows(
		ctx, _TABLE_SECURITY_EVIDENCE, "subject_type, subject_id", tenantKey, &evidence,
	); err != nil {
		return nil, err
	}
	snapshot.SecurityEvidence = convertAuthoritativeRows(evidence, (*securityEvidenceRow).toModel)
	return snapshot, nil
}

// readAuthoritativeRows 在同事务内按稳定次序读取一张表的 SQL 行；写事务追加当前读行锁。
func (t *gormTenantTransaction) readAuthoritativeRows(
	ctx context.Context,
	table, order, tenantKey string,
	dest any,
) error {
	query := t.tx.WithContext(ctx).
		Table(table).
		Where("tenant_key = ?", tenantKey).
		Order(order)
	if t.useRowLocks {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Find(dest).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "读取 %s 权威状态失败: %w", table, err)
	}
	return nil
}

// convertAuthoritativeRows 把 SQL 行转换成 protobuf 模型，统一完成 DATETIME 到微秒整数的转换。
func convertAuthoritativeRows[Row any, Model any](rows []Row, convert func(*Row) *Model) []*Model {
	models := make([]*Model, 0, len(rows))
	for index := range rows {
		models = append(models, convert(&rows[index]))
	}
	return models
}

// AppendAudit 用参数化 GORM 写入把审计追加到当前事务；该表没有随活表删除的级联。
func (t *gormTenantTransaction) AppendAudit(ctx context.Context, audit *pb.AdminAuditModel) error {
	row := auditRowFromModel(audit)
	if err := t.tx.WithContext(ctx).Table(_TABLE_AUDITS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入审计记录失败: %w", err)
	}
	return nil
}

// Commit 提交当前事务；错误原样返回，由边界统一标记为提交结果未知且不重试。
func (t *gormTenantTransaction) Commit(ctx context.Context) error {
	return t.tx.WithContext(ctx).Commit().Error
}

// Rollback 回滚当前事务；仅由尚未开始提交的路径调用。
func (t *gormTenantTransaction) Rollback(ctx context.Context) error {
	return t.tx.WithContext(ctx).Rollback().Error
}
