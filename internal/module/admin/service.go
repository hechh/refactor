package admin

// 本文件实现账号资格、资料、任职归属和超管资格的证据合并用例。
// 目录证据在取得租户写锁之前采集；事务内先核对证据依据版本与本地事实版本，再提交账号、关系与代次变化。
// 自动资格变更先提交权威状态，再在独立事务中尝试追加安全审计；审计失败不回滚已经生效的止损结果。

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_QUALIFICATION_DEFAULT_SOURCE       = "feishu_directory"
	_QUALIFICATION_LOGIN_SOURCE         = "login"
	_QUALIFICATION_AUDIT_ACTOR_TYPE     = "system"
	_QUALIFICATION_AUDIT_ACTOR_ID       = "feishu_directory"
	_QUALIFICATION_AUDIT_TARGET_TYPE    = "account"
	_LOGIN_REASON_QUALIFICATION_UNAVAIL = "qualification_unavailable"
	_LOGIN_REASON_ACCOUNT_DISABLED      = "account_disabled"

	_AUDIT_ACTION_ACCOUNT_CREATED           = "admin.qualification.account_created"
	_AUDIT_ACTION_ACTIVE_CONFIRMED          = "admin.qualification.active_confirmed"
	_AUDIT_ACTION_TEMPORARILY_SUSPENDED     = "admin.qualification.temporarily_suspended"
	_AUDIT_ACTION_DEPARTED                  = "admin.qualification.departed"
	_AUDIT_ACTION_ATTRIBUTION_PENDING       = "admin.qualification.attribution_pending"
	_AUDIT_ACTION_ATTRIBUTION_CLEARED       = "admin.qualification.attribution_cleared"
	_AUDIT_ACTION_OLD_NOTICE_IGNORED        = "admin.qualification.old_notice_ignored"
	_AUDIT_ACTION_SUPER_ADMIN_GRANTED       = "admin.super_admin.granted"
	_AUDIT_ACTION_SUPER_ADMIN_RECOVERED     = "admin.super_admin.recovered"
	_AUDIT_ACTION_SUPER_ADMIN_REVOKED       = "admin.super_admin.revoked"
	_AUDIT_ACTION_SUPER_ADMIN_UNAVAILABLE   = "admin.super_admin.unavailable"
	_AUDIT_ACTION_SUPER_ADMIN_STATE_CHANGED = "admin.super_admin.state_changed"
	_AUDIT_ACTION_PROFILE_UPDATED           = "admin.account.profile_updated"
	_AUDIT_ACTION_BINDINGS_SYNCED           = "admin.account.bindings_synced"
	_AUDIT_ACTION_QUALIFICATION_UPDATED     = "admin.qualification.updated"
)

// EmploymentOutcome 是归一化任职证据的结论；零值表示本次未取得可用证据，不能当作离职。
type EmploymentOutcome string

const (
	// EmploymentUnknown 表示缺失、超时或字段不可用，不得据此改变账号资格。
	EmploymentUnknown EmploymentOutcome = ""
	// EmploymentActive 表示已明确确认当前任职有效。
	EmploymentActive EmploymentOutcome = "active"
	// EmploymentSuspended 表示飞书侧临时停用当前任职，保留绑定但阻断登录。
	EmploymentSuspended EmploymentOutcome = "temporarily_suspended"
	// EmploymentDeparted 表示一段任职已结束，须结合归属判断是否属于当前任职。
	EmploymentDeparted EmploymentOutcome = "departed"
)

// TenureAttribution 表示离职或停用证据的任职归属；未确认归属不得按旧通知忽略。
type TenureAttribution string

const (
	// TenureAttributionUnknown 表示尚未能证明属于当前或上一段任职。
	TenureAttributionUnknown TenureAttribution = ""
	// TenureAttributionCurrent 表示证据属于当前这一段任职。
	TenureAttributionCurrent TenureAttribution = "current"
	// TenureAttributionPrevious 表示已证明属于上一段任职的迟到通知。
	TenureAttributionPrevious TenureAttribution = "previous"
)

// SuperAdminOutcome 是归一化超管资格证据的结论；零值表示暂不可核验，不是明确否定。
type SuperAdminOutcome string

const (
	// SuperAdminUnavailable 表示超管资格暂不可核验，只暂停内置组特权。
	SuperAdminUnavailable SuperAdminOutcome = ""
	// SuperAdminEligible 表示已明确确认具备超管资格。
	SuperAdminEligible SuperAdminOutcome = "eligible"
	// SuperAdminIneligible 表示已明确确认不具备或撤销超管资格。
	SuperAdminIneligible SuperAdminOutcome = "ineligible"
)

// EmploymentEvidence 是一项独立的任职证据。
type EmploymentEvidence struct {
	Outcome     EmploymentOutcome // 归一化后的任职结论；零值表示未取得可用证据
	Attribution TenureAttribution // 否定结论的任职归属；不能以到达时间代替归属证据
}

// SuperAdminEvidence 是一项独立的超管资格证据。
type SuperAdminEvidence struct {
	Outcome SuperAdminOutcome // 归一化后的超管资格结论；零值表示暂不可核验
}

// ProfileEvidence 是四项可独立缺失的资料证据；nil 字段表示本次未取得该字段，不得清空已有资料。
type ProfileEvidence struct {
	Name       *string // 员工姓名；nil 表示缺失
	AvatarURL  *string // 头像地址；nil 表示缺失
	Department *string // 部门；nil 表示缺失
	JobTitle   *string // 职位；nil 表示缺失
}

// DirectoryEvidence 是同一可信租户员工的独立证据集合。
// 任职、超管和资料互不填充：某类缺失只能保留该类零值，不能伪装成其他类的明确结论。
// TenantKey 与 UnionID 必须回显查询使用的可信租户和员工主体，防止错配证据覆盖其他员工。
type DirectoryEvidence struct {
	TenantKey  string             // 证据绑定的可信租户
	UnionID    string             // 证据绑定的员工 union_id
	Employment EmploymentEvidence // 任职证据
	SuperAdmin SuperAdminEvidence // 超管资格证据
	Profile    ProfileEvidence    // 四项资料证据
}

// IDirectory 是 admin 模块定义的通讯录查询使用方接口。
// 输入只接受已由可信声明确认的租户和员工 union_id；单个维度缺失或不可用时保留零值，
// 调用级失败返回 error，且实现不得以空结果填充成明确否定。
type IDirectory interface {
	LookupEmployee(ctx context.Context, tenantKey string, unionID string) (DirectoryEvidence, error)
}

// QualificationObservation 是一次已归一化目录证据观察。
// BasisVersion 是采集目录证据前读取到的账号 evidence_version；合并时它必须仍等于本地版本。
type QualificationObservation struct {
	TenantKey    string            // 可信租户标识
	UnionID      string            // 员工 union_id
	BasisVersion uint64            // 采集证据前的本地资格证据版本
	Evidence     DirectoryEvidence // 本次独立取得的三类证据
	Source       string            // 审计来源；空时使用默认自动来源
	TraceID      string            // 关联本次处理的链路标识
}

// QualificationDecision 是资格证据合并的处理结论。
type QualificationDecision string

const (
	// QualificationDecisionApplied 表示证据已改变权威状态或关系并成功提交。
	QualificationDecisionApplied QualificationDecision = "applied"
	// QualificationDecisionUnchanged 表示证据已核对但当前事实无需变化。
	QualificationDecisionUnchanged QualificationDecision = "unchanged"
	// QualificationDecisionStale 表示依据版本已被本地新事实取代，本次证据不能覆盖。
	QualificationDecisionStale QualificationDecision = "stale"
	// QualificationDecisionOldNoticeIgnored 表示已证明属于上一段任职的通知仅留审计。
	QualificationDecisionOldNoticeIgnored QualificationDecision = "old_notice_ignored"
	// QualificationDecisionNoAccount 表示回调或复核针对尚无账号的员工，本用例不建号。
	QualificationDecisionNoAccount QualificationDecision = "no_account"
)

// QualificationOutcome 是一次资格证据合并的实际效果；Account 是提交后的账号副本。
type QualificationOutcome struct {
	Decision                 QualificationDecision // 本次处理结论
	Account                  *pb.AdminAccountModel // 提交后账号副本；无账号时为 nil
	AccountCreated           bool                  // 本次是否新建账号
	StopLoss                 bool                  // 本次是否触发了自动止损（停止资格或超管撤权）
	RequiresReview           bool                  // 账号是否停留在待归属复核状态
	AuditRecorded            bool                  // 提交后安全审计是否成功追加
	AuditFailure             error                 // 提交后审计失败原因；权威状态已生效
	RemovedGroupIDs          []string              // 本次移除的账号绑定组稳定 ID
	RemovedDelegateGroupIDs  []string              // 本次移除的委派组稳定 ID
	BumpedDelegationGroupIDs []string              // 本次推进委派版本的组稳定 ID
}

// LoginIdentity 是登录声明通过可信校验后得到的租户和员工主体；不接受 open_id 或自报状态。
type LoginIdentity struct {
	TenantKey string // 可信租户标识
	UnionID   string // 员工 union_id
	Source    string // 审计来源；空时使用登录来源
	TraceID   string // 关联本次登录的链路标识
}

// LoginEligibility 是登录资格裁决结果。Allowed=false 时 Code 是业务拒绝码；
// 返回 error 表示本轮裁决未完成或内部失败，不代表账号资格已经变化。
type LoginEligibility struct {
	Allowed        bool                  // 是否允许建立新会话
	Code           pb.ErrorCode          // 不允许时的业务拒绝码；允许时为 UNSPECIFIED
	Reason         string                // 稳定内部原因，不直接作为公开消息
	Account        *pb.AdminAccountModel // 裁决后的账号副本
	AccountCreated bool                  // 本次是否首次建号
	Outcome        QualificationOutcome  // 本次证据合并的详细结果
}

// QualificationService 编排账号资格证据合并；目录查询在写锁外，状态变化经权威事务提交。
type QualificationService struct {
	store     *adminStore            // 权威租户事务入口
	directory IDirectory             // 飞书通讯录使用方接口；可为 nil，仅 ApplyQualification 时可不使用
	newID     func() (string, error) // 内部主键生成器；测试可注入确定性输出
}

// newQualificationService 创建资格用例服务；store 必填，directory 只在登录资格解析时使用。
func newQualificationService(store *adminStore, directory IDirectory) (*QualificationService, error) {
	if store == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建资格用例服务失败: 权威事务入口未配置")
	}
	return &QualificationService{store: store, directory: directory, newID: newQualificationID}, nil
}

// newQualificationID 生成 32 位小写十六进制内部 ID；密码学随机源失败时不上报部分结果。
func newQualificationID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// ResolveLoginEligibility 在取锁前读取依据版本并查询目录，再在权威事务内合并证据。
// 目录调用失败返回带 QUALIFICATION_UNAVAILABLE 语义的错误且不改变账号；
// 业务拒绝以 Allowed=false 返回。返回 error 时不建立会话，调用方不得把未完成裁决当作允许。
func (s *QualificationService) ResolveLoginEligibility(
	ctx context.Context,
	identity LoginIdentity,
) (LoginEligibility, error) {
	ctx = nonNilContext(ctx)
	if err := validateLoginIdentity(identity); err != nil {
		return LoginEligibility{}, err
	}
	if s.directory == nil {
		return LoginEligibility{}, uerror.New(pb.ErrorCode_INTERNAL, "解析登录资格失败: 通讯录端口未配置")
	}
	basisVersion, err := s.readQualificationEvidenceVersion(ctx, identity.TenantKey, identity.UnionID)
	if err != nil {
		return LoginEligibility{}, err
	}
	evidence, err := s.directory.LookupEmployee(ctx, identity.TenantKey, identity.UnionID)
	if err != nil {
		return LoginEligibility{}, uerror.Errorf(
			pb.ErrorCode_QUALIFICATION_UNAVAILABLE,
			"查询员工资格失败: %w",
			err,
		)
	}
	source := identity.Source
	if strings.TrimSpace(source) == "" {
		source = _QUALIFICATION_LOGIN_SOURCE
	}
	observation := QualificationObservation{
		TenantKey:    identity.TenantKey,
		UnionID:      identity.UnionID,
		BasisVersion: basisVersion,
		Evidence:     evidence,
		Source:       source,
		TraceID:      identity.TraceID,
	}
	outcome, err := s.applyQualification(ctx, observation, true)
	if err != nil {
		return LoginEligibility{
			Account:        outcome.Account,
			AccountCreated: outcome.AccountCreated,
			Outcome:        outcome,
		}, err
	}
	return decideLoginEligibility(outcome, evidence), nil
}

// ApplyQualification 合并一条已归一化的目录证据，为复核与回调幂等更新已有账号的状态和关系。
// 它不创建账号；首次登录建号由 ResolveLoginEligibility 完成。依据版本与本地不一致时整条证据
// 视为陈旧而不覆盖事实。自动变更先提交权威状态再尝试审计，审计失败通过 AuditFailure 报告。
func (s *QualificationService) ApplyQualification(
	ctx context.Context,
	observation QualificationObservation,
) (QualificationOutcome, error) {
	return s.applyQualification(ctx, observation, false)
}

// applyQualification 是登录建号与复核共用的权威合并入口。
func (s *QualificationService) applyQualification(
	ctx context.Context,
	observation QualificationObservation,
	createAccount bool,
) (QualificationOutcome, error) {
	ctx = nonNilContext(ctx)
	if err := validateQualificationObservation(observation); err != nil {
		return QualificationOutcome{}, err
	}
	if strings.TrimSpace(observation.Source) == "" {
		observation.Source = _QUALIFICATION_DEFAULT_SOURCE
	}
	var change *qualificationChange
	err := s.store.withTenantTx(ctx, observation.TenantKey, func(ctx context.Context, tx *tenantTx) error {
		planned, err := s.planQualification(tx.snapshot, observation, createAccount, tx.readAt)
		if err != nil {
			return err
		}
		if planned.changed {
			writer, ok := tx.backend.(IQualificationStateWriter)
			if !ok {
				return uerror.New(pb.ErrorCode_INTERNAL, "资格合并失败: 权威事务未提供资格写原语")
			}
			if err := persistQualificationChange(ctx, writer, planned); err != nil {
				return err
			}
		}
		change = planned
		return nil
	})
	if err != nil {
		return QualificationOutcome{}, err
	}
	outcome := qualificationOutcomeFromChange(change)
	if change.audit != nil {
		auditErr := s.appendQualificationAudit(ctx, change.audit)
		outcome.AuditRecorded = auditErr == nil
		outcome.AuditFailure = auditErr
	}
	return outcome, nil
}

// appendQualificationAudit 在独立事务中尝试追加审计；失败不回滚已提交的权威状态。
func (s *QualificationService) appendQualificationAudit(
	ctx context.Context,
	audit *pb.AdminAuditModel,
) error {
	if audit == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "追加资格审计失败: 审计记录为空")
	}
	return s.store.withTenantTx(ctx, audit.TenantKey, func(ctx context.Context, tx *tenantTx) error {
		return tx.appendAudit(ctx, audit)
	})
}

// readQualificationEvidenceVersion 以只读权威快照取得该员工当前已落地的资格证据版本。
func (s *QualificationService) readQualificationEvidenceVersion(
	ctx context.Context,
	tenantKey, unionID string,
) (uint64, error) {
	var basisVersion uint64
	err := s.store.withTenantReadSnapshot(
		ctx,
		tenantKey,
		func(_ context.Context, snapshot *AuthoritativeSnapshot) error {
			account, err := findQualificationAccount(snapshot, tenantKey, unionID)
			if err != nil {
				return err
			}
			if account != nil {
				basisVersion = account.EvidenceVersion
			}
			return nil
		},
	)
	if err != nil {
		return 0, err
	}
	return basisVersion, nil
}

// validateLoginIdentity 拒绝空白可信主体；登录声明本身的签名与时限校验属于会话入口。
func validateLoginIdentity(identity LoginIdentity) error {
	if strings.TrimSpace(identity.TenantKey) == "" {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "登录身份缺少可信租户标识")
	}
	if strings.TrimSpace(identity.UnionID) == "" {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "登录身份缺少可信员工 union_id")
	}
	return nil
}

// validateQualificationObservation 校验可信主体并拒绝与查询身份不一致的外部证据。
func validateQualificationObservation(observation QualificationObservation) error {
	if strings.TrimSpace(observation.TenantKey) == "" {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "资格证据缺少可信租户标识")
	}
	if strings.TrimSpace(observation.UnionID) == "" {
		return uerror.New(pb.ErrorCode_INVALID_REQUEST, "资格证据缺少可信员工 union_id")
	}
	if observation.Evidence.TenantKey != observation.TenantKey ||
		observation.Evidence.UnionID != observation.UnionID {
		return uerror.New(pb.ErrorCode_INVALID_CREDENTIAL, "资格证据与可信租户或员工主体不一致")
	}
	return nil
}

// qualificationFlags 记录一次证据评估产生的业务变化，用于决定审计动作和幂等结论。
type qualificationFlags struct {
	qualificationStateChanged bool // 任职资格状态发生迁移
	activeVerified            bool // 本次成功确认在职刷新了核验时间
	superStateChanged         bool // 超管资格状态发生迁移
	superGranted              bool // 首次授予或撤销后重新授予
	superRecovered            bool // 暂挂后重新确认恢复原特权
	superRevoked              bool // 明确撤销超管资格
	superPaused               bool // 超管资格暂不可核验导致暂停
	superEligible             bool // 本次证据明确肯定超管资格，需要确保内置组绑定
	superIneligible           bool // 本次证据明确否定超管资格，需要移除内置组绑定
	oldNoticeIgnored          bool // 已证属于上一段任职的迟到通知
	departedCleanup           bool // 本次证据确认当前任职结束，需要清理普通绑定与委派
	attributionCleared        bool // 待归属的旧通知被证明属于上一段任职，解除暂停
	profileChanged            bool // 本次资料字段发生变化
	stopLoss                  bool // 本次变化触发自动止损
}

// qualificationGroupVersion 是一个受委派清理影响、需要推进版本的角色组副本。
type qualificationGroupVersion struct {
	group *pb.AdminRoleGroupModel // 已推进 delegation_version 的角色组副本
}

// qualificationChange 是单次证据合并的计划和实际写入结果，仅存活于一次事务处理。
type qualificationChange struct {
	decision                 QualificationDecision
	before                   *pb.AdminAccountModel
	after                    *pb.AdminAccountModel
	created                  bool
	changed                  bool
	stopLoss                 bool
	requiresReview           bool
	oldNotice                bool
	builtinGroupID           string
	addBuiltinMember         bool
	removeBuiltinMember      bool
	removedOrdinaryGroupIDs  []string
	removedDelegateGroupIDs  []string
	delegationVersionUpdates []qualificationGroupVersion
	auditAction              string
	audit                    *pb.AdminAuditModel
	at                       int64
}

// planQualification 在已取得写锁的权威快照上规划合并；外部 I/O 不在此路径执行。
func (s *QualificationService) planQualification(
	snapshot *AuthoritativeSnapshot,
	observation QualificationObservation,
	createAccount bool,
	readAt time.Time,
) (*qualificationChange, error) {
	account, err := findQualificationAccount(snapshot, observation.TenantKey, observation.UnionID)
	if err != nil {
		return nil, err
	}
	if account == nil {
		if !createAccount || !qualificationCreatesAccount(observation.Evidence) {
			return &qualificationChange{decision: QualificationDecisionNoAccount}, nil
		}
		return s.createQualificationChange(snapshot, observation, readAt)
	}
	if observation.BasisVersion != account.EvidenceVersion {
		return &qualificationChange{
			decision: QualificationDecisionStale,
			before:   cloneQualificationAccount(account),
			after:    cloneQualificationAccount(account),
		}, nil
	}
	change := evaluateQualification(
		account,
		cloneQualificationAccount(account),
		false,
		snapshot,
		observation,
		readAt,
	)
	if err := s.completeQualificationChange(change, snapshot, observation); err != nil {
		return nil, err
	}
	return change, nil
}

// createQualificationChange 为登录流程首次明确的任职结论建立账号并评估证据。
func (s *QualificationService) createQualificationChange(
	snapshot *AuthoritativeSnapshot,
	observation QualificationObservation,
	readAt time.Time,
) (*qualificationChange, error) {
	id, err := s.newID()
	if err != nil {
		return nil, uerror.Errorf(pb.ErrorCode_INTERNAL, "生成账号 ID 失败: %w", err)
	}
	fresh := newQualificationAccount(id, observation.TenantKey, observation.UnionID, readAt)
	change := evaluateQualification(nil, fresh, true, snapshot, observation, readAt)
	if err := s.completeQualificationChange(change, snapshot, observation); err != nil {
		return nil, err
	}
	return change, nil
}

// qualificationCreatesAccount 判断一次登录证据是否足以首次建号；缺失证据不会创建账号。
func qualificationCreatesAccount(evidence DirectoryEvidence) bool {
	switch evidence.Employment.Outcome {
	case EmploymentActive:
		return true
	case EmploymentSuspended, EmploymentDeparted:
		return evidence.Employment.Attribution != TenureAttributionPrevious
	default:
		return false
	}
}

// findQualificationAccount 按可信租户和 union_id 定位唯一账号；重复记录视为内部数据故障。
func findQualificationAccount(
	snapshot *AuthoritativeSnapshot,
	tenantKey, unionID string,
) (*pb.AdminAccountModel, error) {
	var found *pb.AdminAccountModel
	for _, account := range snapshot.Accounts {
		if account == nil || account.TenantKey != tenantKey || account.UnionId != unionID {
			continue
		}
		if found != nil {
			return nil, uerror.New(pb.ErrorCode_INTERNAL, "读取账号失败: 同一租户和 union_id 存在重复账号")
		}
		found = account
	}
	return found, nil
}

// newQualificationAccount 构造首次建号的初始账号；初值遵守模型对绑定版本与代次的约定。
func newQualificationAccount(
	id, tenantKey, unionID string,
	at time.Time,
) *pb.AdminAccountModel {
	micros := at.UnixMicro()
	return &pb.AdminAccountModel{
		Id:                 id,
		TenantKey:          tenantKey,
		UnionId:            unionID,
		QualificationState: pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_UNKNOWN,
		SuperAdminState:    pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE,
		BindingVersion:     1,
		CreatedAt:          micros,
		UpdatedAt:          micros,
	}
}

// cloneQualificationAccount 为计划、审计和返回值复制账号，避免暴露事务内可变指针。
func cloneQualificationAccount(account *pb.AdminAccountModel) *pb.AdminAccountModel {
	if account == nil {
		return nil
	}
	return proto.Clone(account).(*pb.AdminAccountModel)
}

// evaluateQualification 在账号副本上应用三类独立证据并计算关系变化，不执行持久化。
func evaluateQualification(
	before *pb.AdminAccountModel,
	after *pb.AdminAccountModel,
	created bool,
	snapshot *AuthoritativeSnapshot,
	observation QualificationObservation,
	readAt time.Time,
) *qualificationChange {
	flags := &qualificationFlags{}
	builtinGroupID := qualificationBuiltinGroupID(snapshot.RoleGroups)
	memberGroupIDs, delegateGroupIDs := qualificationRelationIDs(snapshot, after.Id)
	applyEmploymentEvidence(after, observation.Evidence.Employment, readAt, created, flags)
	applySuperAdminEvidence(after, observation.Evidence.SuperAdmin, flags)
	if applyProfileEvidence(after, observation.Evidence.Profile) {
		flags.profileChanged = true
	}
	change := &qualificationChange{
		before:         before,
		after:          after,
		created:        created,
		builtinGroupID: builtinGroupID,
		at:             readAt.UnixMicro(),
	}
	accountBindingChanged := applyQualificationRelationships(
		change,
		flags,
		snapshot,
		builtinGroupID,
		memberGroupIDs,
		delegateGroupIDs,
		readAt,
	)
	finishQualificationChange(change, flags, accountBindingChanged, readAt)
	return change
}

// applyEmploymentEvidence 把归一化任职结论映射为资格状态和全端撤销代次变化。
func applyEmploymentEvidence(
	account *pb.AdminAccountModel,
	evidence EmploymentEvidence,
	readAt time.Time,
	created bool,
	flags *qualificationFlags,
) {
	oldState := account.QualificationState
	switch evidence.Outcome {
	case EmploymentActive:
		if oldState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE ||
			account.LastVerifiedAt != readAt.UnixMicro() {
			flags.activeVerified = true
		}
		if oldState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
			flags.qualificationStateChanged = true
		}
		account.QualificationState = pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE
		account.LastVerifiedAt = readAt.UnixMicro()
	case EmploymentSuspended:
		if evidence.Attribution == TenureAttributionPrevious {
			// 已证明属于上一段任职的旧停用通知不得影响当前任职。
			flags.oldNoticeIgnored = true
			return
		}
		applyBlockingEmploymentState(
			account,
			pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED,
			created,
			flags,
		)
	case EmploymentDeparted:
		switch evidence.Attribution {
		case TenureAttributionPrevious:
			flags.oldNoticeIgnored = true
			if account.QualificationState ==
				pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING {
				// 待归属事项已证实属于上一段任职：解除暂停但不回退已推进的撤销代次，
				// 因此本段绑定保留，旧会话仍不能复活，新的核验由后续登录或复核恢复。
				account.QualificationState =
					pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE
				flags.qualificationStateChanged = true
				flags.attributionCleared = true
			}
		case TenureAttributionCurrent:
			applyBlockingEmploymentState(
				account,
				pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED,
				created,
				flags,
			)
			flags.departedCleanup = true
		default:
			applyBlockingEmploymentState(
				account,
				pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING,
				created,
				flags,
			)
		}
	}
}

// applyBlockingEmploymentState 把账号迁入阻断资格状态，并为既有账号推进全端撤销代次。
func applyBlockingEmploymentState(
	account *pb.AdminAccountModel,
	target pb.AdminQualificationState,
	created bool,
	flags *qualificationFlags,
) {
	if account.QualificationState == target {
		return
	}
	account.QualificationState = target
	flags.qualificationStateChanged = true
	if !created {
		account.AccountGeneration++
		flags.stopLoss = true
	}
}

// applySuperAdminEvidence 把超管资格证据映射为独立资格代次和内置组绑定需求。
// 会话签发只应在账号为 ELIGIBLE 时记录当前代次，其他状态记录 0；刷新不改代次。
// 因此暂挂解除只恢复原先已具备特权的有效会话，暂挂期间签发或从未具备特权的会话不会升权。
func applySuperAdminEvidence(
	account *pb.AdminAccountModel,
	evidence SuperAdminEvidence,
	flags *qualificationFlags,
) {
	oldState := account.SuperAdminState
	switch evidence.Outcome {
	case SuperAdminEligible:
		flags.superEligible = true
		if oldState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			return
		}
		if oldState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE &&
			account.SuperAdminGeneration > 0 {
			flags.superRecovered = true
		} else {
			account.SuperAdminGeneration++
			flags.superGranted = true
		}
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE
		flags.superStateChanged = true
	case SuperAdminIneligible:
		flags.superIneligible = true
		if oldState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			return
		}
		if oldState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE ||
			account.SuperAdminGeneration > 0 {
			account.SuperAdminGeneration++
			flags.superRevoked = true
			flags.stopLoss = true
		}
		account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE
		flags.superStateChanged = true
	case SuperAdminUnavailable:
		if oldState == pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE {
			account.SuperAdminState = pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE
			flags.superPaused = true
			flags.stopLoss = true
			flags.superStateChanged = true
		}
	}
}

// applyProfileEvidence 只写入本次实际取得的字段，缺失字段保持原值；返回是否发生变化。
func applyProfileEvidence(account *pb.AdminAccountModel, evidence ProfileEvidence) bool {
	changed := false
	if evidence.Name != nil && account.Name != *evidence.Name {
		account.Name = *evidence.Name
		changed = true
	}
	if evidence.AvatarURL != nil && account.AvatarUrl != *evidence.AvatarURL {
		account.AvatarUrl = *evidence.AvatarURL
		changed = true
	}
	if evidence.Department != nil && account.Department != *evidence.Department {
		account.Department = *evidence.Department
		changed = true
	}
	if evidence.JobTitle != nil && account.JobTitle != *evidence.JobTitle {
		account.JobTitle = *evidence.JobTitle
		changed = true
	}
	return changed
}

// qualificationBuiltinGroupID 返回内置超管组稳定 ID；只有显式非空 builtin_key 才算内置组。
func qualificationBuiltinGroupID(groups []*pb.AdminRoleGroupModel) string {
	for _, group := range groups {
		if group != nil && group.BuiltinKey != "" {
			return group.Id
		}
	}
	return ""
}

// qualificationRelationIDs 返回指定账号当前绑定的组和委派组稳定 ID，均按稳定顺序排列。
func qualificationRelationIDs(snapshot *AuthoritativeSnapshot, accountID string) ([]string, []string) {
	memberSet := make(map[string]struct{})
	for _, member := range snapshot.GroupMembers {
		if member != nil && member.AccountId == accountID {
			memberSet[member.GroupId] = struct{}{}
		}
	}
	delegateSet := make(map[string]struct{})
	for _, delegate := range snapshot.GroupDelegates {
		if delegate != nil && delegate.AccountId == accountID {
			delegateSet[delegate.GroupId] = struct{}{}
		}
	}
	return sortedQualificationKeys(memberSet), sortedQualificationKeys(delegateSet)
}

// sortedQualificationKeys 把集合转换为稳定排序的字符串切片。
func sortedQualificationKeys(set map[string]struct{}) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// applyQualificationRelationships 计算普通绑定清理、超管内置组同步以及受影响委派版本。
func applyQualificationRelationships(
	change *qualificationChange,
	flags *qualificationFlags,
	snapshot *AuthoritativeSnapshot,
	builtinGroupID string,
	memberGroupIDs, delegateGroupIDs []string,
	readAt time.Time,
) bool {
	hasBuiltin := builtinGroupID != "" && slices.Contains(memberGroupIDs, builtinGroupID)
	if flags.superEligible && builtinGroupID != "" && !hasBuiltin {
		change.addBuiltinMember = true
	}
	if flags.superIneligible && hasBuiltin {
		change.removeBuiltinMember = true
	}
	if flags.departedCleanup {
		for _, groupID := range memberGroupIDs {
			if groupID != builtinGroupID {
				change.removedOrdinaryGroupIDs = append(change.removedOrdinaryGroupIDs, groupID)
			}
		}
		change.removedDelegateGroupIDs = append(change.removedDelegateGroupIDs, delegateGroupIDs...)
	}
	slices.Sort(change.removedOrdinaryGroupIDs)
	slices.Sort(change.removedDelegateGroupIDs)
	accountBindingChanged := len(change.removedOrdinaryGroupIDs) > 0 ||
		change.addBuiltinMember || change.removeBuiltinMember
	if accountBindingChanged {
		change.after.BindingVersion++
	}
	change.delegationVersionUpdates = bumpedRoleGroupDelegationVersions(
		snapshot.RoleGroups,
		change.removedDelegateGroupIDs,
		readAt,
	)
	return accountBindingChanged
}

// bumpedRoleGroupDelegationVersions 为每个受委派清理影响的组生成推进版本后的副本。
func bumpedRoleGroupDelegationVersions(
	groups []*pb.AdminRoleGroupModel,
	removedGroupIDs []string,
	readAt time.Time,
) []qualificationGroupVersion {
	if len(removedGroupIDs) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(removedGroupIDs))
	for _, groupID := range removedGroupIDs {
		wanted[groupID] = struct{}{}
	}
	updates := make([]qualificationGroupVersion, 0, len(wanted))
	for _, group := range groups {
		if group == nil {
			continue
		}
		if _, ok := wanted[group.Id]; !ok {
			continue
		}
		bumped := proto.Clone(group).(*pb.AdminRoleGroupModel)
		bumped.DelegationVersion++
		bumped.UpdatedAt = readAt.UnixMicro()
		updates = append(updates, qualificationGroupVersion{group: bumped})
	}
	sort.Slice(updates, func(i, j int) bool {
		return updates[i].group.Id < updates[j].group.Id
	})
	return updates
}

// finishQualificationChange 根据实际变化设置版本、结论和审计动作。
func finishQualificationChange(
	change *qualificationChange,
	flags *qualificationFlags,
	accountBindingChanged bool,
	readAt time.Time,
) {
	changed := change.created || flags.qualificationStateChanged || flags.activeVerified ||
		flags.superStateChanged || flags.superGranted || flags.superRecovered ||
		flags.superRevoked || flags.superPaused || flags.profileChanged ||
		accountBindingChanged || len(change.removedDelegateGroupIDs) > 0
	if !change.created && !changed && change.before != nil {
		changed = !proto.Equal(change.before, change.after)
	}
	if changed {
		change.after.EvidenceVersion++
		change.after.UpdatedAt = readAt.UnixMicro()
		change.changed = true
		change.decision = QualificationDecisionApplied
		change.auditAction = qualificationAuditAction(change, flags, accountBindingChanged)
	} else if flags.oldNoticeIgnored {
		change.oldNotice = true
		change.decision = QualificationDecisionOldNoticeIgnored
		change.auditAction = _AUDIT_ACTION_OLD_NOTICE_IGNORED
	} else {
		change.decision = QualificationDecisionUnchanged
	}
	change.stopLoss = flags.stopLoss
	change.requiresReview = change.after.QualificationState ==
		pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING
}

// qualificationAuditAction 按最显著的业务效果选择一个稳定审计动作标识。
func qualificationAuditAction(
	change *qualificationChange,
	flags *qualificationFlags,
	accountBindingChanged bool,
) string {
	if change.created {
		return _AUDIT_ACTION_ACCOUNT_CREATED
	}
	if flags.attributionCleared {
		return _AUDIT_ACTION_ATTRIBUTION_CLEARED
	}
	if flags.qualificationStateChanged {
		switch change.after.QualificationState {
		case pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_DEPARTED:
			return _AUDIT_ACTION_DEPARTED
		case pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ATTRIBUTION_PENDING:
			return _AUDIT_ACTION_ATTRIBUTION_PENDING
		case pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_TEMPORARILY_SUSPENDED:
			return _AUDIT_ACTION_TEMPORARILY_SUSPENDED
		case pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE:
			return _AUDIT_ACTION_ACTIVE_CONFIRMED
		}
	}
	switch {
	case flags.activeVerified:
		return _AUDIT_ACTION_ACTIVE_CONFIRMED
	case flags.superRevoked:
		return _AUDIT_ACTION_SUPER_ADMIN_REVOKED
	case flags.superPaused:
		return _AUDIT_ACTION_SUPER_ADMIN_UNAVAILABLE
	case flags.superGranted:
		return _AUDIT_ACTION_SUPER_ADMIN_GRANTED
	case flags.superRecovered:
		return _AUDIT_ACTION_SUPER_ADMIN_RECOVERED
	case flags.profileChanged:
		return _AUDIT_ACTION_PROFILE_UPDATED
	case flags.superStateChanged:
		return _AUDIT_ACTION_SUPER_ADMIN_STATE_CHANGED
	case accountBindingChanged:
		return _AUDIT_ACTION_BINDINGS_SYNCED
	case flags.oldNoticeIgnored:
		return _AUDIT_ACTION_OLD_NOTICE_IGNORED
	default:
		return _AUDIT_ACTION_QUALIFICATION_UPDATED
	}
}

// qualificationAuditRecord 是允许落入审计快照的账号与关系字段，不含凭证或原始回调体。
type qualificationAuditRecord struct {
	AccountID            string   `json:"account_id"`
	TenantKey            string   `json:"tenant_key"`
	UnionID              string   `json:"union_id"`
	Name                 string   `json:"name"`
	AvatarURL            string   `json:"avatar_url"`
	Department           string   `json:"department"`
	JobTitle             string   `json:"job_title"`
	ManuallyDisabled     bool     `json:"manually_disabled"`
	QualificationState   string   `json:"qualification_state"`
	SuperAdminState      string   `json:"super_admin_state"`
	LastVerifiedAt       int64    `json:"last_verified_at"`
	EvidenceVersion      uint64   `json:"evidence_version"`
	AccountGeneration    uint64   `json:"account_generation"`
	SuperAdminGeneration uint64   `json:"super_admin_generation"`
	BindingVersion       uint64   `json:"binding_version"`
	GroupIDs             []string `json:"group_ids"`
	DelegatedGroupIDs    []string `json:"delegated_group_ids"`
	UpdatedAt            int64    `json:"updated_at"`
}

// qualificationAuditJSON 把账号和关系快照编码为审计明文；无前态时返回空串。
func qualificationAuditJSON(
	account *pb.AdminAccountModel,
	memberGroupIDs, delegateGroupIDs []string,
) (string, error) {
	if account == nil {
		return "", nil
	}
	record := qualificationAuditRecord{
		AccountID:            account.Id,
		TenantKey:            account.TenantKey,
		UnionID:              account.UnionId,
		Name:                 account.Name,
		AvatarURL:            account.AvatarUrl,
		Department:           account.Department,
		JobTitle:             account.JobTitle,
		ManuallyDisabled:     account.ManuallyDisabled,
		QualificationState:   account.QualificationState.String(),
		SuperAdminState:      account.SuperAdminState.String(),
		LastVerifiedAt:       account.LastVerifiedAt,
		EvidenceVersion:      account.EvidenceVersion,
		AccountGeneration:    account.AccountGeneration,
		SuperAdminGeneration: account.SuperAdminGeneration,
		BindingVersion:       account.BindingVersion,
		GroupIDs:             append([]string{}, memberGroupIDs...),
		DelegatedGroupIDs:    append([]string{}, delegateGroupIDs...),
		UpdatedAt:            account.UpdatedAt,
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// qualificationAfterRelationIDs 在变更前关系列表上应用本次清理与超管绑定变化。
func qualificationAfterRelationIDs(
	beforeMembers, beforeDelegates []string,
	change *qualificationChange,
) ([]string, []string) {
	memberSet := make(map[string]struct{}, len(beforeMembers))
	for _, groupID := range beforeMembers {
		memberSet[groupID] = struct{}{}
	}
	for _, groupID := range change.removedOrdinaryGroupIDs {
		delete(memberSet, groupID)
	}
	if change.removeBuiltinMember && change.builtinGroupID != "" {
		delete(memberSet, change.builtinGroupID)
	}
	if change.addBuiltinMember && change.builtinGroupID != "" {
		memberSet[change.builtinGroupID] = struct{}{}
	}
	delegateSet := make(map[string]struct{}, len(beforeDelegates))
	for _, groupID := range beforeDelegates {
		delegateSet[groupID] = struct{}{}
	}
	for _, groupID := range change.removedDelegateGroupIDs {
		delete(delegateSet, groupID)
	}
	return sortedQualificationKeys(memberSet), sortedQualificationKeys(delegateSet)
}

// completeQualificationChange 为需要留痕的已变更或旧通知证据生成安全审计记录。
func (s *QualificationService) completeQualificationChange(
	change *qualificationChange,
	snapshot *AuthoritativeSnapshot,
	observation QualificationObservation,
) error {
	if !change.changed && !change.oldNotice {
		return nil
	}
	accountID := ""
	if change.before != nil {
		accountID = change.before.Id
	}
	beforeMembers, beforeDelegates := qualificationRelationIDs(snapshot, accountID)
	afterMembers, afterDelegates := qualificationAfterRelationIDs(beforeMembers, beforeDelegates, change)
	beforeSnapshot, err := qualificationAuditJSON(change.before, beforeMembers, beforeDelegates)
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码审计前快照失败: %w", err)
	}
	afterSnapshot, err := qualificationAuditJSON(change.after, afterMembers, afterDelegates)
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码审计后快照失败: %w", err)
	}
	auditID, err := s.newID()
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "生成审计 ID 失败: %w", err)
	}
	source := observation.Source
	if strings.TrimSpace(source) == "" {
		source = _QUALIFICATION_DEFAULT_SOURCE
	}
	change.audit = &pb.AdminAuditModel{
		Id:             auditID,
		TenantKey:      change.after.TenantKey,
		Source:         source,
		ActorType:      _QUALIFICATION_AUDIT_ACTOR_TYPE,
		ActorId:        _QUALIFICATION_AUDIT_ACTOR_ID,
		Action:         change.auditAction,
		TargetType:     _QUALIFICATION_AUDIT_TARGET_TYPE,
		TargetId:       change.after.Id,
		BeforeSnapshot: beforeSnapshot,
		AfterSnapshot:  afterSnapshot,
		OccurredAt:     change.at,
		TraceId:        observation.TraceID,
	}
	return nil
}

// persistQualificationChange 在权威事务内落账号、成员、委派与角色组版本变化。
func persistQualificationChange(
	ctx context.Context,
	writer IQualificationStateWriter,
	change *qualificationChange,
) error {
	account := change.after
	if change.created {
		if err := writer.InsertAccount(ctx, account); err != nil {
			return err
		}
	} else if err := writer.UpdateAccount(ctx, account); err != nil {
		return err
	}
	for _, groupID := range change.removedOrdinaryGroupIDs {
		if err := writer.DeleteGroupMember(ctx, account.TenantKey, groupID, account.Id); err != nil {
			return err
		}
	}
	if change.removeBuiltinMember {
		if err := writer.DeleteGroupMember(
			ctx,
			account.TenantKey,
			change.builtinGroupID,
			account.Id,
		); err != nil {
			return err
		}
	}
	if change.addBuiltinMember {
		member := &pb.AdminGroupMemberModel{
			TenantKey: account.TenantKey,
			GroupId:   change.builtinGroupID,
			AccountId: account.Id,
			CreatedAt: change.at,
		}
		if err := writer.InsertGroupMember(ctx, member); err != nil {
			return err
		}
	}
	for _, groupID := range change.removedDelegateGroupIDs {
		if err := writer.DeleteGroupDelegate(ctx, account.TenantKey, groupID, account.Id); err != nil {
			return err
		}
	}
	for _, update := range change.delegationVersionUpdates {
		if err := writer.UpdateRoleGroupDelegationVersion(
			ctx,
			account.TenantKey,
			update.group.Id,
			update.group.DelegationVersion,
			update.group.UpdatedAt,
		); err != nil {
			return err
		}
	}
	return nil
}

// qualificationOutcomeFromChange 把内部计划转换成对外只读结果，并复制账号与关系切片。
func qualificationOutcomeFromChange(change *qualificationChange) QualificationOutcome {
	outcome := QualificationOutcome{
		Decision:       change.decision,
		AccountCreated: change.created,
		StopLoss:       change.stopLoss,
		RequiresReview: change.requiresReview,
	}
	if change.after != nil {
		outcome.Account = cloneQualificationAccount(change.after)
	}
	if len(change.removedOrdinaryGroupIDs) > 0 {
		outcome.RemovedGroupIDs = append([]string{}, change.removedOrdinaryGroupIDs...)
	}
	if change.removeBuiltinMember && change.builtinGroupID != "" {
		outcome.RemovedGroupIDs = append(outcome.RemovedGroupIDs, change.builtinGroupID)
		sort.Strings(outcome.RemovedGroupIDs)
	}
	if len(change.removedDelegateGroupIDs) > 0 {
		outcome.RemovedDelegateGroupIDs = append([]string{}, change.removedDelegateGroupIDs...)
	}
	for _, update := range change.delegationVersionUpdates {
		outcome.BumpedDelegationGroupIDs = append(outcome.BumpedDelegationGroupIDs, update.group.Id)
	}
	return outcome
}

// decideLoginEligibility 仅在新证据确认在职或本地已有更新的确认时允许登录，
// 并把人工禁用、离职、停用和待归属等状态统一裁决为不允许建立新会话。
func decideLoginEligibility(
	outcome QualificationOutcome,
	evidence DirectoryEvidence,
) LoginEligibility {
	eligibility := LoginEligibility{
		Account:        outcome.Account,
		AccountCreated: outcome.AccountCreated,
		Outcome:        outcome,
	}
	account := outcome.Account
	if account == nil {
		eligibility.Code = pb.ErrorCode_QUALIFICATION_UNAVAILABLE
		eligibility.Reason = _LOGIN_REASON_QUALIFICATION_UNAVAIL
		return eligibility
	}
	canLogin := account.QualificationState == pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE &&
		!account.ManuallyDisabled
	evidenceActive := evidence.Employment.Outcome == EmploymentActive
	if canLogin && (evidenceActive || outcome.Decision == QualificationDecisionStale) {
		eligibility.Allowed = true
		return eligibility
	}
	if !canLogin {
		eligibility.Code = pb.ErrorCode_ACCOUNT_DISABLED
		eligibility.Reason = _LOGIN_REASON_ACCOUNT_DISABLED
		return eligibility
	}
	eligibility.Code = pb.ErrorCode_QUALIFICATION_UNAVAILABLE
	eligibility.Reason = _LOGIN_REASON_QUALIFICATION_UNAVAIL
	return eligibility
}

// IQualificationStateWriter 是资格合并用例在权威事务内落地账号、成员、委派和组版本所需的写原语。
// 所有方法由当前事务实现并在 withTenantTx 回调内调用，随同一提交或回滚生效。
type IQualificationStateWriter interface {
	InsertAccount(ctx context.Context, account *pb.AdminAccountModel) error
	UpdateAccount(ctx context.Context, account *pb.AdminAccountModel) error
	InsertGroupMember(ctx context.Context, member *pb.AdminGroupMemberModel) error
	DeleteGroupMember(ctx context.Context, tenantKey, groupID, accountID string) error
	DeleteGroupDelegate(ctx context.Context, tenantKey, groupID, accountID string) error
	UpdateRoleGroupDelegationVersion(
		ctx context.Context,
		tenantKey, groupID string,
		version uint64,
		updatedAt int64,
	) error
}

var _ IQualificationStateWriter = (*gormTenantTransaction)(nil)

// qualificationAccountRow 把持久化账号模型映射为 SQL 行，时间统一经 dbTime 转换。
func qualificationAccountRow(account *pb.AdminAccountModel) accountRow {
	return accountRow{
		Id:                   account.Id,
		TenantKey:            account.TenantKey,
		UnionId:              account.UnionId,
		Name:                 account.Name,
		AvatarUrl:            account.AvatarUrl,
		Department:           account.Department,
		JobTitle:             account.JobTitle,
		ManuallyDisabled:     account.ManuallyDisabled,
		QualificationState:   account.QualificationState,
		SuperAdminState:      account.SuperAdminState,
		LastVerifiedAt:       dbTime(account.LastVerifiedAt),
		EvidenceVersion:      account.EvidenceVersion,
		AccountGeneration:    account.AccountGeneration,
		SuperAdminGeneration: account.SuperAdminGeneration,
		BindingVersion:       account.BindingVersion,
		CreatedAt:            dbTime(account.CreatedAt),
		UpdatedAt:            dbTime(account.UpdatedAt),
	}
}

// InsertAccount 在当前权威事务中插入一个新账号。
func (t *gormTenantTransaction) InsertAccount(
	ctx context.Context,
	account *pb.AdminAccountModel,
) error {
	row := qualificationAccountRow(account)
	if err := t.tx.WithContext(ctx).Table(_TABLE_ACCOUNTS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入账号失败: %w", err)
	}
	return nil
}

// UpdateAccount 在当前权威事务中以租户和账号 ID 为键覆盖可变账号字段。
func (t *gormTenantTransaction) UpdateAccount(
	ctx context.Context,
	account *pb.AdminAccountModel,
) error {
	updates := map[string]any{
		"name":                   account.Name,
		"avatar_url":             account.AvatarUrl,
		"department":             account.Department,
		"job_title":              account.JobTitle,
		"manually_disabled":      account.ManuallyDisabled,
		"qualification_state":    int32(account.QualificationState),
		"super_admin_state":      int32(account.SuperAdminState),
		"last_verified_at":       dbTime(account.LastVerifiedAt),
		"evidence_version":       account.EvidenceVersion,
		"account_generation":     account.AccountGeneration,
		"super_admin_generation": account.SuperAdminGeneration,
		"binding_version":        account.BindingVersion,
		"updated_at":             dbTime(account.UpdatedAt),
	}
	result := t.tx.WithContext(ctx).
		Table(_TABLE_ACCOUNTS).
		Where("tenant_key = ? AND id = ?", account.TenantKey, account.Id).
		Updates(updates)
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "更新账号失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "更新账号失败: 目标账号不存在或未改变")
	}
	return nil
}

// InsertGroupMember 在当前权威事务中新增一条账号与角色组的绑定。
func (t *gormTenantTransaction) InsertGroupMember(
	ctx context.Context,
	member *pb.AdminGroupMemberModel,
) error {
	row := groupMemberRow{
		TenantKey: member.TenantKey,
		GroupId:   member.GroupId,
		AccountId: member.AccountId,
		CreatedAt: dbTime(member.CreatedAt),
	}
	if err := t.tx.WithContext(ctx).Table(_TABLE_GROUP_MEMBERS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入组成员绑定失败: %w", err)
	}
	return nil
}

// DeleteGroupMember 在当前权威事务中删除指定账号的一条角色组绑定。
func (t *gormTenantTransaction) DeleteGroupMember(
	ctx context.Context,
	tenantKey, groupID, accountID string,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_GROUP_MEMBERS).
		Where("tenant_key = ? AND group_id = ? AND account_id = ?", tenantKey, groupID, accountID).
		Delete(&groupMemberRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "删除组成员绑定失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "删除组成员绑定失败: 目标绑定不存在")
	}
	return nil
}

// DeleteGroupDelegate 在当前权威事务中删除指定账号的一条组委派。
func (t *gormTenantTransaction) DeleteGroupDelegate(
	ctx context.Context,
	tenantKey, groupID, accountID string,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_GROUP_DELEGATES).
		Where("tenant_key = ? AND group_id = ? AND account_id = ?", tenantKey, groupID, accountID).
		Delete(&groupDelegateRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "删除组委派失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "删除组委派失败: 目标委派不存在")
	}
	return nil
}

// UpdateRoleGroupDelegationVersion 在当前权威事务中推进受影响角色组的委派版本。
func (t *gormTenantTransaction) UpdateRoleGroupDelegationVersion(
	ctx context.Context,
	tenantKey, groupID string,
	version uint64,
	updatedAt int64,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_ROLE_GROUPS).
		Where("tenant_key = ? AND id = ?", tenantKey, groupID).
		Updates(map[string]any{
			"delegation_version": version,
			"updated_at":         dbTime(updatedAt),
		})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "推进角色组委派版本失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "推进角色组委派版本失败: 目标角色组不存在或未改变")
	}
	return nil
}
