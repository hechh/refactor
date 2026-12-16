package admin

// 本文件实现 admin 模块的业务安全门：把已验证并占用 Nonce 的防重放回执与 MySQL 当前安全代次
// 匹配，签发只在服务器请求内使用的不透明栅栏，并在无法证明旧安全状态可信时持久化关闭边界。
// 安全代次的权威只在 MySQL；Redis 只提供请求级防重放与写端代次证明，不是会话有效性或撤权权威。
// 已关闭代次只有在写端、全部仍可接流量实例及原始 OAuth 认证时间都证明属于当前代次后才开放新登录。

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"
	"gorm.io/gorm/clause"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	// _SECURITY_MAX_SUBJECT_ID_LENGTH 与迁移中 subject_id VARCHAR(128) 的上限一致。
	_SECURITY_MAX_SUBJECT_ID_LENGTH = 128
)

// SecurityRecoveryReason 是安全门未开放或证据不满足的稳定内部原因，不作为公开响应文案。
type SecurityRecoveryReason string

const (
	// SecurityRecoverySourceUnavailable 表示已关闭代次没有可核验的部署证据来源。
	SecurityRecoverySourceUnavailable SecurityRecoveryReason = "evidence_source_unavailable"
	// SecurityRecoverySourceError 表示部署证据源返回错误，证明状态未知。
	SecurityRecoverySourceError SecurityRecoveryReason = "evidence_source_error"
	// SecurityRecoveryMalformedEvidence 表示证据源返回了缺失、重复、越界或无法解释的观测。
	SecurityRecoveryMalformedEvidence SecurityRecoveryReason = "evidence_malformed"
	// SecurityRecoveryIncompleteEvidence 表示证据源没有返回给定写端/实例集合的全部证明。
	SecurityRecoveryIncompleteEvidence SecurityRecoveryReason = "evidence_incomplete"
	// SecurityRecoveryGenerationChanged 表示恢复探测期间安全代次已被推进，旧探测结果不得落库。
	SecurityRecoveryGenerationChanged SecurityRecoveryReason = "generation_changed"
	// SecurityRecoveryGenerationMismatch 表示证据的安全代次不等于当前持久化安全代次。
	SecurityRecoveryGenerationMismatch SecurityRecoveryReason = "evidence_generation_mismatch"
	// SecurityRecoveryWriterUnverified 表示当前代次没有唯一写端证据。
	SecurityRecoveryWriterUnverified SecurityRecoveryReason = "writer_unverified"
	// SecurityRecoveryMissingOldCredentialRejection 表示有接流量实例尚未证明拒绝切换前旧凭证。
	SecurityRecoveryMissingOldCredentialRejection SecurityRecoveryReason = "instance_missing_old_credential_rejection"
	// SecurityRecoveryMissingQualificationReverification 表示有接流量实例尚未证明可重新核验资格。
	SecurityRecoveryMissingQualificationReverification SecurityRecoveryReason = "instance_missing_qualification_reverify"
	// SecurityRecoveryNoAcceptingInstance 表示没有仍可接流量实例的证明，不能推断全部实例集合完整。
	SecurityRecoveryNoAcceptingInstance SecurityRecoveryReason = "no_accepting_instance"
)

// SecurityReceipt 是框架完成验签与原子 Nonce 占用后转交的业务安全门入站凭据。
// 本门不再次占用 Nonce，也不信任缺失、过期或没有写端代次证据的回执。
type SecurityReceipt struct {
	Scope            string    // 已验证防重放的固定作用域
	Nonce            string    // 已被防重放屏障原子占用的 Nonce
	ExpiresAt        time.Time // 占用回执的到期时间
	WriterGeneration uint64    // 统一写端已证明的当前安全代次，必须等于 MySQL 当前代次
	Evidence         []byte    // 写端代次的不透明证据，只要求非空且不落库
}

// SecurityFence 是安全门签发的服务器内不透明请求栅栏，只在当前进程请求内传递，不得持久化。
// 字段不导出，框架只按 any 转交，不解释安全代次；业务入口用 RequireFence 在权威快照内重验。
type SecurityFence struct {
	tenantKey  string // 请求所属租户
	generation uint64 // Admit 时匹配的 MySQL 安全代次
	closedAt   int64  // 该代次的关闭边界（UTC Unix 微秒）；0 表示尚未关闭
}

// SecuritySubject 是恢复证据请求中的一个统一写端或可接流量实例。
type SecuritySubject struct {
	Type pb.AdminSecuritySubjectType // 主体类型；只允许 WRITER 或 INSTANCE
	ID   string                      // 主体的有界稳定标识
}

// ISecurityEvidence 是模块定义的部署证据输入，返回给定写端/实例集合的当前证明状态。
// 调用方必须传入本轮部署的完整集合；每个请求主体必须恰好返回一个观测，
// 未知或无法核验时返回错误或缺失，不得用零值默认成功。
type ISecurityEvidence interface {
	Prove(
		ctx context.Context,
		tenantKey string,
		subjects []SecuritySubject,
	) ([]*pb.AdminSecurityEvidenceModel, error)
}

// SecurityGate 是某个租户的业务安全门，组合权威租户事务与部署证据输入。
type SecurityGate struct {
	store    *adminStore       // 权威租户事务入口
	tenant   string            // 本部署租户标识
	evidence ISecurityEvidence // 部署证据输入；nil 表示没有可核验来源，已关闭代次始终拒绝
}

// SecurityClosure 是一次关闭安全门的实际结果。
type SecurityClosure struct {
	Generation uint64 // 本次调用后持久化的安全代次
	ClosedAt   int64  // 该代次的关闭边界（UTC Unix 微秒）
	Advanced   bool   // 本次是否实际推进了代次；false 表示期望代次已被其他调用推进
}

// SecurityRecovery 是一次恢复裁决结果；只有 Open=true 且 Alert=false 才表示新登录可开放。
type SecurityRecovery struct {
	Generation uint64                   // 评估使用的当前持久化安全代次
	ClosedAt   int64                    // 当前关闭边界（UTC Unix 微秒）；0 表示从未关闭
	Open       bool                     // 新登录是否可按正常规则受理
	Alert      bool                     // 是否应告警：证据不可核验或不完整时恒为 true
	Reasons    []SecurityRecoveryReason // 未开放的稳定原因集合，按字符串排序
}

// newSecurityGate 以权威事务入口、租户和部署证据输入创建业务安全门；证据输入可为 nil。
func newSecurityGate(
	store *adminStore,
	tenantKey string,
	evidence ISecurityEvidence,
) (*SecurityGate, error) {
	if store == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建业务安全门失败: 权威事务入口未配置")
	}
	if strings.TrimSpace(tenantKey) == "" {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建业务安全门失败: 租户标识不能为空")
	}
	return &SecurityGate{store: store, tenant: tenantKey, evidence: evidence}, nil
}

// validate 防止零值安全门在没有权威事务入口或租户时静默放行。
func (s *SecurityGate) validate() error {
	if s == nil || s.store == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "业务安全门未配置权威事务入口")
	}
	if strings.TrimSpace(s.tenant) == "" {
		return uerror.New(pb.ErrorCode_INTERNAL, "业务安全门未配置租户标识")
	}
	return nil
}

// securityState 是从权威快照解读出的当前安全门状态；零值表示从未关闭的初始代次 0。
type securityState struct {
	generation uint64 // 持久化安全代次
	closedAt   int64  // 最近关闭边界（UTC Unix 微秒）；0 表示尚未关闭
}

// readSecurityState 只接受唯一且属于快照租户的状态行，状态行缺失按初始代次 0 处理。
// 状态记录多余、跨租户或时间非法都表示判据未知，必须拒绝。
func readSecurityState(snapshot *AuthoritativeSnapshot) (securityState, error) {
	if snapshot == nil || strings.TrimSpace(snapshot.TenantKey) == "" {
		return securityState{}, securityRejection("权威快照缺少租户")
	}
	switch len(snapshot.SecurityStates) {
	case 0:
		return securityState{}, nil
	case 1:
		row := snapshot.SecurityStates[0]
		if row == nil || row.TenantKey != snapshot.TenantKey {
			return securityState{}, securityRejection("安全门状态租户与权威快照不一致")
		}
		if row.ClosedAt < 0 {
			return securityState{}, securityRejection("安全门关闭时间非法")
		}
		return securityState{generation: row.SecurityGeneration, closedAt: row.ClosedAt}, nil
	default:
		return securityState{}, securityRejection("安全门状态记录不唯一")
	}
}

// securityRejection 返回安全状态不可用的语义拒绝，调用方不得据此放行。
func securityRejection(message string) error {
	return uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全门拒绝: "+message)
}

// validateSecurityReceipt 只校验业务安全门依赖的回执字段，缺一项都表示防重放判据不完整。
func validateSecurityReceipt(receipt SecurityReceipt) error {
	switch {
	case strings.TrimSpace(receipt.Scope) == "":
		return securityRejection("防重放回执缺少作用域")
	case strings.TrimSpace(receipt.Nonce) == "":
		return securityRejection("防重放回执缺少已占用 Nonce")
	case receipt.ExpiresAt.IsZero():
		return securityRejection("防重放回执缺少到期时间")
	case len(receipt.Evidence) == 0:
		return securityRejection("防重放回执缺少写端代次证据")
	default:
		return nil
	}
}

// Admit 将已验证并占用 Nonce 的防重放回执与 MySQL 当前安全代次匹配，并只为该请求签发不透明栅栏。
// 写端代次不一致视为未知切换：拒绝本次请求，并在该状态仍可信时持久化推进关闭代次。
// 已关闭代次只有在恢复证据完整匹配当前代次时才签发栅栏；任何未知或证据不全都返回 SECURITY_UNAVAILABLE。
func (s *SecurityGate) Admit(ctx context.Context, receipt SecurityReceipt) (*SecurityFence, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if err := validateSecurityReceipt(receipt); err != nil {
		return nil, err
	}

	var fence *SecurityFence
	var advanceFrom uint64
	advance := false
	err := s.store.withTenantReadSnapshot(ctx, s.tenant, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
	) error {
		state, stateErr := readSecurityState(snapshot)
		if stateErr != nil {
			return stateErr
		}
		if !snapshot.ReadAt.Before(receipt.ExpiresAt) {
			return securityRejection("防重放回执已到期")
		}
		if receipt.WriterGeneration != state.generation {
			// 只有当前安全门仍可信任时，写端代次不一致才能归因为一次新的未知切换并关闭。
			if securityAllowsTraffic(snapshot, state) {
				advance = true
				advanceFrom = state.generation
			}
			return securityRejection("写端代次与 MySQL 当前安全代次不一致")
		}
		if state.closedAt != 0 {
			assessment := assessSecurityEvidence(
				snapshot.TenantKey, state.generation, snapshot.SecurityEvidence,
			)
			if !assessment.complete {
				return securityRejection("恢复证据不完整: " + assessment.text())
			}
		}
		fence = &SecurityFence{
			tenantKey:  s.tenant,
			generation: state.generation,
			closedAt:   state.closedAt,
		}
		return nil
	})
	if advance {
		// 关闭使用独立写事务重新取锁并以当前读确认期望代次；并发调用只有一次会推进。
		if _, closeErr := s.CloseSecurity(ctx, advanceFrom); closeErr != nil {
			return nil, uerror.Errorf(
				pb.ErrorCode_SECURITY_UNAVAILABLE,
				"持久化安全门关闭边界失败: %w",
				closeErr,
			)
		}
	}
	if err != nil {
		return nil, err
	}
	if fence == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "安全门未签发请求栅栏")
	}
	return fence, nil
}

// securityAllowsTraffic 判断当前权威快照是否可信到可以受理受保护入口。
// 从未关闭的初始代次无需恢复证据；关闭过的代次必须全部恢复证据匹配当前代次。
func securityAllowsTraffic(snapshot *AuthoritativeSnapshot, state securityState) bool {
	if state.closedAt == 0 {
		return true
	}
	return assessSecurityEvidence(
		snapshot.TenantKey, state.generation, snapshot.SecurityEvidence,
	).complete
}

// RequireFence 在权威读快照或提交锁内重验请求栅栏：租户、安全代次与关闭边界必须完全一致。
// 旧代次请求即使已入站也在此被拒；调用方在返回非 nil 时不得执行受保护读写。
func RequireFence(snapshot *AuthoritativeSnapshot, fence *SecurityFence) error {
	state, err := readSecurityState(snapshot)
	if err != nil {
		return err
	}
	if fence == nil {
		return securityRejection("请求栅栏缺失")
	}
	if fence.tenantKey != snapshot.TenantKey {
		return securityRejection("请求栅栏租户与权威快照不一致")
	}
	if fence.generation != state.generation || fence.closedAt != state.closedAt {
		return securityRejection("请求栅栏安全代次已失效")
	}
	return nil
}

// RequireNewLogin 在权威快照内重验请求栅栏并裁决新登录。
// 从未关闭时按正常规则继续；关闭过的代次要求恢复证据完整匹配当前代次，
// 且原始 OAuth 认证时间严格晚于关闭边界。登录声明只有秒精度，边界所在秒不能证明属于切换后。
func RequireNewLogin(
	snapshot *AuthoritativeSnapshot,
	fence *SecurityFence,
	authenticatedAt time.Time,
) error {
	if err := RequireFence(snapshot, fence); err != nil {
		return err
	}
	state, err := readSecurityState(snapshot)
	if err != nil {
		return err
	}
	if state.closedAt == 0 {
		return nil
	}
	assessment := assessSecurityEvidence(
		snapshot.TenantKey, state.generation, snapshot.SecurityEvidence,
	)
	if !assessment.complete {
		return securityRejection("恢复证据不完整: " + assessment.text())
	}
	if authenticatedAt.IsZero() || !authenticatedAt.After(time.UnixMicro(state.closedAt)) {
		return uerror.New(
			pb.ErrorCode_LOGIN_DECLARATION_REJECTED,
			"登录声明中的原始 OAuth 认证不属于当前安全代次",
		)
	}
	return nil
}

// RequireSessionSecurityGeneration 要求会话签发时绑定的安全代次等于权威快照当前代次。
// 旧代次会话不得因刷新或新栅栏恢复，只能重新 OAuth。
func RequireSessionSecurityGeneration(
	snapshot *AuthoritativeSnapshot,
	session *pb.AdminSessionModel,
) error {
	state, err := readSecurityState(snapshot)
	if err != nil {
		return err
	}
	if session == nil {
		return securityRejection("会话缺失")
	}
	if session.TenantKey != snapshot.TenantKey {
		return securityRejection("会话租户与权威快照不一致")
	}
	if session.SecurityGeneration != state.generation {
		return securityRejection("会话安全代次已失效")
	}
	return nil
}

// CurrentSecurityGeneration 返回权威快照中的当前安全代次，供会话签发绑定安全代次。
func CurrentSecurityGeneration(snapshot *AuthoritativeSnapshot) (uint64, error) {
	state, err := readSecurityState(snapshot)
	if err != nil {
		return 0, err
	}
	return state.generation, nil
}

// securityEvidenceAssessment 是全部恢复证据的匹配结果；reasons 空时 complete 才为 true。
type securityEvidenceAssessment struct {
	complete bool
	reasons  []SecurityRecoveryReason
}

// text 返回用于内部错误消息的稳定原因串，不含任何凭证或原始声明。
func (a securityEvidenceAssessment) text() string {
	parts := make([]string, 0, len(a.reasons))
	for _, reason := range a.reasons {
		parts = append(parts, string(reason))
	}
	return strings.Join(parts, ",")
}

// assessSecurityEvidence 按 Q-11 的冻结条件评估全部已持久化入网证据：
// 每条证据必须属于当前代次；必须有唯一统一写端；必须有仍可接流量的实例；
// 所有接流量实例都必须证明拒绝旧凭证且能重新核验资格。未声明类型不参与判定，其余未知一律拒绝。
func assessSecurityEvidence(
	tenant string,
	generation uint64,
	rows []*pb.AdminSecurityEvidenceModel,
) securityEvidenceAssessment {
	reasons := make(map[SecurityRecoveryReason]struct{})
	writers := 0
	acceptingInstances := 0
	for _, row := range rows {
		if row == nil || row.TenantKey != tenant || !isValidSecuritySubjectID(row.SubjectId) {
			reasons[SecurityRecoveryMalformedEvidence] = struct{}{}
			continue
		}
		switch row.SubjectType {
		case pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_UNSPECIFIED:
			// 冻结约定：未声明的主体类型不参与恢复判定，也不能作为任何条件成立的证明。
			continue
		case pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER:
			writers++
			if row.SecurityGeneration != generation {
				reasons[SecurityRecoveryGenerationMismatch] = struct{}{}
			}
		case pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE:
			if row.SecurityGeneration != generation {
				reasons[SecurityRecoveryGenerationMismatch] = struct{}{}
			}
			if !row.AcceptsTraffic {
				continue
			}
			acceptingInstances++
			if !row.RejectsOldCredentials {
				reasons[SecurityRecoveryMissingOldCredentialRejection] = struct{}{}
			}
			if !row.CanReverifyQualification {
				reasons[SecurityRecoveryMissingQualificationReverification] = struct{}{}
			}
		default:
			reasons[SecurityRecoveryMalformedEvidence] = struct{}{}
		}
	}
	if writers != 1 {
		reasons[SecurityRecoveryWriterUnverified] = struct{}{}
	}
	if acceptingInstances == 0 {
		reasons[SecurityRecoveryNoAcceptingInstance] = struct{}{}
	}

	result := securityEvidenceAssessment{complete: len(reasons) == 0}
	for reason := range reasons {
		result.reasons = append(result.reasons, reason)
	}
	sort.Slice(result.reasons, func(i, j int) bool {
		return result.reasons[i] < result.reasons[j]
	})
	return result
}

// isValidSecuritySubjectID 判断主体标识是否非空且不超过冻结的 VARCHAR(128) 上限。
func isValidSecuritySubjectID(subjectID string) bool {
	return strings.TrimSpace(subjectID) != "" &&
		utf8.RuneCountInString(subjectID) <= _SECURITY_MAX_SUBJECT_ID_LENGTH
}

// CloseSecurity 在无法证明旧安全状态可信时推进持久化关闭代次并记录关闭时间。
// expectedGeneration 是调用方观察到的当前代次；若已被其他调用推进，则返回当前状态且不重复推进。
// 关闭同时把既有写端/实例证据的 accepts_traffic 置为 false，旧证据只能经后续恢复重新入网。
func (s *SecurityGate) CloseSecurity(
	ctx context.Context,
	expectedGeneration uint64,
) (SecurityClosure, error) {
	if err := s.validate(); err != nil {
		return SecurityClosure{}, err
	}
	var result SecurityClosure
	err := s.store.withTenantTx(ctx, s.tenant, func(_ context.Context, tx *tenantTx) error {
		state, stateErr := readSecurityState(tx.snapshot)
		if stateErr != nil {
			return stateErr
		}
		result = SecurityClosure{Generation: state.generation, ClosedAt: state.closedAt}
		if state.generation != expectedGeneration {
			return nil
		}
		if state.generation == ^uint64(0) {
			return uerror.New(pb.ErrorCode_INTERNAL, "推进安全代次失败: 已到达代次上限")
		}
		writer, writerErr := securityStateWriter(tx)
		if writerErr != nil {
			return writerErr
		}
		now := tx.readAt.UnixMicro()
		next := &pb.AdminSecurityStateModel{
			TenantKey:          s.tenant,
			SecurityGeneration: state.generation + 1,
			ClosedAt:           now,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		existing := existingSecurityState(tx.snapshot)
		if existing == nil {
			if err := writer.InsertSecurityState(ctx, next); err != nil {
				return err
			}
		} else {
			next.CreatedAt = existing.CreatedAt
			if err := writer.UpdateSecurityState(ctx, next); err != nil {
				return err
			}
		}
		if err := fenceExistingSecurityEvidence(ctx, writer, tx, now); err != nil {
			return err
		}
		result = SecurityClosure{
			Generation: next.SecurityGeneration,
			ClosedAt:   now,
			Advanced:   true,
		}
		return nil
	})
	if err != nil {
		return SecurityClosure{}, err
	}
	return result, nil
}

// securityStateWriter 取出当前事务实现的安全门写原语；替身或生产事务缺失时必须拒绝而非跳过写入。
func securityStateWriter(tx *tenantTx) (ISecurityStateWriter, error) {
	if tx == nil || tx.backend == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "安全门写入失败: 权威事务不可用")
	}
	writer, ok := tx.backend.(ISecurityStateWriter)
	if !ok {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "安全门写入失败: 权威事务未提供安全门写原语")
	}
	return writer, nil
}

// existingSecurityState 返回已校验的唯一安全门状态行；缺失时返回 nil。
func existingSecurityState(snapshot *AuthoritativeSnapshot) *pb.AdminSecurityStateModel {
	if snapshot == nil || len(snapshot.SecurityStates) != 1 {
		return nil
	}
	return snapshot.SecurityStates[0]
}

// fenceExistingSecurityEvidence 把旧代次全部可接流量证据标记为已围栏，待恢复时重新证明入网。
func fenceExistingSecurityEvidence(
	ctx context.Context,
	writer ISecurityStateWriter,
	tx *tenantTx,
	now int64,
) error {
	for _, row := range tx.snapshot.SecurityEvidence {
		if row == nil || !row.AcceptsTraffic {
			continue
		}
		fenced := proto.Clone(row).(*pb.AdminSecurityEvidenceModel)
		fenced.TenantKey = tx.tenant
		fenced.AcceptsTraffic = false
		fenced.UpdatedAt = now
		if err := writer.UpsertSecurityEvidence(ctx, fenced); err != nil {
			return err
		}
	}
	return nil
}

// securitySubjectKey 是恢复证据主体的唯一键，与迁移主键 (tenant_key, subject_type, subject_id) 对齐。
type securitySubjectKey struct {
	subjectType pb.AdminSecuritySubjectType
	subjectID   string
}

// validateSecuritySubjects 拒绝空集合、重复项、未声明类型和非法标识的恢复请求。
func validateSecuritySubjects(
	subjects []SecuritySubject,
) (map[securitySubjectKey]struct{}, error) {
	if len(subjects) == 0 {
		return nil, uerror.New(pb.ErrorCode_INVALID_REQUEST, "安全恢复证据请求缺少写端/实例集合")
	}
	requested := make(map[securitySubjectKey]struct{}, len(subjects))
	for _, subject := range subjects {
		switch subject.Type {
		case pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER,
			pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE:
		default:
			return nil, uerror.New(pb.ErrorCode_INVALID_REQUEST, "安全恢复证据主体类型无效")
		}
		if !isValidSecuritySubjectID(subject.ID) {
			return nil, uerror.New(pb.ErrorCode_INVALID_REQUEST, "安全恢复证据主体标识无效")
		}
		key := securitySubjectKey{subjectType: subject.Type, subjectID: subject.ID}
		if _, exists := requested[key]; exists {
			return nil, uerror.New(pb.ErrorCode_INVALID_REQUEST, "安全恢复证据主体集合包含重复项")
		}
		requested[key] = struct{}{}
	}
	return requested, nil
}

// normalizeSecurityEvidence 校验部署证据源只返回给定集合中每个主体恰好一个合法观测。
// 缺失主体单独返回，供调用方以“证据不完整”保持关闭；越界、重复或未知观测按畸形证据拒绝。
func normalizeSecurityEvidence(
	tenant string,
	requested map[securitySubjectKey]struct{},
	observations []*pb.AdminSecurityEvidenceModel,
) (map[securitySubjectKey]*pb.AdminSecurityEvidenceModel, []securitySubjectKey, error) {
	normalized := make(map[securitySubjectKey]*pb.AdminSecurityEvidenceModel, len(observations))
	for _, observation := range observations {
		if observation == nil {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据包含空观测")
		}
		if observation.SubjectType != pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_WRITER &&
			observation.SubjectType != pb.AdminSecuritySubjectType_ADMIN_SECURITY_SUBJECT_TYPE_INSTANCE {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据主体类型无效")
		}
		if !isValidSecuritySubjectID(observation.SubjectId) {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据主体标识无效")
		}
		if observation.TenantKey != "" && observation.TenantKey != tenant {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据租户与部署租户不一致")
		}
		if observation.ObservedAt <= 0 {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据缺少观测时间")
		}
		key := securitySubjectKey{
			subjectType: observation.SubjectType,
			subjectID:   observation.SubjectId,
		}
		if _, ok := requested[key]; !ok {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据返回了未请求的主体")
		}
		if _, duplicate := normalized[key]; duplicate {
			return nil, nil, uerror.New(pb.ErrorCode_SECURITY_UNAVAILABLE, "安全恢复证据包含重复主体观测")
		}
		clone := proto.Clone(observation).(*pb.AdminSecurityEvidenceModel)
		clone.TenantKey = tenant
		normalized[key] = clone
	}
	missing := make([]securitySubjectKey, 0)
	for key := range requested {
		if _, ok := normalized[key]; !ok {
			missing = append(missing, key)
		}
	}
	sort.Slice(missing, func(i, j int) bool {
		if missing[i].subjectType != missing[j].subjectType {
			return missing[i].subjectType < missing[j].subjectType
		}
		return missing[i].subjectID < missing[j].subjectID
	})
	return normalized, missing, nil
}

// RecoverSecurity 通过注入的部署证据输入重新核验给定写端/实例集合，并裁决新登录能否开放。
// 已关闭代次只有在全部给定主体均返回当前代次且满足 Q-11 条件时才开放；未关闭时按正常规则继续。
// 证据缺失、来源错误、畸形观测或探测期间代次被推进都保持关闭并告警；
// 返回的 error 仅表示内部或证据源失败，调用方同样必须按拒绝处理。
func (s *SecurityGate) RecoverSecurity(
	ctx context.Context,
	subjects []SecuritySubject,
) (SecurityRecovery, error) {
	if err := s.validate(); err != nil {
		return SecurityRecovery{}, err
	}
	requested, err := validateSecuritySubjects(subjects)
	if err != nil {
		return SecurityRecovery{}, err
	}

	var initial securityState
	err = s.store.withTenantReadSnapshot(ctx, s.tenant, func(
		_ context.Context,
		snapshot *AuthoritativeSnapshot,
	) error {
		state, stateErr := readSecurityState(snapshot)
		if stateErr != nil {
			return stateErr
		}
		initial = state
		return nil
	})
	if err != nil {
		return SecurityRecovery{}, err
	}
	result := SecurityRecovery{Generation: initial.generation, ClosedAt: initial.closedAt}
	if initial.closedAt == 0 {
		// 未关闭的代次没有需要恢复的边界，按正常规则继续，不要求部署证据。
		result.Open = true
		return result, nil
	}
	if s.evidence == nil {
		result.Alert = true
		result.Reasons = []SecurityRecoveryReason{SecurityRecoverySourceUnavailable}
		return result, nil
	}

	// 证据源调用在事务外完成，持租户写锁期间不等待外部 I/O。
	observations, proveErr := s.evidence.Prove(
		ctx, s.tenant, append([]SecuritySubject(nil), subjects...),
	)
	if proveErr != nil {
		result.Alert = true
		result.Reasons = []SecurityRecoveryReason{SecurityRecoverySourceError}
		return result, uerror.Errorf(
			pb.ErrorCode_SECURITY_UNAVAILABLE, "读取安全恢复证据失败: %w", proveErr,
		)
	}
	normalized, missing, normalizeErr := normalizeSecurityEvidence(s.tenant, requested, observations)
	if normalizeErr != nil {
		result.Alert = true
		result.Reasons = []SecurityRecoveryReason{SecurityRecoveryMalformedEvidence}
		return result, normalizeErr
	}
	if len(missing) > 0 {
		result.Alert = true
		result.Reasons = []SecurityRecoveryReason{SecurityRecoveryIncompleteEvidence}
		return result, nil
	}

	err = s.store.withTenantTx(ctx, s.tenant, func(_ context.Context, tx *tenantTx) error {
		state, stateErr := readSecurityState(tx.snapshot)
		if stateErr != nil {
			return stateErr
		}
		result.Generation = state.generation
		result.ClosedAt = state.closedAt
		if state.closedAt == 0 {
			result.Open = true
			result.Alert = false
			result.Reasons = nil
			return nil
		}
		if state.generation != initial.generation || state.closedAt != initial.closedAt {
			// 探测针对旧边界，不能把旧观测写入新代次，也不能据此开放。
			result.Open = false
			result.Alert = true
			result.Reasons = []SecurityRecoveryReason{SecurityRecoveryGenerationChanged}
			return nil
		}
		writer, writerErr := securityStateWriter(tx)
		if writerErr != nil {
			return writerErr
		}
		rows := recoveredSecurityEvidence(tx, s.tenant, normalized)
		assessment := assessSecurityEvidence(s.tenant, state.generation, rows)
		if err := replaceSecurityEvidence(ctx, writer, tx, rows); err != nil {
			return err
		}
		result.Open = assessment.complete
		result.Alert = !assessment.complete
		result.Reasons = assessment.reasons
		return nil
	})
	if err != nil {
		return SecurityRecovery{}, err
	}
	return result, nil
}

// recoveredSecurityEvidence 把本轮观测转成当前代次的入网证据，保留首次创建时间并更新观测与更新时间。
func recoveredSecurityEvidence(
	tx *tenantTx,
	tenant string,
	normalized map[securitySubjectKey]*pb.AdminSecurityEvidenceModel,
) []*pb.AdminSecurityEvidenceModel {
	now := tx.readAt.UnixMicro()
	existing := make(map[securitySubjectKey]*pb.AdminSecurityEvidenceModel, len(tx.snapshot.SecurityEvidence))
	for _, row := range tx.snapshot.SecurityEvidence {
		if row == nil {
			continue
		}
		existing[securitySubjectKey{subjectType: row.SubjectType, subjectID: row.SubjectId}] = row
	}
	keys := make([]securitySubjectKey, 0, len(normalized))
	for key := range normalized {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].subjectType != keys[j].subjectType {
			return keys[i].subjectType < keys[j].subjectType
		}
		return keys[i].subjectID < keys[j].subjectID
	})
	rows := make([]*pb.AdminSecurityEvidenceModel, 0, len(keys))
	for _, key := range keys {
		row := proto.Clone(normalized[key]).(*pb.AdminSecurityEvidenceModel)
		row.TenantKey = tenant
		if previous, ok := existing[key]; ok && previous != nil {
			row.CreatedAt = previous.CreatedAt
		} else {
			row.CreatedAt = now
		}
		row.UpdatedAt = now
		rows = append(rows, row)
	}
	return rows
}

// replaceSecurityEvidence 以本轮完整给定集合的观测替换租户入网证据，集合外主体按不参与当前恢复处理。
func replaceSecurityEvidence(
	ctx context.Context,
	writer ISecurityStateWriter,
	tx *tenantTx,
	rows []*pb.AdminSecurityEvidenceModel,
) error {
	kept := make(map[securitySubjectKey]struct{}, len(rows))
	for _, row := range rows {
		kept[securitySubjectKey{subjectType: row.SubjectType, subjectID: row.SubjectId}] = struct{}{}
	}
	for _, previous := range tx.snapshot.SecurityEvidence {
		if previous == nil {
			continue
		}
		key := securitySubjectKey{subjectType: previous.SubjectType, subjectID: previous.SubjectId}
		if _, ok := kept[key]; ok {
			continue
		}
		if err := writer.DeleteSecurityEvidence(
			ctx, tx.tenant, previous.SubjectType, previous.SubjectId,
		); err != nil {
			return err
		}
	}
	for _, row := range rows {
		if err := writer.UpsertSecurityEvidence(ctx, row); err != nil {
			return err
		}
	}
	return nil
}

// ISecurityStateWriter 是安全门用例在权威事务内落安全门状态与入网证据所需的写原语。
// 所有方法由当前租户事务实现，随同一提交或回滚生效。
type ISecurityStateWriter interface {
	InsertSecurityState(ctx context.Context, state *pb.AdminSecurityStateModel) error
	UpdateSecurityState(ctx context.Context, state *pb.AdminSecurityStateModel) error
	UpsertSecurityEvidence(ctx context.Context, evidence *pb.AdminSecurityEvidenceModel) error
	DeleteSecurityEvidence(
		ctx context.Context,
		tenantKey string,
		subjectType pb.AdminSecuritySubjectType,
		subjectID string,
	) error
}

var _ ISecurityStateWriter = (*gormTenantTransaction)(nil)

// InsertSecurityState 在当前权威事务中创建租户的安全门初始状态行。
func (t *gormTenantTransaction) InsertSecurityState(
	ctx context.Context,
	state *pb.AdminSecurityStateModel,
) error {
	row := securityStateRow{
		TenantKey:          state.TenantKey,
		SecurityGeneration: state.SecurityGeneration,
		ClosedAt:           dbTime(state.ClosedAt),
		CreatedAt:          dbTime(state.CreatedAt),
		UpdatedAt:          dbTime(state.UpdatedAt),
	}
	if err := t.tx.WithContext(ctx).Table(_TABLE_SECURITY_STATES).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "创建安全门状态失败: %w", err)
	}
	return nil
}

// UpdateSecurityState 在当前权威事务中推进安全代次与关闭时间，保留首次创建时间。
func (t *gormTenantTransaction) UpdateSecurityState(
	ctx context.Context,
	state *pb.AdminSecurityStateModel,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_SECURITY_STATES).
		Where("tenant_key = ?", state.TenantKey).
		Updates(map[string]any{
			"security_generation": state.SecurityGeneration,
			"closed_at":           dbTime(state.ClosedAt),
			"updated_at":          dbTime(state.UpdatedAt),
		})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "更新安全门状态失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "更新安全门状态失败: 目标不存在或未改变")
	}
	return nil
}

// UpsertSecurityEvidence 按主体键写入当前入网证据；同一主体只保留一份当前证据。
func (t *gormTenantTransaction) UpsertSecurityEvidence(
	ctx context.Context,
	evidence *pb.AdminSecurityEvidenceModel,
) error {
	row := securityEvidenceRow{
		TenantKey:                evidence.TenantKey,
		SubjectType:              evidence.SubjectType,
		SubjectId:                evidence.SubjectId,
		SecurityGeneration:       evidence.SecurityGeneration,
		AcceptsTraffic:           evidence.AcceptsTraffic,
		RejectsOldCredentials:    evidence.RejectsOldCredentials,
		CanReverifyQualification: evidence.CanReverifyQualification,
		ObservedAt:               dbTime(evidence.ObservedAt),
		CreatedAt:                dbTime(evidence.CreatedAt),
		UpdatedAt:                dbTime(evidence.UpdatedAt),
	}
	err := t.tx.WithContext(ctx).
		Table(_TABLE_SECURITY_EVIDENCE).
		Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "tenant_key"},
				{Name: "subject_type"},
				{Name: "subject_id"},
			},
			DoUpdates: clause.AssignmentColumns([]string{
				"security_generation",
				"accepts_traffic",
				"rejects_old_credentials",
				"can_reverify_qualification",
				"observed_at",
				"updated_at",
			}),
		}).
		Create(&row).Error
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入安全代次证据失败: %w", err)
	}
	return nil
}

// DeleteSecurityEvidence 删除不再属于本轮给定写端/实例集合的旧入网证据。
func (t *gormTenantTransaction) DeleteSecurityEvidence(
	ctx context.Context,
	tenantKey string,
	subjectType pb.AdminSecuritySubjectType,
	subjectID string,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_SECURITY_EVIDENCE).
		Where(
			"tenant_key = ? AND subject_type = ? AND subject_id = ?",
			tenantKey, int32(subjectType), subjectID,
		).
		Delete(&securityEvidenceRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "删除旧安全代次证据失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "删除旧安全代次证据失败: 目标不存在")
	}
	return nil
}
