package admin

// 本文件实现 admin 模块的会话权威用例：登录声明单次消费、双 Token 签发与轮换、
// 每次请求的会话/资格/安全代次查验、当前会话退出与成功交互操作的活动记账。
// 会话期限来自已确认业务规则，不允许通过配置改写；时钟和刷新结果保护密钥由外部注入。
// 业务表只保存凭证 SHA-256 摘要与受保护的重试材料，不保存 Token 明文。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	// _SESSION_ACCESS_WINDOW 是 Access Token 滑动窗口与每次轮换后的有效期。
	_SESSION_ACCESS_WINDOW = 30 * time.Minute
	// _SESSION_IDLE_LIMIT 是整会话连续无合格操作的上限。
	_SESSION_IDLE_LIMIT = 24 * time.Hour
	// _SESSION_ABSOLUTE_LIMIT 是从首次登录起不可延长的绝对上限。
	_SESSION_ABSOLUTE_LIMIT = 7 * 24 * time.Hour
	// _SESSION_REFRESH_RETRY_WINDOW 是同一次刷新结果可按原尝试 ID 取回的窗口。
	_SESSION_REFRESH_RETRY_WINDOW = 3 * time.Second
	// _SESSION_QUALIFICATION_FRESHNESS 是最近一次成功在职确认的可用时限。
	_SESSION_QUALIFICATION_FRESHNESS = 15 * time.Minute
	// _SESSION_LOGIN_BACKDATE_LIMIT 是登录声明认证时间允许早于当前时间的上限。
	_SESSION_LOGIN_BACKDATE_LIMIT = 60 * time.Second
	// _SESSION_LOGIN_FUTURE_LIMIT 是登录声明认证时间允许晚于当前时间的上限。
	_SESSION_LOGIN_FUTURE_LIMIT = 5 * time.Second
	// _SESSION_MAX_IDENTIFIER_LENGTH 与迁移中的有界外部标识 VARCHAR(128) 一致。
	_SESSION_MAX_IDENTIFIER_LENGTH = 128
	// _SESSION_TOKEN_BYTES 是不透明随机凭证的最小原始字节数。
	_SESSION_TOKEN_BYTES = 32
	// _SESSION_REVOKE_REASON_LOGOUT 是当前会话主动退出的稳定吊销原因。
	_SESSION_REVOKE_REASON_LOGOUT = "logout"
	// _SESSION_REVOKE_REASON_REFRESH_REUSE 是窗口外旧 Refresh 重用触发的吊销原因。
	_SESSION_REVOKE_REASON_REFRESH_REUSE = "refresh_reuse"
	// 以下表名与 00002_admin_security.sql 的会话账本结构一一对应。
	_TABLE_LOGIN_CONSUMPTIONS = "admin_login_consumptions"
	_TABLE_REFRESH_HISTORY    = "admin_refresh_history"
	_TABLE_REFRESH_RETRIES    = "admin_refresh_retries"
)

// ILoginEligibilityResolver 是会话用例依赖的登录资格裁决端口；*QualificationService 实现它。
type ILoginEligibilityResolver interface {
	// ResolveLoginEligibility 在写锁外采集证据并在权威事务内合并账号资格与首次建号。
	ResolveLoginEligibility(ctx context.Context, identity LoginIdentity) (LoginEligibility, error)
}

// IRefreshResultProtector 用服务端保护密钥封装刷新重试结果，并在逻辑窗口内解封。
// keyID 由保护实现选择并经数据库保存；实现必须拒绝未知密钥与损坏密文，不能返回部分结果。
type IRefreshResultProtector interface {
	Seal(ctx context.Context, plaintext []byte) (protectionKeyID string, ciphertext []byte, err error)
	Unseal(ctx context.Context, protectionKeyID string, ciphertext []byte) (plaintext []byte, err error)
}

// SessionAlertKind 标识会话账本的安全告警类别，不作为公开业务码。
type SessionAlertKind string

const (
	// SessionAlertRefreshRetryConflict 表示 3 秒窗口内上一枚 Refresh 携带不同尝试 ID 被拒绝。
	SessionAlertRefreshRetryConflict SessionAlertKind = "refresh_retry_conflict"
	// SessionAlertRefreshReuse 表示窗口外旧 Refresh 重用并已吊销对应会话。
	SessionAlertRefreshReuse SessionAlertKind = "refresh_reuse"
)

// SessionSecurityAlert 是可交给日志或安全监控的会话告警；不包含任何 Token 或声明原文。
type SessionSecurityAlert struct {
	Kind             SessionAlertKind // 告警稳定类别
	TenantKey        string           // 发生租户
	SessionID        string           // 对应会话 ID；无法定位时为空
	RefreshAttemptID string           // 触发告警的刷新尝试 ID
	OccurredAt       time.Time        // 使用权威事务时钟的告警时间
}

// ISessionAlertSink 接收会话安全告警；实现不得记录 Token 明文或敏感声明。
type ISessionAlertSink interface {
	RecordSessionAlert(ctx context.Context, alert SessionSecurityAlert)
}

// LoginDeclaration 是 BFF 已验证签名后提交的短期登录身份声明。
type LoginDeclaration struct {
	TenantKey       string         // 可信租户标识，必须等于本部署租户
	UnionID         string         // 员工 union_id，仅与租户联合关联账号
	LoginResultID   string         // BFF 独立登录结果 ID，成功仅消费一次
	AuthenticatedAt time.Time      // OAuth 认证时间，须落在当前时间前 60 秒至后 5 秒窗口内
	Fence           *SecurityFence // 服务器请求内的安全门栅栏，必须匹配当前安全代次
	Source          string         // 资格留痕来源；空时由资格服务使用登录默认来源
	TraceID         string         // 关联本次登录的链路标识
}

// SessionCredentials 是一次成功登录或刷新后返回给协议层的不透明双凭证结果。
type SessionCredentials struct {
	TenantKey               string    // 所属租户
	AccountID               string    // 所属账号 ID
	SessionID               string    // 所属会话 ID
	AccessToken             string    // 访问凭证明文，仅经 Authorization: Bearer 提交
	RefreshToken            string    // 刷新凭证明文，仅由 BFF 托管
	RefreshAttemptID        string    // 刷新尝试 ID；登录结果为空
	AccessTokenExpiresAt    time.Time // Access Token 当前窗口到期时间
	LastQualifiedActivityAt time.Time // 最近一次合格主动操作时间；刷新不改变
	AbsoluteExpiresAt       time.Time // 会话绝对到期时间；不因活动或刷新延长
}

// AuthenticatedSession 是通过查验的最小会话身份与当前已联合计算的超管特权结果。
type AuthenticatedSession struct {
	TenantKey               string    // 已验租户
	AccountID               string    // 已验账号
	SessionID               string    // 已验会话
	AccessTokenExpiresAt    time.Time // 当前 Access Token 窗口到期时间
	LastQualifiedActivityAt time.Time // 最近一次合格主动操作时间
	AbsoluteExpiresAt       time.Time // 会话绝对到期时间
	HasSuperAdminPrivilege  bool      // 当前资格与会话签发代次联合得出的超管使用资格
}

// ActivityPurpose 是 BFF 签名声明中的交互用途；只有交互用途的成功操作才可计入活跃。
type ActivityPurpose string

const (
	// ActivityPurposeLogin 是登录入口用途，不属于会话活跃操作。
	ActivityPurposeLogin ActivityPurpose = "login"
	// ActivityPurposeRefresh 是刷新入口用途，不属于会话活跃操作。
	ActivityPurposeRefresh ActivityPurpose = "refresh"
	// ActivityPurposeBackground 是后台轮询等非主动交互用途，不计入活跃。
	ActivityPurposeBackground ActivityPurpose = "background"
	// ActivityPurposeInteractive 是 BFF 确认的主动交互用途，成功后才计入活跃。
	ActivityPurposeInteractive ActivityPurpose = "interactive"
)

// ActivityRequest 是成功操作完成后的活动记账输入；调用方必须保证 Succeeded 反映真实业务结果。
type ActivityRequest struct {
	SessionID string          // 已认证会话 ID
	Fence     *SecurityFence  // 本次请求的安全门栅栏
	Purpose   ActivityPurpose // 经签名的请求用途
	Succeeded bool            // 业务操作是否已确认成功
}

// ActivityResult 是活动记账是否生效及生效后的滑动窗口时间。
type ActivityResult struct {
	Recorded                bool      // 本次是否更新了活跃时间
	LastQualifiedActivityAt time.Time // 更新后的最近合格活动时间
	AccessTokenExpiresAt    time.Time // 更新后的当前 Access Token 窗口到期时间
}

// SessionService 编排登录声明消费、认证、刷新、退出与成功交互操作的活动记账。
type SessionService struct {
	store         *adminStore               // 权威租户事务入口（含注入时钟）
	tenant        string                    // 本部署租户标识
	qualification ILoginEligibilityResolver // 登录资格裁决端口
	protector     IRefreshResultProtector   // 刷新重试结果保护依赖
	alerts        ISessionAlertSink         // 会话安全告警接收方
	newID         func() (string, error)    // 会话主键生成器；测试可注入确定性输出
	newToken      func() (string, error)    // 不透明随机凭证生成器；测试可注入
}

type sessionServiceDependencies struct {
	TenantKey     string
	Qualification ILoginEligibilityResolver
	Protector     IRefreshResultProtector
	Alerts        ISessionAlertSink
}

// newSessionService 以显式依赖创建会话用例；缺失安全依赖时拒绝构造，不提供默认可信配置。
func newSessionService(store *adminStore, deps sessionServiceDependencies) (*SessionService, error) {
	if store == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建会话服务失败: 权威事务入口未配置")
	}
	if !validSessionIdentifier(deps.TenantKey) {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建会话服务失败: 租户标识无效")
	}
	if deps.Qualification == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建会话服务失败: 登录资格端口未配置")
	}
	if deps.Protector == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建会话服务失败: 刷新结果保护依赖未配置")
	}
	if deps.Alerts == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建会话服务失败: 安全告警接收方未配置")
	}
	return &SessionService{
		store:         store,
		tenant:        deps.TenantKey,
		qualification: deps.Qualification,
		protector:     deps.Protector,
		alerts:        deps.Alerts,
		newID:         newQualificationID,
		newToken:      newSessionToken,
	}, nil
}

// newSessionToken 生成 32 字节 base64url 无填充不透明随机凭证。
func newSessionToken() (string, error) {
	raw := make([]byte, _SESSION_TOKEN_BYTES)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// validSessionToken 校验外部提交的凭证是否为至少 32 字节的 base64url 无填充不透明值。
func validSessionToken(token string) bool {
	if token == "" || strings.ContainsAny(token, "=+/ \t\r\n") {
		return false
	}
	for index := 0; index < len(token); index++ {
		char := token[index]
		if (char < 'A' || char > 'Z') && (char < 'a' || char > 'z') &&
			(char < '0' || char > '9') && char != '-' && char != '_' {
			return false
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(raw) >= _SESSION_TOKEN_BYTES
}

// sessionTokenDigest 返回凭证的 SHA-256 原始摘要；持久化只保存该摘要。
func sessionTokenDigest(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// validSessionIdentifier 校验外部有界字符串标识：非空白、有效 UTF-8、无控制换行且不超过列长度。
func validSessionIdentifier(value string) bool {
	if value == "" || strings.TrimSpace(value) == "" || !utf8.ValidString(value) {
		return false
	}
	if utf8.RuneCountInString(value) > _SESSION_MAX_IDENTIFIER_LENGTH {
		return false
	}
	return !strings.ContainsAny(value, "\x00\r\n\t")
}

// sessionDeclarationRejected 为无效、过期、跨租户或已消费的登录声明统一赋业务码。
func sessionDeclarationRejected(message string) error {
	return uerror.New(pb.ErrorCode_LOGIN_DECLARATION_REJECTED, "登录声明拒绝: "+message)
}

// sessionInvalidCredential 表示凭证无法识别、会话已吊销或已到达不可恢复的硬上限。
func sessionInvalidCredential(message string) error {
	return uerror.New(pb.ErrorCode_INVALID_CREDENTIAL, "会话凭证无效: "+message)
}

// validateLoginDeclaration 校验声明租户、有界标识与认证时间窗口；现在时间来自注入时钟。
func (s *SessionService) validateLoginDeclaration(declaration LoginDeclaration, now time.Time) error {
	if declaration.TenantKey != s.tenant {
		return sessionDeclarationRejected("租户与部署租户不一致")
	}
	if !validSessionIdentifier(declaration.UnionID) {
		return sessionDeclarationRejected("union_id 无效")
	}
	if !validSessionIdentifier(declaration.LoginResultID) {
		return sessionDeclarationRejected("登录结果 ID 无效")
	}
	if declaration.AuthenticatedAt.IsZero() {
		return sessionDeclarationRejected("缺少认证时间")
	}
	authenticatedAt := declaration.AuthenticatedAt.UTC()
	if authenticatedAt.Before(now.Add(-_SESSION_LOGIN_BACKDATE_LIMIT)) ||
		authenticatedAt.After(now.Add(_SESSION_LOGIN_FUTURE_LIMIT)) {
		return sessionDeclarationRejected("认证时间不在可接受窗口内")
	}
	return nil
}

// withSessionReadView 开启只读事务并同时提供权威快照与会话账本读取原语，供登录前先拒绝使用。
func (s *SessionService) withSessionReadView(
	ctx context.Context,
	fn func(context.Context, *AuthoritativeSnapshot, ISessionLedger) error,
) error {
	ctx = nonNilContext(ctx)
	if fn == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "会话只读快照回调不能为空")
	}
	if err := ctx.Err(); err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "开启会话只读快照失败: %w", err)
	}
	readAt := s.store.readTime()
	if readAt.IsZero() {
		return uerror.New(pb.ErrorCode_INTERNAL, "开启会话只读快照失败: 受控时钟返回零值")
	}
	backend, err := s.store.opener.BeginTenantTransaction(ctx, true)
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "开启会话只读快照失败: %w", err)
	}
	if backend == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "开启会话只读快照失败: 事务开启器返回空事务")
	}
	finished := false
	defer func() {
		if finished {
			return
		}
		// 回调 panic 时仍必须结束只读事务；回滚错误不能覆盖原始 panic。
		_ = backend.Rollback(context.WithoutCancel(ctx))
	}()
	snapshot, err := backend.ReadAuthoritative(ctx, s.tenant, readAt)
	if err != nil {
		finished = true
		return rollbackTenantTx(
			ctx, backend,
			uerror.Errorf(pb.ErrorCode_INTERNAL, "读取会话只读快照失败: %w", err),
		)
	}
	if err := validateAuthoritativeSnapshot(snapshot, s.tenant, readAt); err != nil {
		finished = true
		return rollbackTenantTx(ctx, backend, err)
	}
	ledger, ok := backend.(ISessionLedger)
	if !ok {
		finished = true
		return rollbackTenantTx(
			ctx, backend,
			uerror.New(pb.ErrorCode_INTERNAL, "读取会话只读快照失败: 事务未提供会话账本读原语"),
		)
	}
	callErr := fn(ctx, snapshot, ledger)
	finished = true
	if callErr != nil {
		return rollbackTenantTx(ctx, backend, callErr)
	}
	if rollbackErr := backend.Rollback(ctx); rollbackErr != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "结束会话只读快照失败: %w", rollbackErr)
	}
	return nil
}

// sessionLedger 取出当前事务实现的会话账本读写原语；缺失时拒绝而不是跳过持久化。
func sessionLedger(tx *tenantTx) (ISessionLedger, error) {
	if tx == nil || tx.backend == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "会话账本不可用: 权威事务缺失")
	}
	ledger, ok := tx.backend.(ISessionLedger)
	if !ok {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "会话账本不可用: 权威事务未提供会话读写原语")
	}
	return ledger, nil
}

// Login 先拒绝过期、跨租户和已消费声明，再把可信资格裁决与同事务的消费记录、会话签发接起来。
// 只有资格允许且提交锁内仍满足资格、安全门和栅栏时才签发双 Token；失败不建立会话、不签发凭证。
func (s *SessionService) Login(
	ctx context.Context,
	declaration LoginDeclaration,
) (SessionCredentials, error) {
	ctx = nonNilContext(ctx)
	now := s.store.readTime()
	if err := s.validateLoginDeclaration(declaration, now); err != nil {
		return SessionCredentials{}, err
	}
	if err := s.precheckLoginDeclaration(ctx, declaration); err != nil {
		return SessionCredentials{}, err
	}
	eligibility, err := s.qualification.ResolveLoginEligibility(ctx, LoginIdentity{
		TenantKey: s.tenant,
		UnionID:   declaration.UnionID,
		Source:    declaration.Source,
		TraceID:   declaration.TraceID,
	})
	if err != nil {
		return SessionCredentials{}, err
	}
	if !eligibility.Allowed {
		return SessionCredentials{}, loginEligibilityRejection(eligibility)
	}
	if eligibility.Account == nil {
		return SessionCredentials{}, uerror.New(
			pb.ErrorCode_INTERNAL, "登录资格允许建立会话但未返回账号",
		)
	}

	var result SessionCredentials
	err = s.store.withTenantTx(ctx, s.tenant, func(ctx context.Context, tx *tenantTx) error {
		if err := s.validateLoginDeclaration(declaration, tx.readAt); err != nil {
			return err
		}
		ledger, ledgerErr := sessionLedger(tx)
		if ledgerErr != nil {
			return ledgerErr
		}
		consumption, findErr := ledger.FindLoginConsumption(ctx, s.tenant, declaration.LoginResultID)
		if findErr != nil {
			return findErr
		}
		if consumption != nil {
			return sessionDeclarationRejected("登录结果已成功消费")
		}
		if err := RequireNewLogin(tx.snapshot, declaration.Fence, declaration.AuthenticatedAt); err != nil {
			return err
		}
		generation, genErr := CurrentSecurityGeneration(tx.snapshot)
		if genErr != nil {
			return genErr
		}
		account := findSessionAccountByUnion(tx.snapshot, s.tenant, declaration.UnionID)
		if account == nil {
			return uerror.New(pb.ErrorCode_QUALIFICATION_UNAVAILABLE, "登录资格对应的账号不存在")
		}
		if account.Id != eligibility.Account.Id {
			return uerror.New(pb.ErrorCode_INTERNAL, "登录资格结果与权威账号不一致")
		}
		if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE ||
			account.ManuallyDisabled {
			return uerror.New(pb.ErrorCode_ACCOUNT_DISABLED, "账号当前不允许登录")
		}
		issued, issueErr := s.issueLogin(ctx, tx, loginIssue{
			account:            account,
			declaration:        declaration,
			securityGeneration: generation,
		})
		if issueErr != nil {
			return issueErr
		}
		result = issued
		return nil
	})
	if err != nil {
		return SessionCredentials{}, err
	}
	return result, nil
}

// precheckLoginDeclaration 在调用通讯录前先拒绝已消费声明、过期声明或无效安全门。
func (s *SessionService) precheckLoginDeclaration(ctx context.Context, declaration LoginDeclaration) error {
	return s.withSessionReadView(ctx, func(
		ctx context.Context,
		snapshot *AuthoritativeSnapshot,
		ledger ISessionLedger,
	) error {
		consumption, err := ledger.FindLoginConsumption(ctx, s.tenant, declaration.LoginResultID)
		if err != nil {
			return err
		}
		if consumption != nil {
			return sessionDeclarationRejected("登录结果已成功消费")
		}
		return RequireNewLogin(snapshot, declaration.Fence, declaration.AuthenticatedAt)
	})
}

// loginEligibilityRejection 把资格服务的业务拒绝结论转换为唯一公开错误码，不新造同义常量。
func loginEligibilityRejection(eligibility LoginEligibility) error {
	if eligibility.Code == pb.ErrorCode_UNSPECIFIED {
		return uerror.New(pb.ErrorCode_INTERNAL, "登录资格裁决未提供拒绝码")
	}
	message := "登录资格不允许建立会话"
	if eligibility.Reason != "" {
		message += ": " + eligibility.Reason
	}
	return uerror.New(eligibility.Code, message)
}

type loginIssue struct {
	account            *pb.AdminAccountModel
	declaration        LoginDeclaration
	securityGeneration uint64
}

// issueLogin 在已验证的写事务内生成双凭证、写入会话与消费记录；两步同事务提交或回滚。
func (s *SessionService) issueLogin(
	ctx context.Context,
	tx *tenantTx,
	input loginIssue,
) (SessionCredentials, error) {
	ledger, err := sessionLedger(tx)
	if err != nil {
		return SessionCredentials{}, err
	}
	sessionID, err := s.newID()
	if err != nil {
		return SessionCredentials{}, uerror.Errorf(pb.ErrorCode_INTERNAL, "生成会话 ID 失败: %w", err)
	}
	if !isOpaqueHexID(sessionID) {
		return SessionCredentials{}, uerror.New(pb.ErrorCode_INTERNAL, "生成的会话 ID 不符合 32 位小写十六进制约定")
	}
	accessToken, err := s.issueToken()
	if err != nil {
		return SessionCredentials{}, err
	}
	refreshToken, err := s.issueToken()
	if err != nil {
		return SessionCredentials{}, err
	}
	if accessToken == refreshToken {
		return SessionCredentials{}, uerror.New(pb.ErrorCode_INTERNAL, "生成的 Access 与 Refresh 凭证相同")
	}
	now := tx.readAt
	nowMicro := now.UnixMicro()
	// 只有签发时明确具备超管资格的会话才记录当前资格代次；资格暂不可查期间建立的会话
	// 必须保持无特权，即使稍后同代次恢复可用也不能因此升权。
	superAdminGeneration := uint64(0)
	if input.account.SuperAdminState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
		superAdminGeneration = input.account.SuperAdminGeneration
	}
	session := &pb.AdminSessionModel{
		SessionId:               sessionID,
		TenantKey:               s.tenant,
		AccountId:               input.account.Id,
		FirstLoginAt:            nowMicro,
		LastQualifiedActivityAt: nowMicro,
		AbsoluteExpiresAt:       now.Add(_SESSION_ABSOLUTE_LIMIT).UnixMicro(),
		AccountGeneration:       input.account.AccountGeneration,
		SuperAdminGeneration:    superAdminGeneration,
		SecurityGeneration:      input.securityGeneration,
		CurrentAccessDigest:     sessionTokenDigest(accessToken),
		AccessExpiresAt:         now.Add(_SESSION_ACCESS_WINDOW).UnixMicro(),
		CurrentRefreshDigest:    sessionTokenDigest(refreshToken),
		CreatedAt:               nowMicro,
		UpdatedAt:               nowMicro,
	}
	consumption := &pb.AdminLoginConsumptionModel{
		TenantKey:          s.tenant,
		LoginResultId:      input.declaration.LoginResultID,
		UnionId:            input.declaration.UnionID,
		AccountId:          input.account.Id,
		SessionId:          sessionID,
		AuthenticatedAt:    input.declaration.AuthenticatedAt.UnixMicro(),
		ConsumedAt:         nowMicro,
		SecurityGeneration: input.securityGeneration,
	}
	if err := ledger.InsertSession(ctx, session); err != nil {
		return SessionCredentials{}, err
	}
	if err := ledger.InsertLoginConsumption(ctx, consumption); err != nil {
		return SessionCredentials{}, err
	}
	return SessionCredentials{
		TenantKey:               s.tenant,
		AccountID:               input.account.Id,
		SessionID:               sessionID,
		AccessToken:             accessToken,
		RefreshToken:            refreshToken,
		AccessTokenExpiresAt:    now.Add(_SESSION_ACCESS_WINDOW),
		LastQualifiedActivityAt: now,
		AbsoluteExpiresAt:       now.Add(_SESSION_ABSOLUTE_LIMIT),
	}, nil
}

// issueToken 调用注入的随机源并校验生成结果满足不透明凭证格式，不把生成错误伪装成业务拒绝。
func (s *SessionService) issueToken() (string, error) {
	token, err := s.newToken()
	if err != nil {
		return "", uerror.Errorf(pb.ErrorCode_INTERNAL, "生成会话凭证失败: %w", err)
	}
	if !validSessionToken(token) {
		return "", uerror.New(pb.ErrorCode_INTERNAL, "生成的会话凭证不符合不透明随机值约束")
	}
	return token, nil
}

// Authenticate 在权威只读快照内校验 Access 摘要、栅栏、安全代次、账号代次、资格与三类期限。
// Access 窗口过期但会话仍可按规则恢复时返回 TOKEN_EXPIRED；会话硬上限、吊销或禁用返回不可恢复拒绝。
func (s *SessionService) Authenticate(
	ctx context.Context,
	accessToken string,
	fence *SecurityFence,
) (AuthenticatedSession, error) {
	ctx = nonNilContext(ctx)
	if !validSessionToken(accessToken) {
		return AuthenticatedSession{}, sessionInvalidCredential("访问凭证格式无效")
	}
	digest := sessionTokenDigest(accessToken)
	var result AuthenticatedSession
	err := s.store.withTenantReadSnapshot(ctx, s.tenant, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
	) error {
		session := findSessionByAccessDigest(snapshot, digest)
		if session == nil {
			return sessionInvalidCredential("访问凭证无法识别")
		}
		account, err := validateSessionSnapshot(snapshot, session, fence, snapshot.ReadAt)
		if err != nil {
			return err
		}
		if !snapshot.ReadAt.Before(time.UnixMicro(session.AccessExpiresAt)) {
			return uerror.New(pb.ErrorCode_TOKEN_EXPIRED, "访问凭证已过期，请刷新后重试")
		}
		result = authenticatedSessionFrom(session, account)
		return nil
	})
	if err != nil {
		return AuthenticatedSession{}, err
	}
	return result, nil
}

// authenticatedSessionFrom 把已验会话转换为最小身份结果，并联合当前资格计算超管使用资格。
func authenticatedSessionFrom(
	session *pb.AdminSessionModel,
	account *pb.AdminAccountModel,
) AuthenticatedSession {
	return AuthenticatedSession{
		TenantKey:               session.TenantKey,
		AccountID:               session.AccountId,
		SessionID:               session.SessionId,
		AccessTokenExpiresAt:    time.UnixMicro(session.AccessExpiresAt).UTC(),
		LastQualifiedActivityAt: time.UnixMicro(session.LastQualifiedActivityAt).UTC(),
		AbsoluteExpiresAt:       time.UnixMicro(session.AbsoluteExpiresAt).UTC(),
		HasSuperAdminPrivilege:  hasSuperAdminPrivilege(account, session),
	}
}

// hasSuperAdminPrivilege 要求当前超管资格明确可用且与签发时会话代次一致；暂不可查不改变代次但暂停特权。
func hasSuperAdminPrivilege(account *pb.AdminAccountModel, session *pb.AdminSessionModel) bool {
	return account != nil && session != nil &&
		account.SuperAdminState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE &&
		session.SuperAdminGeneration == account.SuperAdminGeneration
}

// validateSessionSnapshot 在权威快照内重验栅栏、安全代次、吊销、账号代次、资格与硬上限。
// 它不判断 Access Token 的 30 分钟滑动窗口；调用方据此把可恢复过期与不可恢复拒绝区分开。
func validateSessionSnapshot(
	snapshot *AuthoritativeSnapshot,
	session *pb.AdminSessionModel,
	fence *SecurityFence,
	now time.Time,
) (*pb.AdminAccountModel, error) {
	if err := RequireFence(snapshot, fence); err != nil {
		return nil, err
	}
	if err := RequireSessionSecurityGeneration(snapshot, session); err != nil {
		return nil, err
	}
	if session.RevokedAt != 0 {
		return nil, sessionInvalidCredential("会话已吊销")
	}
	account := findSessionAccountByID(snapshot, session.AccountId)
	if account == nil {
		return nil, sessionInvalidCredential("会话账号不存在")
	}
	if account.AccountGeneration != session.AccountGeneration {
		return nil, sessionInvalidCredential("账号撤销代次已变化")
	}
	if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE ||
		account.ManuallyDisabled {
		return nil, uerror.New(pb.ErrorCode_ACCOUNT_DISABLED, "账号当前不允许访问")
	}
	if account.LastVerifiedAt <= 0 ||
		!now.Before(time.UnixMicro(account.LastVerifiedAt).Add(_SESSION_QUALIFICATION_FRESHNESS)) {
		return nil, uerror.New(pb.ErrorCode_QUALIFICATION_UNAVAILABLE, "账号在职资格暂时无法复核")
	}
	if !now.Before(time.UnixMicro(session.AbsoluteExpiresAt)) {
		return nil, sessionInvalidCredential("会话已到达绝对上限")
	}
	if !now.Before(time.UnixMicro(session.LastQualifiedActivityAt).Add(_SESSION_IDLE_LIMIT)) {
		return nil, sessionInvalidCredential("会话已连续 24 小时无合格操作")
	}
	return account, nil
}

func findSessionAccountByID(snapshot *AuthoritativeSnapshot, accountID string) *pb.AdminAccountModel {
	for _, account := range snapshot.Accounts {
		if account != nil && account.TenantKey == snapshot.TenantKey && account.Id == accountID {
			return account
		}
	}
	return nil
}

func findSessionAccountByUnion(
	snapshot *AuthoritativeSnapshot,
	tenantKey, unionID string,
) *pb.AdminAccountModel {
	for _, account := range snapshot.Accounts {
		if account != nil && account.TenantKey == tenantKey && account.UnionId == unionID {
			return account
		}
	}
	return nil
}

func findSessionByID(snapshot *AuthoritativeSnapshot, sessionID string) *pb.AdminSessionModel {
	for _, session := range snapshot.Sessions {
		if session != nil && session.TenantKey == snapshot.TenantKey && session.SessionId == sessionID {
			return session
		}
	}
	return nil
}

func findSessionByAccessDigest(snapshot *AuthoritativeSnapshot, digest []byte) *pb.AdminSessionModel {
	for _, session := range snapshot.Sessions {
		if session != nil && session.TenantKey == snapshot.TenantKey &&
			bytes.Equal(session.CurrentAccessDigest, digest) {
			return session
		}
	}
	return nil
}

func findSessionByRefreshDigest(snapshot *AuthoritativeSnapshot, digest []byte) *pb.AdminSessionModel {
	for _, session := range snapshot.Sessions {
		if session != nil && session.TenantKey == snapshot.TenantKey &&
			bytes.Equal(session.CurrentRefreshDigest, digest) {
			return session
		}
	}
	return nil
}

// refreshRetryPayload 是封装在受保护结果中的同次双 Token 结果与时间边界，仅本模块可解读。
type refreshRetryPayload struct {
	TenantKey               string `json:"tenant_key"`
	AccountID               string `json:"account_id"`
	SessionID               string `json:"session_id"`
	AccessToken             string `json:"access_token"`
	RefreshToken            string `json:"refresh_token"`
	RefreshAttemptID        string `json:"refresh_attempt_id"`
	AccessTokenExpiresAt    int64  `json:"access_token_expires_at"`
	LastQualifiedActivityAt int64  `json:"last_qualified_activity_at"`
	AbsoluteExpiresAt       int64  `json:"absolute_expires_at"`
}

type refreshOutcome struct {
	credentials SessionCredentials
	businessErr error
	alert       *SessionSecurityAlert
}

type refreshInput struct {
	digest    []byte
	attemptID string
	fence     *SecurityFence
	outcome   *refreshOutcome
}

type refreshFlow struct {
	tx     *tenantTx
	ledger ISessionLedger
	input  refreshInput
}

type refreshRotation struct {
	credentials SessionCredentials
	session     *pb.AdminSessionModel
	history     *pb.AdminRefreshHistoryModel
	retry       *pb.AdminRefreshRetryModel
}

// Refresh 用当前或上一枚 Refresh Token 与独立尝试 ID 执行轮换、同尝试取回或重用吊销。
// 业务拒绝不轮换；窗口内不同尝试只拒绝并告警；窗口外重用只吊销历史指向的对应会话。
func (s *SessionService) Refresh(
	ctx context.Context,
	refreshToken string,
	attemptID string,
	fence *SecurityFence,
) (SessionCredentials, error) {
	ctx = nonNilContext(ctx)
	if !validSessionToken(refreshToken) {
		return SessionCredentials{}, sessionInvalidCredential("刷新凭证格式无效")
	}
	if !validSessionIdentifier(attemptID) {
		return SessionCredentials{}, uerror.New(pb.ErrorCode_INVALID_REQUEST, "刷新尝试 ID 无效")
	}
	if fence == nil {
		return SessionCredentials{}, securityRejection("请求栅栏缺失")
	}
	digest := sessionTokenDigest(refreshToken)
	outcome := &refreshOutcome{}
	err := s.store.withTenantTx(ctx, s.tenant, func(ctx context.Context, tx *tenantTx) error {
		ledger, ledgerErr := sessionLedger(tx)
		if ledgerErr != nil {
			return ledgerErr
		}
		flow := &refreshFlow{
			tx:     tx,
			ledger: ledger,
			input: refreshInput{
				digest:    digest,
				attemptID: attemptID,
				fence:     fence,
				outcome:   outcome,
			},
		}
		return s.refreshLocked(ctx, flow)
	})
	if err != nil {
		return SessionCredentials{}, err
	}
	if outcome.alert != nil {
		s.alerts.RecordSessionAlert(ctx, *outcome.alert)
	}
	if outcome.businessErr != nil {
		return SessionCredentials{}, outcome.businessErr
	}
	return outcome.credentials, nil
}

// refreshLocked 在租户写锁内按当前摘要、历史证明依次定位刷新来源，业务拒绝通过 outcome 返回。
func (s *SessionService) refreshLocked(ctx context.Context, flow *refreshFlow) error {
	out := flow.input.outcome
	if err := RequireFence(flow.tx.snapshot, flow.input.fence); err != nil {
		out.businessErr = err
		return nil
	}
	if session := findSessionByRefreshDigest(flow.tx.snapshot, flow.input.digest); session != nil {
		return s.refreshCurrent(ctx, flow, session)
	}
	history, err := flow.ledger.FindRefreshHistory(ctx, s.tenant, flow.input.digest)
	if err != nil {
		return err
	}
	if history == nil {
		out.businessErr = sessionInvalidCredential("刷新凭证无法识别")
		return nil
	}
	return s.refreshHistory(ctx, flow, history)
}

// refreshCurrent 处理当前有效 Refresh 凭证：核对会话、限制尝试 ID 唯一并完成一次轮换。
func (s *SessionService) refreshCurrent(
	ctx context.Context,
	flow *refreshFlow,
	session *pb.AdminSessionModel,
) error {
	out := flow.input.outcome
	if _, err := validateSessionSnapshot(
		flow.tx.snapshot, session, flow.input.fence, flow.tx.readAt,
	); err != nil {
		out.businessErr = err
		return nil
	}
	used, err := flow.ledger.RefreshAttemptUsed(
		ctx, s.tenant, session.SessionId, flow.input.attemptID,
	)
	if err != nil {
		return err
	}
	if used {
		out.businessErr = uerror.New(pb.ErrorCode_REFRESH_RETRY_REJECTED, "刷新尝试 ID 已被使用")
		return nil
	}
	rotation, err := s.rotateRefresh(ctx, flow.tx, session, flow.input.attemptID)
	if err != nil {
		return err
	}
	if err := flow.ledger.UpdateSession(ctx, rotation.session); err != nil {
		return err
	}
	if err := flow.ledger.InsertRefreshHistory(ctx, rotation.history); err != nil {
		return err
	}
	if err := flow.ledger.InsertRefreshRetry(ctx, rotation.retry); err != nil {
		return err
	}
	if err := flow.ledger.DeleteExpiredRefreshRetries(
		ctx, s.tenant, session.SessionId, flow.tx.readAt.UnixMicro(),
	); err != nil {
		return err
	}
	out.credentials = rotation.credentials
	return nil
}

// refreshHistory 处理历史 Refresh 摘要：先按 3 秒窗口区分重试与重用，重试仍须完整重验会话。
func (s *SessionService) refreshHistory(
	ctx context.Context,
	flow *refreshFlow,
	history *pb.AdminRefreshHistoryModel,
) error {
	out := flow.input.outcome
	tx := flow.tx
	session := findSessionByID(tx.snapshot, history.SessionId)
	if session == nil {
		out.businessErr = sessionInvalidCredential("刷新凭证所属会话不存在")
		return nil
	}
	if err := RequireSessionSecurityGeneration(tx.snapshot, session); err != nil {
		out.businessErr = err
		return nil
	}
	inWindow := tx.readAt.Before(
		time.UnixMicro(history.SupersededAt).Add(_SESSION_REFRESH_RETRY_WINDOW),
	)
	if !inWindow {
		return s.revokeReusedRefresh(ctx, flow, session)
	}
	if _, err := validateSessionSnapshot(
		tx.snapshot, session, flow.input.fence, tx.readAt,
	); err != nil {
		out.businessErr = err
		return nil
	}
	if flow.input.attemptID != history.SupersededByAttemptId {
		out.businessErr = uerror.New(
			pb.ErrorCode_REFRESH_RETRY_REJECTED, "刷新重试窗口内出现不同尝试 ID",
		)
		out.alert = &SessionSecurityAlert{
			Kind:             SessionAlertRefreshRetryConflict,
			TenantKey:        s.tenant,
			SessionID:        session.SessionId,
			RefreshAttemptID: flow.input.attemptID,
			OccurredAt:       tx.readAt,
		}
		return nil
	}
	return s.replayRefreshRetry(ctx, flow, session)
}

// revokeReusedRefresh 吊销历史证明指向的单个会话并安排重用告警；不扩大到同账号其他会话。
func (s *SessionService) revokeReusedRefresh(
	ctx context.Context,
	flow *refreshFlow,
	session *pb.AdminSessionModel,
) error {
	out := flow.input.outcome
	nowMicro := flow.tx.readAt.UnixMicro()
	if session.RevokedAt == 0 {
		updated := proto.Clone(session).(*pb.AdminSessionModel)
		updated.RevokedAt = nowMicro
		updated.RevokeReason = _SESSION_REVOKE_REASON_REFRESH_REUSE
		updated.UpdatedAt = nowMicro
		if err := flow.ledger.UpdateSession(ctx, updated); err != nil {
			return err
		}
	}
	if err := flow.ledger.DeleteExpiredRefreshRetries(
		ctx, s.tenant, session.SessionId, nowMicro,
	); err != nil {
		return err
	}
	out.businessErr = uerror.New(pb.ErrorCode_REFRESH_REUSED, "刷新凭证已被重复使用，请重新登录")
	out.alert = &SessionSecurityAlert{
		Kind:             SessionAlertRefreshReuse,
		TenantKey:        s.tenant,
		SessionID:        session.SessionId,
		RefreshAttemptID: flow.input.attemptID,
		OccurredAt:       flow.tx.readAt,
	}
	return nil
}

// replayRefreshRetry 在重试窗口内校验逻辑过期、来源摘要与受保护结果，并只返回原结果不再次轮换。
func (s *SessionService) replayRefreshRetry(
	ctx context.Context,
	flow *refreshFlow,
	session *pb.AdminSessionModel,
) error {
	out := flow.input.outcome
	retry, err := flow.ledger.FindRefreshRetry(
		ctx, s.tenant, session.SessionId, flow.input.attemptID,
	)
	if err != nil {
		return err
	}
	if retry == nil {
		out.businessErr = uerror.New(pb.ErrorCode_REFRESH_RETRY_REJECTED, "刷新重试材料不存在")
		return nil
	}
	if !flow.tx.readAt.Before(time.UnixMicro(retry.LogicalExpiresAt)) {
		// 重试材料逻辑过期立即不可读；对窗口外旧凭证按重用吊销对应会话。
		return s.revokeReusedRefresh(ctx, flow, session)
	}
	if retry.TenantKey != s.tenant || retry.SessionId != session.SessionId ||
		retry.RefreshAttemptId != flow.input.attemptID ||
		!bytes.Equal(retry.SourceRefreshDigest, flow.input.digest) {
		out.businessErr = uerror.New(pb.ErrorCode_REFRESH_RETRY_REJECTED, "刷新重试材料与本次请求不匹配")
		return nil
	}
	plaintext, err := s.protector.Unseal(ctx, retry.ProtectionKeyId, retry.ProtectedResult)
	if err != nil {
		out.businessErr = uerror.Errorf(
			pb.ErrorCode_REFRESH_RETRY_REJECTED, "解封刷新重试结果失败: %w", err,
		)
		return nil
	}
	credentials, ok := decodeRefreshRetryPayload(
		plaintext, s.tenant, session, flow.input.attemptID,
	)
	if !ok {
		out.businessErr = uerror.New(pb.ErrorCode_REFRESH_RETRY_REJECTED, "刷新重试结果不完整或已失效")
		return nil
	}
	// 若会话已发生后续轮换，旧尝试结果不再代表当前凭证；只拒绝，不吊销，不返回失效双 Token。
	if !bytes.Equal(session.CurrentRefreshDigest, sessionTokenDigest(credentials.RefreshToken)) ||
		!bytes.Equal(session.CurrentAccessDigest, sessionTokenDigest(credentials.AccessToken)) {
		out.businessErr = uerror.New(pb.ErrorCode_REFRESH_RETRY_REJECTED, "刷新重试结果已被后续轮换取代")
		return nil
	}
	out.credentials = credentials
	return nil
}

// decodeRefreshRetryPayload 反序列化并核对重试结果仍属于该租户、会话和尝试 ID。
func decodeRefreshRetryPayload(
	plaintext []byte,
	tenant string,
	session *pb.AdminSessionModel,
	attemptID string,
) (SessionCredentials, bool) {
	var payload refreshRetryPayload
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return SessionCredentials{}, false
	}
	if payload.TenantKey != tenant || payload.SessionID != session.SessionId ||
		payload.AccountID != session.AccountId || payload.RefreshAttemptID != attemptID {
		return SessionCredentials{}, false
	}
	if !validSessionToken(payload.AccessToken) || !validSessionToken(payload.RefreshToken) {
		return SessionCredentials{}, false
	}
	if payload.AccessTokenExpiresAt <= 0 || payload.LastQualifiedActivityAt <= 0 ||
		payload.AbsoluteExpiresAt <= 0 || payload.AbsoluteExpiresAt != session.AbsoluteExpiresAt {
		return SessionCredentials{}, false
	}
	return SessionCredentials{
		TenantKey:               tenant,
		AccountID:               payload.AccountID,
		SessionID:               payload.SessionID,
		AccessToken:             payload.AccessToken,
		RefreshToken:            payload.RefreshToken,
		RefreshAttemptID:        payload.RefreshAttemptID,
		AccessTokenExpiresAt:    time.UnixMicro(payload.AccessTokenExpiresAt).UTC(),
		LastQualifiedActivityAt: time.UnixMicro(payload.LastQualifiedActivityAt).UTC(),
		AbsoluteExpiresAt:       time.UnixMicro(payload.AbsoluteExpiresAt).UTC(),
	}, true
}

// rotateRefresh 在内存中构建轮换后的会话、历史证明和受保护重试材料；任何失败都不产生写入。
func (s *SessionService) rotateRefresh(
	ctx context.Context,
	tx *tenantTx,
	session *pb.AdminSessionModel,
	attemptID string,
) (refreshRotation, error) {
	accessToken, err := s.issueToken()
	if err != nil {
		return refreshRotation{}, err
	}
	refreshToken, err := s.issueToken()
	if err != nil {
		return refreshRotation{}, err
	}
	if accessToken == refreshToken {
		return refreshRotation{}, uerror.New(pb.ErrorCode_INTERNAL, "轮换生成了相同的双凭证")
	}
	now := tx.readAt
	nowMicro := now.UnixMicro()
	oldRefreshDigest := append([]byte(nil), session.CurrentRefreshDigest...)
	updated := proto.Clone(session).(*pb.AdminSessionModel)
	updated.CurrentAccessDigest = sessionTokenDigest(accessToken)
	updated.CurrentRefreshDigest = sessionTokenDigest(refreshToken)
	updated.AccessExpiresAt = now.Add(_SESSION_ACCESS_WINDOW).UnixMicro()
	updated.RefreshRotatedAt = nowMicro
	updated.UpdatedAt = nowMicro
	credentials := SessionCredentials{
		TenantKey:               s.tenant,
		AccountID:               updated.AccountId,
		SessionID:               updated.SessionId,
		AccessToken:             accessToken,
		RefreshToken:            refreshToken,
		RefreshAttemptID:        attemptID,
		AccessTokenExpiresAt:    now.Add(_SESSION_ACCESS_WINDOW),
		LastQualifiedActivityAt: time.UnixMicro(updated.LastQualifiedActivityAt).UTC(),
		AbsoluteExpiresAt:       time.UnixMicro(updated.AbsoluteExpiresAt).UTC(),
	}
	payload := refreshRetryPayload{
		TenantKey:               s.tenant,
		AccountID:               updated.AccountId,
		SessionID:               updated.SessionId,
		AccessToken:             accessToken,
		RefreshToken:            refreshToken,
		RefreshAttemptID:        attemptID,
		AccessTokenExpiresAt:    updated.AccessExpiresAt,
		LastQualifiedActivityAt: updated.LastQualifiedActivityAt,
		AbsoluteExpiresAt:       updated.AbsoluteExpiresAt,
	}
	plaintext, err := json.Marshal(payload)
	if err != nil {
		return refreshRotation{}, uerror.Errorf(pb.ErrorCode_INTERNAL, "序列化刷新重试结果失败: %w", err)
	}
	keyID, ciphertext, err := s.protector.Seal(ctx, plaintext)
	if err != nil {
		return refreshRotation{}, uerror.Errorf(pb.ErrorCode_INTERNAL, "封装刷新重试结果失败: %w", err)
	}
	if !validSessionIdentifier(keyID) || len(ciphertext) == 0 {
		return refreshRotation{}, uerror.New(pb.ErrorCode_INTERNAL, "刷新重试结果保护输出不完整")
	}
	history := &pb.AdminRefreshHistoryModel{
		TenantKey:             s.tenant,
		SessionId:             session.SessionId,
		RefreshDigest:         oldRefreshDigest,
		SupersededAt:          nowMicro,
		SupersededByAttemptId: attemptID,
	}
	retry := &pb.AdminRefreshRetryModel{
		TenantKey:           s.tenant,
		SessionId:           session.SessionId,
		RefreshAttemptId:    attemptID,
		SourceRefreshDigest: append([]byte(nil), oldRefreshDigest...),
		ProtectedResult:     ciphertext,
		ProtectionKeyId:     keyID,
		LogicalExpiresAt:    now.Add(_SESSION_REFRESH_RETRY_WINDOW).UnixMicro(),
		CreatedAt:           nowMicro,
	}
	return refreshRotation{
		credentials: credentials,
		session:     updated,
		history:     history,
		retry:       retry,
	}, nil
}

// Logout 只吊销由当前 Access 凭证识别的会话；重复退出保持首次吊销时间，不触碰其他会话。
func (s *SessionService) Logout(ctx context.Context, accessToken string, fence *SecurityFence) error {
	ctx = nonNilContext(ctx)
	if !validSessionToken(accessToken) {
		return sessionInvalidCredential("访问凭证格式无效")
	}
	digest := sessionTokenDigest(accessToken)
	return s.store.withTenantTx(ctx, s.tenant, func(ctx context.Context, tx *tenantTx) error {
		if fence == nil {
			return securityRejection("请求栅栏缺失")
		}
		if err := RequireFence(tx.snapshot, fence); err != nil {
			return err
		}
		ledger, ledgerErr := sessionLedger(tx)
		if ledgerErr != nil {
			return ledgerErr
		}
		session := findSessionByAccessDigest(tx.snapshot, digest)
		if session == nil {
			return sessionInvalidCredential("访问凭证无法识别")
		}
		if err := RequireSessionSecurityGeneration(tx.snapshot, session); err != nil {
			return err
		}
		if session.RevokedAt != 0 {
			return nil
		}
		updated := proto.Clone(session).(*pb.AdminSessionModel)
		nowMicro := tx.readAt.UnixMicro()
		updated.RevokedAt = nowMicro
		updated.RevokeReason = _SESSION_REVOKE_REASON_LOGOUT
		updated.UpdatedAt = nowMicro
		return ledger.UpdateSession(ctx, updated)
	})
}

// RecordActivity 只对成功且经签名的 interactive 操作记账；其他用途或失败调用是无副作用空操作。
// 合格活动把最近活动时间与当前 Access Token 滑动窗口延到当前时间，但不改变首次登录或绝对上限。
func (s *SessionService) RecordActivity(
	ctx context.Context,
	request ActivityRequest,
) (ActivityResult, error) {
	ctx = nonNilContext(ctx)
	if request.Purpose != ActivityPurposeInteractive || !request.Succeeded {
		return ActivityResult{}, nil
	}
	if !isOpaqueHexID(request.SessionID) {
		return ActivityResult{}, uerror.New(pb.ErrorCode_INVALID_REQUEST, "活动记账缺少有效会话 ID")
	}
	var result ActivityResult
	err := s.store.withTenantTx(ctx, s.tenant, func(ctx context.Context, tx *tenantTx) error {
		ledger, ledgerErr := sessionLedger(tx)
		if ledgerErr != nil {
			return ledgerErr
		}
		session := findSessionByID(tx.snapshot, request.SessionID)
		if session == nil {
			return sessionInvalidCredential("活动记账会话不存在")
		}
		if _, err := validateSessionSnapshot(
			tx.snapshot, session, request.Fence, tx.readAt,
		); err != nil {
			return err
		}
		now := tx.readAt
		nowMicro := now.UnixMicro()
		updated := proto.Clone(session).(*pb.AdminSessionModel)
		updated.LastQualifiedActivityAt = nowMicro
		updated.AccessExpiresAt = now.Add(_SESSION_ACCESS_WINDOW).UnixMicro()
		updated.UpdatedAt = nowMicro
		if err := ledger.UpdateSession(ctx, updated); err != nil {
			return err
		}
		result = ActivityResult{
			Recorded:                true,
			LastQualifiedActivityAt: now,
			AccessTokenExpiresAt:    now.Add(_SESSION_ACCESS_WINDOW),
		}
		return nil
	})
	if err != nil {
		return ActivityResult{}, err
	}
	return result, nil
}

// ISessionLedger 是会话用例在权威事务内需要的会话、消费、历史证明与重试材料读写原语。
// 所有方法由当前租户事务实现，随同一提交或回滚生效；普通读快照也提供该接口但只调用读方法。
type ISessionLedger interface {
	FindLoginConsumption(
		ctx context.Context,
		tenantKey, loginResultID string,
	) (*pb.AdminLoginConsumptionModel, error)
	InsertLoginConsumption(ctx context.Context, consumption *pb.AdminLoginConsumptionModel) error
	InsertSession(ctx context.Context, session *pb.AdminSessionModel) error
	UpdateSession(ctx context.Context, session *pb.AdminSessionModel) error
	FindRefreshHistory(
		ctx context.Context,
		tenantKey string,
		digest []byte,
	) (*pb.AdminRefreshHistoryModel, error)
	InsertRefreshHistory(ctx context.Context, history *pb.AdminRefreshHistoryModel) error
	RefreshAttemptUsed(ctx context.Context, tenantKey, sessionID, attemptID string) (bool, error)
	FindRefreshRetry(
		ctx context.Context,
		tenantKey, sessionID, attemptID string,
	) (*pb.AdminRefreshRetryModel, error)
	InsertRefreshRetry(ctx context.Context, retry *pb.AdminRefreshRetryModel) error
	DeleteExpiredRefreshRetries(ctx context.Context, tenantKey, sessionID string, at int64) error
}

var _ ISessionLedger = (*gormTenantTransaction)(nil)

type sessionLoginConsumptionRow struct {
	TenantKey          string
	LoginResultId      string
	UnionId            string
	AccountId          string
	SessionId          string
	AuthenticatedAt    dbTime
	ConsumedAt         dbTime
	SecurityGeneration uint64
}

func (r *sessionLoginConsumptionRow) toModel() *pb.AdminLoginConsumptionModel {
	return &pb.AdminLoginConsumptionModel{
		TenantKey:          r.TenantKey,
		LoginResultId:      r.LoginResultId,
		UnionId:            r.UnionId,
		AccountId:          r.AccountId,
		SessionId:          r.SessionId,
		AuthenticatedAt:    int64(r.AuthenticatedAt),
		ConsumedAt:         int64(r.ConsumedAt),
		SecurityGeneration: r.SecurityGeneration,
	}
}

func sessionLoginConsumptionRowFromModel(
	consumption *pb.AdminLoginConsumptionModel,
) sessionLoginConsumptionRow {
	return sessionLoginConsumptionRow{
		TenantKey:          consumption.TenantKey,
		LoginResultId:      consumption.LoginResultId,
		UnionId:            consumption.UnionId,
		AccountId:          consumption.AccountId,
		SessionId:          consumption.SessionId,
		AuthenticatedAt:    dbTime(consumption.AuthenticatedAt),
		ConsumedAt:         dbTime(consumption.ConsumedAt),
		SecurityGeneration: consumption.SecurityGeneration,
	}
}

type sessionRefreshHistoryRow struct {
	TenantKey             string
	SessionId             string
	RefreshDigest         []byte
	SupersededAt          dbTime
	SupersededByAttemptId string
}

func (r *sessionRefreshHistoryRow) toModel() *pb.AdminRefreshHistoryModel {
	return &pb.AdminRefreshHistoryModel{
		TenantKey:             r.TenantKey,
		SessionId:             r.SessionId,
		RefreshDigest:         r.RefreshDigest,
		SupersededAt:          int64(r.SupersededAt),
		SupersededByAttemptId: r.SupersededByAttemptId,
	}
}

func sessionRefreshHistoryRowFromModel(history *pb.AdminRefreshHistoryModel) sessionRefreshHistoryRow {
	return sessionRefreshHistoryRow{
		TenantKey:             history.TenantKey,
		SessionId:             history.SessionId,
		RefreshDigest:         append([]byte(nil), history.RefreshDigest...),
		SupersededAt:          dbTime(history.SupersededAt),
		SupersededByAttemptId: history.SupersededByAttemptId,
	}
}

type sessionRefreshRetryRow struct {
	TenantKey           string
	SessionId           string
	RefreshAttemptId    string
	SourceRefreshDigest []byte
	ProtectedResult     []byte
	ProtectionKeyId     string
	LogicalExpiresAt    dbTime
	CreatedAt           dbTime
}

func (r *sessionRefreshRetryRow) toModel() *pb.AdminRefreshRetryModel {
	return &pb.AdminRefreshRetryModel{
		TenantKey:           r.TenantKey,
		SessionId:           r.SessionId,
		RefreshAttemptId:    r.RefreshAttemptId,
		SourceRefreshDigest: r.SourceRefreshDigest,
		ProtectedResult:     r.ProtectedResult,
		ProtectionKeyId:     r.ProtectionKeyId,
		LogicalExpiresAt:    int64(r.LogicalExpiresAt),
		CreatedAt:           int64(r.CreatedAt),
	}
}

func sessionRefreshRetryRowFromModel(retry *pb.AdminRefreshRetryModel) sessionRefreshRetryRow {
	return sessionRefreshRetryRow{
		TenantKey:           retry.TenantKey,
		SessionId:           retry.SessionId,
		RefreshAttemptId:    retry.RefreshAttemptId,
		SourceRefreshDigest: append([]byte(nil), retry.SourceRefreshDigest...),
		ProtectedResult:     append([]byte(nil), retry.ProtectedResult...),
		ProtectionKeyId:     retry.ProtectionKeyId,
		LogicalExpiresAt:    dbTime(retry.LogicalExpiresAt),
		CreatedAt:           dbTime(retry.CreatedAt),
	}
}

func sessionRowFromModel(session *pb.AdminSessionModel) sessionRow {
	return sessionRow{
		SessionId:               session.SessionId,
		TenantKey:               session.TenantKey,
		AccountId:               session.AccountId,
		FirstLoginAt:            dbTime(session.FirstLoginAt),
		LastQualifiedActivityAt: dbTime(session.LastQualifiedActivityAt),
		AbsoluteExpiresAt:       dbTime(session.AbsoluteExpiresAt),
		RevokedAt:               dbTime(session.RevokedAt),
		RevokeReason:            session.RevokeReason,
		AccountGeneration:       session.AccountGeneration,
		SuperAdminGeneration:    session.SuperAdminGeneration,
		SecurityGeneration:      session.SecurityGeneration,
		CurrentAccessDigest:     append([]byte(nil), session.CurrentAccessDigest...),
		AccessExpiresAt:         dbTime(session.AccessExpiresAt),
		CurrentRefreshDigest:    append([]byte(nil), session.CurrentRefreshDigest...),
		RefreshRotatedAt:        dbTime(session.RefreshRotatedAt),
		CreatedAt:               dbTime(session.CreatedAt),
		UpdatedAt:               dbTime(session.UpdatedAt),
	}
}

// FindLoginConsumption 在当前事务内按租户和登录结果 ID 读取唯一消费记录；不存在返回 nil。
func (t *gormTenantTransaction) FindLoginConsumption(
	ctx context.Context,
	tenantKey, loginResultID string,
) (*pb.AdminLoginConsumptionModel, error) {
	var row sessionLoginConsumptionRow
	err := t.tx.WithContext(ctx).
		Table(_TABLE_LOGIN_CONSUMPTIONS).
		Where("tenant_key = ? AND login_result_id = ?", tenantKey, loginResultID).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取登录声明消费失败: %w", err)
	}
	return row.toModel(), nil
}

// InsertLoginConsumption 在当前权威事务中写入登录结果唯一消费记录。
func (t *gormTenantTransaction) InsertLoginConsumption(
	ctx context.Context,
	consumption *pb.AdminLoginConsumptionModel,
) error {
	row := sessionLoginConsumptionRowFromModel(consumption)
	if err := t.tx.WithContext(ctx).Table(_TABLE_LOGIN_CONSUMPTIONS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入登录声明消费失败: %w", err)
	}
	return nil
}

// InsertSession 在当前权威事务中创建会话账本行，时间按 UTC 微秒绑定到 DATETIME(6)。
func (t *gormTenantTransaction) InsertSession(ctx context.Context, session *pb.AdminSessionModel) error {
	row := sessionRowFromModel(session)
	if err := t.tx.WithContext(ctx).Table(_TABLE_SESSIONS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入会话账本失败: %w", err)
	}
	return nil
}

// UpdateSession 在当前权威事务中按主键覆盖可变会话字段；代次、摘要、期限和吊销事实同事务生效。
func (t *gormTenantTransaction) UpdateSession(ctx context.Context, session *pb.AdminSessionModel) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_SESSIONS).
		Where("session_id = ? AND tenant_key = ?", session.SessionId, session.TenantKey).
		Updates(map[string]any{
			"first_login_at":             dbTime(session.FirstLoginAt),
			"last_qualified_activity_at": dbTime(session.LastQualifiedActivityAt),
			"absolute_expires_at":        dbTime(session.AbsoluteExpiresAt),
			"revoked_at":                 dbTime(session.RevokedAt),
			"revoke_reason":              session.RevokeReason,
			"account_generation":         session.AccountGeneration,
			"super_admin_generation":     session.SuperAdminGeneration,
			"security_generation":        session.SecurityGeneration,
			"current_access_digest":      session.CurrentAccessDigest,
			"access_expires_at":          dbTime(session.AccessExpiresAt),
			"current_refresh_digest":     session.CurrentRefreshDigest,
			"refresh_rotated_at":         dbTime(session.RefreshRotatedAt),
			"updated_at":                 dbTime(session.UpdatedAt),
		})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "更新会话账本失败: %w", result.Error)
	}
	// MySQL 默认按实际变化行计数；值相同（同一微秒重复记账）时 RowsAffected 可为 0，不据此误报。
	return nil
}

// FindRefreshHistory 在当前事务内按租户和旧 Refresh 摘要读取历史证明；不存在返回 nil。
func (t *gormTenantTransaction) FindRefreshHistory(
	ctx context.Context,
	tenantKey string,
	digest []byte,
) (*pb.AdminRefreshHistoryModel, error) {
	var row sessionRefreshHistoryRow
	err := t.tx.WithContext(ctx).
		Table(_TABLE_REFRESH_HISTORY).
		Where("tenant_key = ? AND refresh_digest = ?", tenantKey, digest).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取 Refresh 历史证明失败: %w", err)
	}
	return row.toModel(), nil
}

// InsertRefreshHistory 在当前权威事务中写入被轮换旧 Refresh 的历史证明。
func (t *gormTenantTransaction) InsertRefreshHistory(
	ctx context.Context,
	history *pb.AdminRefreshHistoryModel,
) error {
	row := sessionRefreshHistoryRowFromModel(history)
	if err := t.tx.WithContext(ctx).Table(_TABLE_REFRESH_HISTORY).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入 Refresh 历史证明失败: %w", err)
	}
	return nil
}

// RefreshAttemptUsed 判断同一会话的刷新尝试 ID 是否已被任一历史轮换使用。
func (t *gormTenantTransaction) RefreshAttemptUsed(
	ctx context.Context,
	tenantKey, sessionID, attemptID string,
) (bool, error) {
	var count int64
	err := t.tx.WithContext(ctx).
		Table(_TABLE_REFRESH_HISTORY).
		Where(
			"tenant_key = ? AND session_id = ? AND superseded_by_attempt_id = ?",
			tenantKey, sessionID, attemptID,
		).
		Count(&count).Error
	if err != nil {
		return false, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取刷新尝试占用失败: %w", err)
	}
	return count > 0, nil
}

// FindRefreshRetry 在当前事务内按租户、会话和尝试 ID 读取受保护重试材料；不存在返回 nil。
func (t *gormTenantTransaction) FindRefreshRetry(
	ctx context.Context,
	tenantKey, sessionID, attemptID string,
) (*pb.AdminRefreshRetryModel, error) {
	var row sessionRefreshRetryRow
	err := t.tx.WithContext(ctx).
		Table(_TABLE_REFRESH_RETRIES).
		Where(
			"tenant_key = ? AND session_id = ? AND refresh_attempt_id = ?",
			tenantKey, sessionID, attemptID,
		).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "读取刷新重试材料失败: %w", err)
	}
	return row.toModel(), nil
}

// InsertRefreshRetry 在当前权威事务中写入逻辑有过期的受保护重试材料。
func (t *gormTenantTransaction) InsertRefreshRetry(
	ctx context.Context,
	retry *pb.AdminRefreshRetryModel,
) error {
	row := sessionRefreshRetryRowFromModel(retry)
	if err := t.tx.WithContext(ctx).Table(_TABLE_REFRESH_RETRIES).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入刷新重试材料失败: %w", err)
	}
	return nil
}

// DeleteExpiredRefreshRetries 删除指定会话中逻辑过期立即不可读的重试材料，不触碰历史证明。
func (t *gormTenantTransaction) DeleteExpiredRefreshRetries(
	ctx context.Context,
	tenantKey, sessionID string,
	at int64,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_REFRESH_RETRIES).
		Where(
			"tenant_key = ? AND session_id = ? AND logical_expires_at <= ?",
			tenantKey, sessionID, time.UnixMicro(at).UTC(),
		).
		Delete(&sessionRefreshRetryRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "清理过期刷新重试材料失败: %w", result.Error)
	}
	return nil
}
