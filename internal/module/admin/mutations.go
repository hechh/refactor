package admin

// 本文件实现账号与角色组的人工管理写入：在租户写锁内重读会话、在职新鲜度、安全栅栏、
// 实时权限与目标版本，随后以整笔事务落地状态和成功审计。任何拒绝都不留下部分状态或成功审计。
// 自动清理、登录和刷新等相邻用例复用本模块既有事务与权威快照边界，不在此文件另造存储访问。

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/protobuf/proto"

	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	_MUTATION_AUDIT_ACTOR_TYPE        = "account"
	_MUTATION_AUDIT_TARGET_ACCOUNT    = "account"
	_MUTATION_AUDIT_TARGET_ROLE_GROUP = "role_group"
	_MUTATION_DEFAULT_SOURCE          = "admin_management"
	_MUTATION_MAX_NAME_LENGTH         = 255

	_AUDIT_ACTION_MANUAL_ACCOUNT_ENABLED                  = "admin.account.enabled"
	_AUDIT_ACTION_MANUAL_ACCOUNT_DISABLED                 = "admin.account.disabled"
	_AUDIT_ACTION_ACCOUNT_BINDINGS_REPLACED               = "admin.account.bindings_replaced"
	_AUDIT_ACTION_ACCOUNT_BINDINGS_REMOVED_BY_ROLE_DELETE = "admin.account.bindings_removed_by_role_delete"
	_AUDIT_ACTION_ROLE_GROUP_CREATED                      = "admin.role_group.created"
	_AUDIT_ACTION_ROLE_GROUP_COPIED                       = "admin.role_group.copied"
	_AUDIT_ACTION_ROLE_GROUP_RENAMED                      = "admin.role_group.renamed"
	_AUDIT_ACTION_ROLE_GROUP_ENABLED                      = "admin.role_group.enabled"
	_AUDIT_ACTION_ROLE_GROUP_DISABLED                     = "admin.role_group.disabled"
	_AUDIT_ACTION_ROLE_GROUP_DELETED                      = "admin.role_group.deleted"
	_AUDIT_ACTION_ROLE_GROUP_PERMISSIONS_REPLACED         = "admin.role_group.permissions_replaced"
	_AUDIT_ACTION_ROLE_GROUP_DELEGATES_REPLACED           = "admin.role_group.delegates_replaced"
)

// MutationCaller 是已由会话入口验证的最小身份与服务器请求栅栏；写入锁内仍会按会话 ID 重读。
type MutationCaller struct {
	Session AuthenticatedSession // 已通过访问凭证查验的会话结果，仅作为身份定位输入
	Fence   *SecurityFence       // 该请求的安全门栅栏，写入时与 MySQL 当前代次重新匹配
	Source  string               // 审计来源；空时使用管理后台默认来源
	TraceID string               // 关联本次管理请求的链路标识
}

// SetAccountEnabledInput 是人工启停账号的输入。
type SetAccountEnabledInput struct {
	AccountID string // 目标账号稳定 ID
	Enabled   bool   // 期望的人工启用状态；禁用会推进账号全端撤销代次
}

// ReplaceBindingsInput 是账号绑定整份替换输入；版本根必须等于该账号当前绑定版本。
type ReplaceBindingsInput struct {
	AccountID      string   // 目标账号稳定 ID
	BindingVersion uint64   // 提交时读取的账号绑定版本
	AddGroupIDs    []string // 拟新增绑定的角色组 ID
	RemoveGroupIDs []string // 拟移除绑定的角色组 ID；与新增集合不得相交
}

// CreateRoleInput 是新建普通角色组的输入。
type CreateRoleInput struct {
	Name        string       // 展示名；不参与内置组判定
	Permissions []Permission // 初始权限项完整集合
	Enabled     bool         // 初始启停状态
}

// CopyRoleInput 是从普通源组复制新组的输入；新组权限项从源组复制，委派名单固定为空。
type CopyRoleInput struct {
	SourceGroupID string // 源角色组稳定 ID
	Name          string // 新组展示名
	Enabled       bool   // 新组初始启停状态
}

// EditRoleInput 是角色组改名输入；权限项、启停和委派各有独立入口。
type EditRoleInput struct {
	GroupID string // 目标角色组稳定 ID
	Name    string // 新展示名
}

// SetRoleEnabledInput 是角色组启停输入。
type SetRoleEnabledInput struct {
	GroupID string // 目标角色组稳定 ID
	Enabled bool   // 期望的启停状态
}

// DeleteRoleInput 是删除角色组的输入。
type DeleteRoleInput struct {
	GroupID string // 目标角色组稳定 ID
}

// ReplaceGroupPermissionsInput 是角色组权限项整份替换输入。
type ReplaceGroupPermissionsInput struct {
	GroupID           string       // 目标角色组稳定 ID
	PermissionVersion uint64       // 提交时读取的组权限项版本
	Permissions       []Permission // 完整目标权限项集合
}

// ReplaceDelegatesInput 是角色组「谁可分配」名单整份替换输入。
type ReplaceDelegatesInput struct {
	GroupID            string   // 目标角色组稳定 ID
	DelegationVersion  uint64   // 提交时读取的组委派版本
	DelegateAccountIDs []string // 完整目标委派账号 ID 集合
}

// IMutationStateWriter 是管理写入在权威事务内落地账号、角色组及关系变化的写原语。
type IMutationStateWriter interface {
	IQualificationStateWriter
	InsertRoleGroup(ctx context.Context, group *pb.AdminRoleGroupModel) error
	UpdateRoleGroup(ctx context.Context, group *pb.AdminRoleGroupModel) error
	DeleteRoleGroup(ctx context.Context, tenantKey, groupID string) error
	InsertGroupPermission(ctx context.Context, permission *pb.AdminGroupPermissionModel) error
	DeleteGroupPermission(ctx context.Context, tenantKey, groupID, permissionID string) error
	InsertGroupDelegate(ctx context.Context, delegate *pb.AdminGroupDelegateModel) error
}

var _ IMutationStateWriter = (*gormTenantTransaction)(nil)

// MutationService 编排管理后台的人工管理写入；所有 API 都只用注入时钟与同一权威事务入口。
type MutationService struct {
	store  *adminStore            // 权威租户事务入口
	tenant string                 // 本部署租户标识
	newID  func() (string, error) // 服务端审计与新建组 ID 生成器
}

// newMutationService 以显式依赖创建管理写入服务；依赖为空时拒绝构造。
func newMutationService(store *adminStore, tenant string) (*MutationService, error) {
	if store == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建管理写入服务失败: 权威事务入口未配置")
	}
	if strings.TrimSpace(tenant) == "" {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "创建管理写入服务失败: 租户标识不能为空")
	}
	return &MutationService{
		store:  store,
		tenant: tenant,
		newID:  newQualificationID,
	}, nil
}

type mutationLockedState struct {
	snapshot        *AuthoritativeSnapshot // 取锁后重读的权威快照
	account         *pb.AdminAccountModel  // 写锁内重验通过的操作人账号
	session         *pb.AdminSessionModel  // 写锁内重验通过的操作人会话
	permissionState PermissionState        // 由快照构建的当前权限状态
	permissionActor PermissionSession      // 当前会话的身份与超管使用资格
}

type mutationApply func(
	context.Context,
	*tenantTx,
	*mutationLockedState,
	IMutationStateWriter,
) error

// mutate 在单一审计事务内完成锁内身份、实时权限判定和业务回调；回调只提交一次。
func (s *MutationService) mutate(
	ctx context.Context,
	caller MutationCaller,
	apply mutationApply,
) error {
	if s == nil || s.store == nil || strings.TrimSpace(s.tenant) == "" {
		return uerror.New(pb.ErrorCode_INTERNAL, "管理写入服务未配置")
	}
	return s.store.withAuditedTenantTx(ctx, s.tenant, func(ctx context.Context, tx *tenantTx) error {
		locked, err := s.lockActor(tx, caller)
		if err != nil {
			return err
		}
		writer, ok := tx.backend.(IMutationStateWriter)
		if !ok {
			return uerror.New(pb.ErrorCode_INTERNAL, "管理写入失败: 权威事务未提供写原语")
		}
		return apply(ctx, tx, locked, writer)
	})
}

// lockActor 在提交锁内按会话 ID 重读令牌摘要对应的服务端会话，再重验栅栏、安全代次、
// 账号代次、资格新鲜度和期限；权限状态也从同一快照重建，不复用中间件结果。
func (s *MutationService) lockActor(
	tx *tenantTx,
	caller MutationCaller,
) (*mutationLockedState, error) {
	if tx == nil || tx.snapshot == nil {
		return nil, uerror.New(pb.ErrorCode_INTERNAL, "管理写入失败: 缺少锁内权威快照")
	}
	if caller.Session.TenantKey != s.tenant || caller.Session.AccountID == "" ||
		caller.Session.SessionID == "" {
		return nil, sessionInvalidCredential("管理写入的会话身份不完整")
	}
	session := findSessionByID(tx.snapshot, caller.Session.SessionID)
	if session == nil || session.TenantKey != s.tenant ||
		session.AccountId != caller.Session.AccountID {
		return nil, sessionInvalidCredential("管理写入的会话不存在或身份不匹配")
	}
	account, err := validateSessionSnapshot(tx.snapshot, session, caller.Fence, tx.readAt)
	if err != nil {
		return nil, err
	}
	if !tx.readAt.Before(time.UnixMicro(session.AccessExpiresAt)) {
		return nil, uerror.New(pb.ErrorCode_TOKEN_EXPIRED, "访问凭证已过期，请刷新后重试")
	}
	permissionState, err := permissionStateFromSnapshot(tx.snapshot, tx.readAt)
	if err != nil {
		return nil, err
	}
	permissionActor := PermissionSession{
		AccountID:              session.AccountId,
		HasSuperAdminPrivilege: hasSuperAdminPrivilege(account, session),
	}
	return &mutationLockedState{
		snapshot:        tx.snapshot,
		account:         account,
		session:         session,
		permissionState: permissionState,
		permissionActor: permissionActor,
	}, nil
}

// permissionStateFromSnapshot 把锁内权威快照映射为权限裁决值；不改写快照或共享状态。
func permissionStateFromSnapshot(
	snapshot *AuthoritativeSnapshot,
	readAt time.Time,
) (PermissionState, error) {
	state, err := readSecurityState(snapshot)
	if err != nil {
		return PermissionState{}, err
	}
	groupByID := make(map[string]*pb.AdminRoleGroupModel, len(snapshot.RoleGroups))
	permissionsByGroup := make(map[string][]Permission, len(snapshot.RoleGroups))
	for _, group := range snapshot.RoleGroups {
		if group == nil || group.TenantKey != snapshot.TenantKey {
			continue
		}
		groupByID[group.Id] = group
	}
	for _, permission := range snapshot.GroupPermissions {
		if permission == nil || permission.TenantKey != snapshot.TenantKey {
			continue
		}
		permissionsByGroup[permission.GroupId] = append(
			permissionsByGroup[permission.GroupId],
			Permission(permission.PermissionId),
		)
	}
	groups := make([]PermissionRoleGroup, 0, len(groupByID))
	for _, group := range groupByID {
		groups = append(groups, PermissionRoleGroup{
			ID:          group.Id,
			DisplayName: group.Name,
			Enabled:     group.Enabled,
			BuiltIn:     group.BuiltinKey != "",
			Permissions: permissionsByGroup[group.Id],
		})
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].ID < groups[j].ID })

	builtinByAccount := make(map[string]bool)
	memberships := make([]PermissionMembership, 0, len(snapshot.GroupMembers))
	for _, member := range snapshot.GroupMembers {
		if member == nil || member.TenantKey != snapshot.TenantKey {
			continue
		}
		memberships = append(memberships, PermissionMembership{
			AccountID: member.AccountId,
			GroupID:   member.GroupId,
		})
		if group := groupByID[member.GroupId]; group != nil && group.BuiltinKey != "" && group.Enabled {
			builtinByAccount[member.AccountId] = true
		}
	}
	delegations := make([]PermissionDelegation, 0, len(snapshot.GroupDelegates))
	for _, delegate := range snapshot.GroupDelegates {
		if delegate == nil || delegate.TenantKey != snapshot.TenantKey {
			continue
		}
		delegations = append(delegations, PermissionDelegation{
			GroupID:   delegate.GroupId,
			AccountID: delegate.AccountId,
		})
	}

	accounts := make([]PermissionAccount, 0, len(snapshot.Accounts))
	for _, account := range snapshot.Accounts {
		if account == nil || account.TenantKey != snapshot.TenantKey {
			continue
		}
		hasPrivileged := false
		if builtinByAccount[account.Id] && account.SuperAdminState !=
			pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_INELIGIBLE {
			for _, session := range snapshot.Sessions {
				if session == nil || session.TenantKey != snapshot.TenantKey ||
					session.AccountId != account.Id ||
					session.SuperAdminGeneration != account.SuperAdminGeneration {
					continue
				}
				if sessionValidForPrivilege(snapshot, session, account, state.generation, readAt) {
					hasPrivileged = true
					break
				}
			}
		}
		paused := account.SuperAdminState ==
			pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_UNAVAILABLE && hasPrivileged
		superAdmin := account.SuperAdminState ==
			pb.AdminSuperAdminState_ADMIN_SUPER_ADMIN_STATE_ELIGIBLE || paused
		accounts = append(accounts, PermissionAccount{
			ID:                     account.Id,
			Status:                 permissionAccountStatus(account),
			SuperAdmin:             superAdmin,
			HasPrivilegedSession:   hasPrivileged,
			PausedBuiltInPrivilege: paused,
		})
	}
	sort.Slice(accounts, func(i, j int) bool { return accounts[i].ID < accounts[j].ID })
	return PermissionState{
		Accounts:    accounts,
		Groups:      groups,
		Memberships: memberships,
		Delegations: delegations,
	}, nil
}

// permissionAccountStatus 只按已确认的资格状态和人工禁用位归类；新鲜度在写锁内单独核对。
func permissionAccountStatus(account *pb.AdminAccountModel) AccountStatus {
	if account == nil ||
		account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE {
		return AccountStatusUnavailable
	}
	if account.ManuallyDisabled {
		return AccountStatusManuallyDisabled
	}
	return AccountStatusActive
}

// sessionValidForPrivilege 判断会话是否仍有效，用于超管计数等需要区分“有会话”和“仅暂停”的分支。
func sessionValidForPrivilege(
	snapshot *AuthoritativeSnapshot,
	session *pb.AdminSessionModel,
	account *pb.AdminAccountModel,
	securityGeneration uint64,
	now time.Time,
) bool {
	if session.TenantKey != snapshot.TenantKey || session.AccountId != account.Id ||
		session.RevokedAt != 0 || session.AccountGeneration != account.AccountGeneration ||
		session.SecurityGeneration != securityGeneration {
		return false
	}
	if account.QualificationState != pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE ||
		account.ManuallyDisabled || account.LastVerifiedAt <= 0 ||
		!now.Before(time.UnixMicro(account.LastVerifiedAt).Add(_SESSION_QUALIFICATION_FRESHNESS)) {
		return false
	}
	return now.Before(time.UnixMicro(session.AbsoluteExpiresAt)) &&
		now.Before(time.UnixMicro(session.LastQualifiedActivityAt).Add(_SESSION_IDLE_LIMIT))
}

// mutationDenied 把权限裁决原因映射为对外业务错误码，保留中文诊断消息且不回显内部原因枚举。
func mutationDenied(reason MutationDenial) error {
	code := pb.ErrorCode_FORBIDDEN
	switch reason {
	case DenialInvalidMutation:
		code = pb.ErrorCode_INVALID_REQUEST
	case DenialTargetAccountNotFound, DenialRoleGroupNotFound:
		code = pb.ErrorCode_RESOURCE_NOT_FOUND
	}
	return uerror.New(code, mutationDenialMessage(reason))
}

func mutationDenialMessage(reason MutationDenial) string {
	switch reason {
	case DenialActorUnavailable:
		return "管理写入被拒绝: 操作人当前不可用"
	case DenialMissingPermission:
		return "管理写入被拒绝: 缺少所需管理权限"
	case DenialInvalidMutation:
		return "管理写入输入无效"
	case DenialTargetAccountNotFound:
		return "管理写入被拒绝: 目标账号不存在"
	case DenialTargetSelf:
		return "管理写入被拒绝: 普通管理员不能操作本人账号"
	case DenialTargetSuperAdmin:
		return "管理写入被拒绝: 普通管理员不能操作超管账号"
	case DenialTargetUnavailable:
		return "管理写入被拒绝: 目标账号当前不可用"
	case DenialTargetNotEligibleForEnable:
		return "管理写入被拒绝: 目标账号不具备启用资格"
	case DenialLastEffectiveSuperAdmin:
		return "管理写入被拒绝: 不能禁用最后一位有效超管"
	case DenialPendingQ12SuperAdminCount:
		return "管理写入被拒绝: 待确认的超管计数分支不允许执行"
	case DenialPendingQ12UnavailableTarget:
		return "管理写入被拒绝: 待确认的不可用账号绑定分支不允许执行"
	case DenialBindingAddWhileManuallyDisabled:
		return "管理写入被拒绝: 人工禁用期间不能新增绑定"
	case DenialBindingToDisabledGroup:
		return "管理写入被拒绝: 不能新增停用角色组的绑定"
	case DenialDelegationNotGranted:
		return "管理写入被拒绝: 操作人不在目标组的委派名单中"
	case DenialBuiltInRoleProtected:
		return "管理写入被拒绝: 内置超管组受保护"
	case DenialRoleGroupNotFound:
		return "管理写入被拒绝: 目标角色组不存在"
	case DenialRolePermissionsExceedActor:
		return "管理写入被拒绝: 请求的角色权限超出操作人有效权限"
	case DenialSelfBoundRole:
		return "管理写入被拒绝: 普通管理员不能变更本人已绑定组的权限项或启停"
	case DenialRoleMemberScopeRequiresAssign:
		return "管理写入被拒绝: 有成员绑定的角色组变更还要求分配账号权限"
	case DenialRoleGroupHasBindings:
		return "管理写入被拒绝: 普通管理员不能删除仍有绑定的角色组"
	case DenialSuperAdminRequired:
		return "管理写入被拒绝: 该操作只允许有效超管执行"
	case DenialPendingQ12DelegateEligibility:
		return "管理写入被拒绝: 待确认的委派名单新增分支不允许执行"
	default:
		return "管理写入被拒绝: 当前会话无权执行该操作"
	}
}

func mutationInvalidRequest(message string) error {
	return uerror.New(pb.ErrorCode_INVALID_REQUEST, message)
}

// validateMutationID 校验外部提交的服务端内部标识是否为 32 位小写十六进制。
func validateMutationID(field, value string) error {
	if !isOpaqueHexID(value) {
		return mutationInvalidRequest("管理写入参数无效: " + field + " 必须是 32 位小写十六进制")
	}
	return nil
}

// validateMutationIDList 校验标识列表并返回按稳定顺序排列的副本；重复项整次拒绝。
func validateMutationIDList(field string, values []string) ([]string, error) {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if err := validateMutationID(field, value); err != nil {
			return nil, err
		}
		if _, duplicate := seen[value]; duplicate {
			return nil, mutationInvalidRequest("管理写入参数无效: " + field + " 不能重复")
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out, nil
}

func isKnownMutationPermission(permission Permission) bool {
	switch permission {
	case PermissionViewAccountPermissions,
		PermissionAssignAccountPermissions,
		PermissionViewRolePermissions,
		PermissionCreateRolePermissions,
		PermissionEditRolePermissions,
		PermissionCopyRolePermissions,
		PermissionDeleteRolePermissions:
		return true
	default:
		return false
	}
}

// validateMutationPermissions 校验七项权限项、重复项并返回排序后的副本。
func validateMutationPermissions(values []Permission) ([]Permission, error) {
	seen := make(map[Permission]struct{}, len(values))
	out := make([]Permission, 0, len(values))
	for _, value := range values {
		if !isKnownMutationPermission(value) {
			return nil, mutationInvalidRequest("管理写入参数无效: 权限项不是已登记的七项权限")
		}
		if _, duplicate := seen[value]; duplicate {
			return nil, mutationInvalidRequest("管理写入参数无效: 权限项不能重复")
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func validateMutationName(name string) error {
	if strings.TrimSpace(name) == "" || !utf8.ValidString(name) {
		return mutationInvalidRequest("管理写入参数无效: 角色组名称不能为空且必须是有效 UTF-8")
	}
	if utf8.RuneCountInString(name) > _MUTATION_MAX_NAME_LENGTH {
		return mutationInvalidRequest("管理写入参数无效: 角色组名称超过长度上限")
	}
	if strings.ContainsAny(name, "\x00\r\n\t") {
		return mutationInvalidRequest("管理写入参数无效: 角色组名称包含控制字符")
	}
	return nil
}

func sortedMutationStrings(values []string) []string {
	out := append([]string{}, values...)
	sort.Strings(out)
	return out
}

// roleGroupAuditRecord 是角色组审计允许持久化的字段集合，不含凭证、密钥或原始回调体。
type roleGroupAuditRecord struct {
	GroupID            string   `json:"group_id"`
	TenantKey          string   `json:"tenant_key"`
	Name               string   `json:"name"`
	BuiltinKey         string   `json:"builtin_key"`
	BuiltIn            bool     `json:"built_in"`
	Enabled            bool     `json:"enabled"`
	PermissionVersion  uint64   `json:"permission_version"`
	DelegationVersion  uint64   `json:"delegation_version"`
	PermissionIDs      []string `json:"permission_ids"`
	MemberAccountIDs   []string `json:"member_account_ids"`
	DelegateAccountIDs []string `json:"delegate_account_ids"`
	SourceGroupID      string   `json:"source_group_id,omitempty"`
	CreatedAt          int64    `json:"created_at"`
	UpdatedAt          int64    `json:"updated_at"`
}

func roleGroupAuditJSON(
	group *pb.AdminRoleGroupModel,
	permissionIDs, memberIDs, delegateIDs []string,
	sourceGroupID string,
) (string, error) {
	if group == nil {
		return "", nil
	}
	record := roleGroupAuditRecord{
		GroupID:            group.Id,
		TenantKey:          group.TenantKey,
		Name:               group.Name,
		BuiltinKey:         group.BuiltinKey,
		BuiltIn:            group.BuiltinKey != "",
		Enabled:            group.Enabled,
		PermissionVersion:  group.PermissionVersion,
		DelegationVersion:  group.DelegationVersion,
		PermissionIDs:      sortedMutationStrings(permissionIDs),
		MemberAccountIDs:   sortedMutationStrings(memberIDs),
		DelegateAccountIDs: sortedMutationStrings(delegateIDs),
		SourceGroupID:      sourceGroupID,
		CreatedAt:          group.CreatedAt,
		UpdatedAt:          group.UpdatedAt,
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return "", uerror.Errorf(pb.ErrorCode_INTERNAL, "编码角色组审计快照失败: %w", err)
	}
	return string(encoded), nil
}

func mutationRoleGroupRelations(
	snapshot *AuthoritativeSnapshot,
	groupID string,
) (permissionIDs, memberIDs, delegateIDs []string) {
	permissionIDs = make([]string, 0)
	memberIDs = make([]string, 0)
	delegateIDs = make([]string, 0)
	for _, permission := range snapshot.GroupPermissions {
		if permission != nil && permission.GroupId == groupID {
			permissionIDs = append(permissionIDs, permission.PermissionId)
		}
	}
	for _, member := range snapshot.GroupMembers {
		if member != nil && member.GroupId == groupID {
			memberIDs = append(memberIDs, member.AccountId)
		}
	}
	for _, delegate := range snapshot.GroupDelegates {
		if delegate != nil && delegate.GroupId == groupID {
			delegateIDs = append(delegateIDs, delegate.AccountId)
		}
	}
	sort.Strings(permissionIDs)
	sort.Strings(memberIDs)
	sort.Strings(delegateIDs)
	return permissionIDs, memberIDs, delegateIDs
}

func findMutationRoleGroup(snapshot *AuthoritativeSnapshot, groupID string) *pb.AdminRoleGroupModel {
	for _, group := range snapshot.RoleGroups {
		if group != nil && group.TenantKey == snapshot.TenantKey && group.Id == groupID {
			return group
		}
	}
	return nil
}

// appendMutationAudit 在当前事务内写入一条成功审计；缺少事务或写入失败由调用方整笔回滚。
func (s *MutationService) appendMutationAudit(
	ctx context.Context,
	tx *tenantTx,
	caller MutationCaller,
	action, targetType, targetID, beforeSnapshot, afterSnapshot string,
) error {
	if s.newID == nil {
		return uerror.New(pb.ErrorCode_INTERNAL, "生成管理审计 ID 失败: 生成器未配置")
	}
	auditID, err := s.newID()
	if err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "生成管理审计 ID 失败: %w", err)
	}
	source := strings.TrimSpace(caller.Source)
	if source == "" {
		source = _MUTATION_DEFAULT_SOURCE
	}
	audit := &pb.AdminAuditModel{
		Id:             auditID,
		TenantKey:      s.tenant,
		Source:         source,
		ActorType:      _MUTATION_AUDIT_ACTOR_TYPE,
		ActorId:        caller.Session.AccountID,
		Action:         action,
		TargetType:     targetType,
		TargetId:       targetID,
		BeforeSnapshot: beforeSnapshot,
		AfterSnapshot:  afterSnapshot,
		OccurredAt:     tx.readAt.UnixMicro(),
		TraceId:        caller.TraceID,
	}
	return tx.appendAudit(ctx, audit)
}

func mutationAccountIsFresh(account *pb.AdminAccountModel, now time.Time) bool {
	return account != nil &&
		account.QualificationState == pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE &&
		account.LastVerifiedAt > 0 &&
		now.Before(time.UnixMicro(account.LastVerifiedAt).Add(_SESSION_QUALIFICATION_FRESHNESS))
}

func mutationQualificationUnavailable() error {
	return uerror.New(pb.ErrorCode_QUALIFICATION_UNAVAILABLE, "目标账号的在职资格暂时无法确认")
}

func mutationVersionConflict() error {
	return uerror.New(pb.ErrorCode_VERSION_CONFLICT, "配置版本已变化，请重新读取后提交")
}

// SetAccountEnabled 在提交锁内重验操作人后变更账号人工启停状态。
// 禁用会推进账号全端撤销代次并保留角色绑定；启用要求目标在职资格仍新鲜且不恢复旧会话。
func (s *MutationService) SetAccountEnabled(
	ctx context.Context,
	caller MutationCaller,
	input SetAccountEnabledInput,
) error {
	if err := validateMutationID("account_id", input.AccountID); err != nil {
		return err
	}
	return s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		decision := AuthorizeMutation(
			locked.permissionState,
			locked.permissionActor,
			&MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: input.AccountID,
				DesiredEnabled:  input.Enabled,
			},
		)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		target := findSessionAccountByID(locked.snapshot, input.AccountID)
		if target == nil {
			return mutationDenied(DenialTargetAccountNotFound)
		}
		if input.Enabled && !mutationAccountIsFresh(target, tx.readAt) {
			return mutationQualificationUnavailable()
		}

		desiredDisabled := !input.Enabled
		changed := target.ManuallyDisabled != desiredDisabled
		before := proto.Clone(target).(*pb.AdminAccountModel)
		after := proto.Clone(target).(*pb.AdminAccountModel)
		if changed {
			after.ManuallyDisabled = desiredDisabled
			after.UpdatedAt = tx.readAt.UnixMicro()
			if desiredDisabled {
				after.AccountGeneration++
			}
			if err := writer.UpdateAccount(ctx, after); err != nil {
				return err
			}
		}
		memberGroupIDs, delegateGroupIDs := qualificationRelationIDs(locked.snapshot, target.Id)
		beforeSnapshot, err := qualificationAuditJSON(before, memberGroupIDs, delegateGroupIDs)
		if err != nil {
			return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码账号审计前快照失败: %w", err)
		}
		afterSnapshot, err := qualificationAuditJSON(after, memberGroupIDs, delegateGroupIDs)
		if err != nil {
			return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码账号审计后快照失败: %w", err)
		}
		action := _AUDIT_ACTION_MANUAL_ACCOUNT_DISABLED
		if input.Enabled {
			action = _AUDIT_ACTION_MANUAL_ACCOUNT_ENABLED
		}
		return s.appendMutationAudit(
			ctx,
			tx,
			caller,
			action,
			_MUTATION_AUDIT_TARGET_ACCOUNT,
			target.Id,
			beforeSnapshot,
			afterSnapshot,
		)
	})
}

// ReplaceBindings 以新增与移除差集整份替换账号角色组绑定。
// 绑定版本必须匹配最新值；授权与状态检查通过后才写入整份目标状态，任一失败不产生部分绑定。
func (s *MutationService) ReplaceBindings(
	ctx context.Context,
	caller MutationCaller,
	input ReplaceBindingsInput,
) (uint64, error) {
	if err := validateMutationID("account_id", input.AccountID); err != nil {
		return 0, err
	}
	addIDs, err := validateMutationIDList("add_group_ids", input.AddGroupIDs)
	if err != nil {
		return 0, err
	}
	removeIDs, err := validateMutationIDList("remove_group_ids", input.RemoveGroupIDs)
	if err != nil {
		return 0, err
	}
	if requestedGroupIDOverlap(addIDs, removeIDs) {
		return 0, mutationInvalidRequest("管理写入参数无效: 新增与移除集合不能相交")
	}
	var newVersion uint64
	err = s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		target := findSessionAccountByID(locked.snapshot, input.AccountID)
		if target == nil {
			return mutationDenied(DenialTargetAccountNotFound)
		}
		if input.BindingVersion != target.BindingVersion {
			return mutationVersionConflict()
		}
		decision := AuthorizeMutation(
			locked.permissionState,
			locked.permissionActor,
			&MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: input.AccountID,
				AddGroupIDs:     addIDs,
				RemoveGroupIDs:  removeIDs,
			},
		)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		actualAdd := actualAddedGroupIDs(locked.permissionState, target.Id, addIDs)
		actualRemove := actualRemovedGroupIDs(locked.permissionState, target.Id, removeIDs)
		changed := len(actualAdd) > 0 || len(actualRemove) > 0
		before := proto.Clone(target).(*pb.AdminAccountModel)
		after := proto.Clone(target).(*pb.AdminAccountModel)
		if changed {
			for _, groupID := range sortedMutationStrings(actualRemove) {
				if err := writer.DeleteGroupMember(ctx, target.TenantKey, groupID, target.Id); err != nil {
					return err
				}
			}
			for _, groupID := range sortedMutationStrings(actualAdd) {
				member := &pb.AdminGroupMemberModel{
					TenantKey: target.TenantKey,
					GroupId:   groupID,
					AccountId: target.Id,
					CreatedAt: tx.readAt.UnixMicro(),
				}
				if err := writer.InsertGroupMember(ctx, member); err != nil {
					return err
				}
			}
			after.BindingVersion++
			after.UpdatedAt = tx.readAt.UnixMicro()
			if err := writer.UpdateAccount(ctx, after); err != nil {
				return err
			}
		}
		memberSet := make(map[string]struct{})
		beforeMembers, beforeDelegates := qualificationRelationIDs(locked.snapshot, target.Id)
		for _, groupID := range beforeMembers {
			memberSet[groupID] = struct{}{}
		}
		for _, groupID := range actualRemove {
			delete(memberSet, groupID)
		}
		for _, groupID := range actualAdd {
			memberSet[groupID] = struct{}{}
		}
		afterMembers := sortedQualificationKeys(memberSet)
		beforeSnapshot, err := qualificationAuditJSON(before, beforeMembers, beforeDelegates)
		if err != nil {
			return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码绑定审计前快照失败: %w", err)
		}
		afterSnapshot, err := qualificationAuditJSON(after, afterMembers, beforeDelegates)
		if err != nil {
			return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码绑定审计后快照失败: %w", err)
		}
		if err := s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ACCOUNT_BINDINGS_REPLACED,
			_MUTATION_AUDIT_TARGET_ACCOUNT,
			target.Id,
			beforeSnapshot,
			afterSnapshot,
		); err != nil {
			return err
		}
		newVersion = after.BindingVersion
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newVersion, nil
}

// newMutationGroupID 生成新的角色组 ID，并核对格式与当前快照中的 ID 冲突。
func (s *MutationService) newMutationGroupID(snapshot *AuthoritativeSnapshot) (string, error) {
	if s.newID == nil {
		return "", uerror.New(pb.ErrorCode_INTERNAL, "生成角色组 ID 失败: 生成器未配置")
	}
	groupID, err := s.newID()
	if err != nil {
		return "", uerror.Errorf(pb.ErrorCode_INTERNAL, "生成角色组 ID 失败: %w", err)
	}
	if !isOpaqueHexID(groupID) {
		return "", uerror.New(pb.ErrorCode_INTERNAL, "生成角色组 ID 失败: 结果不是 32 位小写十六进制")
	}
	if findMutationRoleGroup(snapshot, groupID) != nil {
		return "", uerror.New(pb.ErrorCode_INTERNAL, "生成角色组 ID 失败: 与现有角色组冲突")
	}
	return groupID, nil
}

// insertNewMutationGroup 在当前事务写入新角色组及其权限项，成员和委派名单保持为空。
func insertNewMutationGroup(
	ctx context.Context,
	writer IMutationStateWriter,
	group *pb.AdminRoleGroupModel,
	permissionIDs []string,
	nowMicros int64,
) error {
	if err := writer.InsertRoleGroup(ctx, group); err != nil {
		return err
	}
	for _, permissionID := range sortedMutationStrings(permissionIDs) {
		permission := &pb.AdminGroupPermissionModel{
			TenantKey:    group.TenantKey,
			GroupId:      group.Id,
			PermissionId: permissionID,
			CreatedAt:    nowMicros,
		}
		if err := writer.InsertGroupPermission(ctx, permission); err != nil {
			return err
		}
	}
	return nil
}

func mutationPermissionIDs(permissions []Permission) []string {
	out := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		out = append(out, string(permission))
	}
	return sortedMutationStrings(out)
}

func mutationPermissionValues(permissionIDs []string) []Permission {
	out := make([]Permission, 0, len(permissionIDs))
	for _, permissionID := range permissionIDs {
		out = append(out, Permission(permissionID))
	}
	return out
}

// CreateRole 在提交锁内按当前有效权限检查后新建普通角色组，版本根初值为 1。
func (s *MutationService) CreateRole(
	ctx context.Context,
	caller MutationCaller,
	input CreateRoleInput,
) (string, error) {
	if err := validateMutationName(input.Name); err != nil {
		return "", err
	}
	permissions, err := validateMutationPermissions(input.Permissions)
	if err != nil {
		return "", err
	}
	var groupID string
	err = s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		decision := AuthorizeMutation(
			locked.permissionState,
			locked.permissionActor,
			&MutationRequest{
				Kind: MutationCreateRoleGroup,
				ProposedRoleGroup: PermissionRoleGroup{
					DisplayName: input.Name,
					Enabled:     input.Enabled,
					BuiltIn:     false,
					Permissions: permissions,
				},
			},
		)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		generatedID, err := s.newMutationGroupID(locked.snapshot)
		if err != nil {
			return err
		}
		group := &pb.AdminRoleGroupModel{
			Id:                generatedID,
			TenantKey:         s.tenant,
			Name:              input.Name,
			BuiltinKey:        "",
			Enabled:           input.Enabled,
			PermissionVersion: 1,
			DelegationVersion: 1,
			CreatedAt:         tx.readAt.UnixMicro(),
			UpdatedAt:         tx.readAt.UnixMicro(),
		}
		permissionIDs := mutationPermissionIDs(permissions)
		if err := insertNewMutationGroup(ctx, writer, group, permissionIDs, tx.readAt.UnixMicro()); err != nil {
			return err
		}
		afterSnapshot, err := roleGroupAuditJSON(group, permissionIDs, nil, nil, "")
		if err != nil {
			return err
		}
		if err := s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ROLE_GROUP_CREATED,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			group.Id,
			"",
			afterSnapshot,
		); err != nil {
			return err
		}
		groupID = group.Id
		return nil
	})
	if err != nil {
		return "", err
	}
	return groupID, nil
}

// CopyRole 复制普通源组权限项为新组；无论源组委派名单是否为空，新组委派均不复制。
func (s *MutationService) CopyRole(
	ctx context.Context,
	caller MutationCaller,
	input CopyRoleInput,
) (string, error) {
	if err := validateMutationID("group_id", input.SourceGroupID); err != nil {
		return "", err
	}
	if err := validateMutationName(input.Name); err != nil {
		return "", err
	}
	var groupID string
	err := s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		permissions := make([]Permission, 0)
		source := findMutationRoleGroup(locked.snapshot, input.SourceGroupID)
		if source != nil {
			for _, permission := range locked.snapshot.GroupPermissions {
				if permission != nil && permission.GroupId == source.Id {
					permissions = append(permissions, Permission(permission.PermissionId))
				}
			}
			sort.Slice(permissions, func(i, j int) bool { return permissions[i] < permissions[j] })
		}
		decision := AuthorizeMutation(
			locked.permissionState,
			locked.permissionActor,
			&MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: input.SourceGroupID,
				ProposedRoleGroup: PermissionRoleGroup{
					DisplayName: input.Name,
					Enabled:     input.Enabled,
					BuiltIn:     false,
					Permissions: permissions,
				},
			},
		)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		if source == nil {
			return mutationDenied(DenialRoleGroupNotFound)
		}
		generatedID, err := s.newMutationGroupID(locked.snapshot)
		if err != nil {
			return err
		}
		group := &pb.AdminRoleGroupModel{
			Id:                generatedID,
			TenantKey:         s.tenant,
			Name:              input.Name,
			BuiltinKey:        "",
			Enabled:           input.Enabled,
			PermissionVersion: 1,
			DelegationVersion: 1,
			CreatedAt:         tx.readAt.UnixMicro(),
			UpdatedAt:         tx.readAt.UnixMicro(),
		}
		permissionIDs := mutationPermissionIDs(permissions)
		if err := insertNewMutationGroup(ctx, writer, group, permissionIDs, tx.readAt.UnixMicro()); err != nil {
			return err
		}
		afterSnapshot, err := roleGroupAuditJSON(group, permissionIDs, nil, nil, source.Id)
		if err != nil {
			return err
		}
		if err := s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ROLE_GROUP_COPIED,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			group.Id,
			"",
			afterSnapshot,
		); err != nil {
			return err
		}
		groupID = group.Id
		return nil
	})
	if err != nil {
		return "", err
	}
	return groupID, nil
}

// EditRole 只修改角色组展示名；权限项、启停、成员和委派由各自独立入口变更。
func (s *MutationService) EditRole(
	ctx context.Context,
	caller MutationCaller,
	input EditRoleInput,
) error {
	if err := validateMutationID("group_id", input.GroupID); err != nil {
		return err
	}
	if err := validateMutationName(input.Name); err != nil {
		return err
	}
	return s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		request := &MutationRequest{
			Kind:              MutationEditRoleGroup,
			TargetRoleGroupID: input.GroupID,
		}
		if current, ok := findPermissionRoleGroup(locked.permissionState, input.GroupID); ok {
			request.ProposedRoleGroup = *current
			request.ProposedRoleGroup.DisplayName = input.Name
		}
		decision := AuthorizeMutation(locked.permissionState, locked.permissionActor, request)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		current := findMutationRoleGroup(locked.snapshot, input.GroupID)
		if current == nil {
			return mutationDenied(DenialRoleGroupNotFound)
		}
		after := proto.Clone(current).(*pb.AdminRoleGroupModel)
		if current.Name != input.Name {
			after.Name = input.Name
			after.UpdatedAt = tx.readAt.UnixMicro()
			if err := writer.UpdateRoleGroup(ctx, after); err != nil {
				return err
			}
		}
		permissionIDs, memberIDs, delegateIDs := mutationRoleGroupRelations(locked.snapshot, current.Id)
		beforeSnapshot, err := roleGroupAuditJSON(current, permissionIDs, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		afterSnapshot, err := roleGroupAuditJSON(after, permissionIDs, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		return s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ROLE_GROUP_RENAMED,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			current.Id,
			beforeSnapshot,
			afterSnapshot,
		)
	})
}

// SetRoleEnabled 只切换角色组启停状态；停用不删除绑定，也不推进权限项或委派版本根。
func (s *MutationService) SetRoleEnabled(
	ctx context.Context,
	caller MutationCaller,
	input SetRoleEnabledInput,
) error {
	if err := validateMutationID("group_id", input.GroupID); err != nil {
		return err
	}
	return s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		request := &MutationRequest{
			Kind:              MutationEditRoleGroup,
			TargetRoleGroupID: input.GroupID,
		}
		if current, ok := findPermissionRoleGroup(locked.permissionState, input.GroupID); ok {
			request.ProposedRoleGroup = *current
			request.ProposedRoleGroup.Enabled = input.Enabled
		}
		decision := AuthorizeMutation(locked.permissionState, locked.permissionActor, request)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		current := findMutationRoleGroup(locked.snapshot, input.GroupID)
		if current == nil {
			return mutationDenied(DenialRoleGroupNotFound)
		}
		after := proto.Clone(current).(*pb.AdminRoleGroupModel)
		if current.Enabled != input.Enabled {
			after.Enabled = input.Enabled
			after.UpdatedAt = tx.readAt.UnixMicro()
			if err := writer.UpdateRoleGroup(ctx, after); err != nil {
				return err
			}
		}
		permissionIDs, memberIDs, delegateIDs := mutationRoleGroupRelations(locked.snapshot, current.Id)
		beforeSnapshot, err := roleGroupAuditJSON(current, permissionIDs, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		afterSnapshot, err := roleGroupAuditJSON(after, permissionIDs, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		action := _AUDIT_ACTION_ROLE_GROUP_DISABLED
		if input.Enabled {
			action = _AUDIT_ACTION_ROLE_GROUP_ENABLED
		}
		return s.appendMutationAudit(
			ctx,
			tx,
			caller,
			action,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			current.Id,
			beforeSnapshot,
			afterSnapshot,
		)
	})
}

func mutationStringSetsEqual(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	leftSet := make(map[string]struct{}, len(left))
	for _, value := range left {
		leftSet[value] = struct{}{}
	}
	for _, value := range right {
		if _, ok := leftSet[value]; !ok {
			return false
		}
	}
	return true
}

// ReplaceGroupPermissions 整份替换角色组权限项；版本不匹配或任一授权拒绝都不更新部分权限项。
func (s *MutationService) ReplaceGroupPermissions(
	ctx context.Context,
	caller MutationCaller,
	input ReplaceGroupPermissionsInput,
) (uint64, error) {
	if err := validateMutationID("group_id", input.GroupID); err != nil {
		return 0, err
	}
	permissions, err := validateMutationPermissions(input.Permissions)
	if err != nil {
		return 0, err
	}
	var newVersion uint64
	err = s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		current := findMutationRoleGroup(locked.snapshot, input.GroupID)
		if current == nil {
			return mutationDenied(DenialRoleGroupNotFound)
		}
		if input.PermissionVersion != current.PermissionVersion {
			return mutationVersionConflict()
		}
		request := &MutationRequest{
			Kind:              MutationEditRoleGroup,
			TargetRoleGroupID: input.GroupID,
		}
		if current, ok := findPermissionRoleGroup(locked.permissionState, input.GroupID); ok {
			request.ProposedRoleGroup = *current
			request.ProposedRoleGroup.Permissions = permissions
		}
		decision := AuthorizeMutation(locked.permissionState, locked.permissionActor, request)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		beforePermissions, memberIDs, delegateIDs := mutationRoleGroupRelations(locked.snapshot, current.Id)
		afterPermissions := mutationPermissionIDs(permissions)
		after := proto.Clone(current).(*pb.AdminRoleGroupModel)
		if !mutationStringSetsEqual(beforePermissions, afterPermissions) {
			beforeSet := make(map[string]struct{}, len(beforePermissions))
			for _, permissionID := range beforePermissions {
				beforeSet[permissionID] = struct{}{}
			}
			afterSet := make(map[string]struct{}, len(afterPermissions))
			for _, permissionID := range afterPermissions {
				afterSet[permissionID] = struct{}{}
			}
			for _, permissionID := range beforePermissions {
				if _, keep := afterSet[permissionID]; keep {
					continue
				}
				if err := writer.DeleteGroupPermission(
					ctx,
					current.TenantKey,
					current.Id,
					permissionID,
				); err != nil {
					return err
				}
			}
			for _, permissionID := range afterPermissions {
				if _, exists := beforeSet[permissionID]; exists {
					continue
				}
				if err := writer.InsertGroupPermission(ctx, &pb.AdminGroupPermissionModel{
					TenantKey:    current.TenantKey,
					GroupId:      current.Id,
					PermissionId: permissionID,
					CreatedAt:    tx.readAt.UnixMicro(),
				}); err != nil {
					return err
				}
			}
			after.PermissionVersion++
			after.UpdatedAt = tx.readAt.UnixMicro()
			if err := writer.UpdateRoleGroup(ctx, after); err != nil {
				return err
			}
		}
		beforeSnapshot, err := roleGroupAuditJSON(current, beforePermissions, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		afterSnapshot, err := roleGroupAuditJSON(after, afterPermissions, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		if err := s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ROLE_GROUP_PERMISSIONS_REPLACED,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			current.Id,
			beforeSnapshot,
			afterSnapshot,
		); err != nil {
			return err
		}
		newVersion = after.PermissionVersion
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newVersion, nil
}

// ReplaceDelegates 整份替换角色组「谁可分配」名单；只有有效超管可执行，Q-12 新增分支由授权层保守拒绝。
func (s *MutationService) ReplaceDelegates(
	ctx context.Context,
	caller MutationCaller,
	input ReplaceDelegatesInput,
) (uint64, error) {
	if err := validateMutationID("group_id", input.GroupID); err != nil {
		return 0, err
	}
	delegateIDs, err := validateMutationIDList("delegate_account_ids", input.DelegateAccountIDs)
	if err != nil {
		return 0, err
	}
	var newVersion uint64
	err = s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		current := findMutationRoleGroup(locked.snapshot, input.GroupID)
		if current == nil {
			return mutationDenied(DenialRoleGroupNotFound)
		}
		if input.DelegationVersion != current.DelegationVersion {
			return mutationVersionConflict()
		}
		decision := AuthorizeMutation(
			locked.permissionState,
			locked.permissionActor,
			&MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: input.GroupID,
				DelegateIDs:       delegateIDs,
			},
		)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		permissionIDs, memberIDs, beforeDelegates := mutationRoleGroupRelations(locked.snapshot, current.Id)
		after := proto.Clone(current).(*pb.AdminRoleGroupModel)
		if !mutationStringSetsEqual(beforeDelegates, delegateIDs) {
			beforeSet := make(map[string]struct{}, len(beforeDelegates))
			for _, accountID := range beforeDelegates {
				beforeSet[accountID] = struct{}{}
			}
			afterSet := make(map[string]struct{}, len(delegateIDs))
			for _, accountID := range delegateIDs {
				afterSet[accountID] = struct{}{}
			}
			for _, accountID := range beforeDelegates {
				if _, keep := afterSet[accountID]; keep {
					continue
				}
				if err := writer.DeleteGroupDelegate(
					ctx,
					current.TenantKey,
					current.Id,
					accountID,
				); err != nil {
					return err
				}
			}
			for _, accountID := range delegateIDs {
				if _, exists := beforeSet[accountID]; exists {
					continue
				}
				if err := writer.InsertGroupDelegate(ctx, &pb.AdminGroupDelegateModel{
					TenantKey: current.TenantKey,
					GroupId:   current.Id,
					AccountId: accountID,
					CreatedAt: tx.readAt.UnixMicro(),
				}); err != nil {
					return err
				}
			}
			after.DelegationVersion++
			after.UpdatedAt = tx.readAt.UnixMicro()
			if err := writer.UpdateRoleGroup(ctx, after); err != nil {
				return err
			}
		}
		beforeSnapshot, err := roleGroupAuditJSON(current, permissionIDs, memberIDs, beforeDelegates, "")
		if err != nil {
			return err
		}
		afterSnapshot, err := roleGroupAuditJSON(after, permissionIDs, memberIDs, delegateIDs, "")
		if err != nil {
			return err
		}
		if err := s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ROLE_GROUP_DELEGATES_REPLACED,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			current.Id,
			beforeSnapshot,
			afterSnapshot,
		); err != nil {
			return err
		}
		newVersion = after.DelegationVersion
		return nil
	})
	if err != nil {
		return 0, err
	}
	return newVersion, nil
}

// DeleteRole 删除普通角色组；超管删除仍有绑定组时同时解除成员关系并推进每个受影响账号的绑定版本。
func (s *MutationService) DeleteRole(
	ctx context.Context,
	caller MutationCaller,
	input DeleteRoleInput,
) error {
	if err := validateMutationID("group_id", input.GroupID); err != nil {
		return err
	}
	return s.mutate(ctx, caller, func(
		ctx context.Context,
		tx *tenantTx,
		locked *mutationLockedState,
		writer IMutationStateWriter,
	) error {
		decision := AuthorizeMutation(
			locked.permissionState,
			locked.permissionActor,
			&MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: input.GroupID,
			},
		)
		if !decision.Allowed {
			return mutationDenied(decision.Reason)
		}
		current := findMutationRoleGroup(locked.snapshot, input.GroupID)
		if current == nil {
			return mutationDenied(DenialRoleGroupNotFound)
		}
		permissionIDs, memberIDs, delegateIDs := mutationRoleGroupRelations(locked.snapshot, current.Id)
		beforeGroupSnapshot, err := roleGroupAuditJSON(
			current,
			permissionIDs,
			memberIDs,
			delegateIDs,
			"",
		)
		if err != nil {
			return err
		}
		for _, permissionID := range permissionIDs {
			if err := writer.DeleteGroupPermission(ctx, current.TenantKey, current.Id, permissionID); err != nil {
				return err
			}
		}
		for _, accountID := range delegateIDs {
			if err := writer.DeleteGroupDelegate(ctx, current.TenantKey, current.Id, accountID); err != nil {
				return err
			}
		}
		for _, accountID := range memberIDs {
			if err := writer.DeleteGroupMember(ctx, current.TenantKey, current.Id, accountID); err != nil {
				return err
			}
			account := findSessionAccountByID(locked.snapshot, accountID)
			if account == nil {
				return uerror.New(pb.ErrorCode_INTERNAL, "删除角色组失败: 成员账号不存在")
			}
			beforeAccount := proto.Clone(account).(*pb.AdminAccountModel)
			afterAccount := proto.Clone(account).(*pb.AdminAccountModel)
			afterAccount.BindingVersion++
			afterAccount.UpdatedAt = tx.readAt.UnixMicro()
			if err := writer.UpdateAccount(ctx, afterAccount); err != nil {
				return err
			}
			beforeMembers, beforeDelegates := qualificationRelationIDs(locked.snapshot, accountID)
			afterMembers := removeMutationString(beforeMembers, current.Id)
			afterDelegates := removeMutationString(beforeDelegates, current.Id)
			beforeAccountSnapshot, err := qualificationAuditJSON(
				beforeAccount,
				beforeMembers,
				beforeDelegates,
			)
			if err != nil {
				return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码账号审计前快照失败: %w", err)
			}
			afterAccountSnapshot, err := qualificationAuditJSON(
				afterAccount,
				afterMembers,
				afterDelegates,
			)
			if err != nil {
				return uerror.Errorf(pb.ErrorCode_INTERNAL, "编码账号审计后快照失败: %w", err)
			}
			if err := s.appendMutationAudit(
				ctx,
				tx,
				caller,
				_AUDIT_ACTION_ACCOUNT_BINDINGS_REMOVED_BY_ROLE_DELETE,
				_MUTATION_AUDIT_TARGET_ACCOUNT,
				accountID,
				beforeAccountSnapshot,
				afterAccountSnapshot,
			); err != nil {
				return err
			}
		}
		if err := writer.DeleteRoleGroup(ctx, current.TenantKey, current.Id); err != nil {
			return err
		}
		return s.appendMutationAudit(
			ctx,
			tx,
			caller,
			_AUDIT_ACTION_ROLE_GROUP_DELETED,
			_MUTATION_AUDIT_TARGET_ROLE_GROUP,
			current.Id,
			beforeGroupSnapshot,
			"",
		)
	})
}

func removeMutationString(values []string, target string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value != target {
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

func roleGroupRowFromModel(group *pb.AdminRoleGroupModel) roleGroupRow {
	return roleGroupRow{
		Id:                group.Id,
		TenantKey:         group.TenantKey,
		Name:              group.Name,
		BuiltinKey:        group.BuiltinKey,
		Enabled:           group.Enabled,
		PermissionVersion: group.PermissionVersion,
		DelegationVersion: group.DelegationVersion,
		CreatedAt:         dbTime(group.CreatedAt),
		UpdatedAt:         dbTime(group.UpdatedAt),
	}
}

// InsertRoleGroup 在当前权威事务中插入一个新角色组。
func (t *gormTenantTransaction) InsertRoleGroup(
	ctx context.Context,
	group *pb.AdminRoleGroupModel,
) error {
	row := roleGroupRowFromModel(group)
	if err := t.tx.WithContext(ctx).Table(_TABLE_ROLE_GROUPS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入角色组失败: %w", err)
	}
	return nil
}

// UpdateRoleGroup 在当前权威事务中按租户和组 ID 覆盖可变的名称、启停与版本字段。
func (t *gormTenantTransaction) UpdateRoleGroup(
	ctx context.Context,
	group *pb.AdminRoleGroupModel,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_ROLE_GROUPS).
		Where("tenant_key = ? AND id = ?", group.TenantKey, group.Id).
		Updates(map[string]any{
			"name":               group.Name,
			"enabled":            group.Enabled,
			"permission_version": group.PermissionVersion,
			"delegation_version": group.DelegationVersion,
			"updated_at":         dbTime(group.UpdatedAt),
		})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "更新角色组失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "更新角色组失败: 目标角色组不存在或未改变")
	}
	return nil
}

// DeleteRoleGroup 在当前权威事务中按租户和组 ID 删除角色组。
func (t *gormTenantTransaction) DeleteRoleGroup(
	ctx context.Context,
	tenantKey, groupID string,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_ROLE_GROUPS).
		Where("tenant_key = ? AND id = ?", tenantKey, groupID).
		Delete(&roleGroupRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "删除角色组失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "删除角色组失败: 目标角色组不存在")
	}
	return nil
}

// InsertGroupPermission 在当前权威事务中新增一条组权限项。
func (t *gormTenantTransaction) InsertGroupPermission(
	ctx context.Context,
	permission *pb.AdminGroupPermissionModel,
) error {
	row := groupPermissionRow{
		TenantKey:    permission.TenantKey,
		GroupId:      permission.GroupId,
		PermissionId: permission.PermissionId,
		CreatedAt:    dbTime(permission.CreatedAt),
	}
	if err := t.tx.WithContext(ctx).Table(_TABLE_GROUP_PERMISSIONS).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入角色组权限项失败: %w", err)
	}
	return nil
}

// DeleteGroupPermission 在当前权威事务中删除一条组权限项。
func (t *gormTenantTransaction) DeleteGroupPermission(
	ctx context.Context,
	tenantKey, groupID, permissionID string,
) error {
	result := t.tx.WithContext(ctx).
		Table(_TABLE_GROUP_PERMISSIONS).
		Where("tenant_key = ? AND group_id = ? AND permission_id = ?", tenantKey, groupID, permissionID).
		Delete(&groupPermissionRow{})
	if result.Error != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "删除角色组权限项失败: %w", result.Error)
	}
	if result.RowsAffected != 1 {
		return uerror.New(pb.ErrorCode_INTERNAL, "删除角色组权限项失败: 目标权限项不存在")
	}
	return nil
}

// InsertGroupDelegate 在当前权威事务中新增一条组委派关系。
func (t *gormTenantTransaction) InsertGroupDelegate(
	ctx context.Context,
	delegate *pb.AdminGroupDelegateModel,
) error {
	row := groupDelegateRow{
		TenantKey: delegate.TenantKey,
		GroupId:   delegate.GroupId,
		AccountId: delegate.AccountId,
		CreatedAt: dbTime(delegate.CreatedAt),
	}
	if err := t.tx.WithContext(ctx).Table(_TABLE_GROUP_DELEGATES).Create(&row).Error; err != nil {
		return uerror.Errorf(pb.ErrorCode_INTERNAL, "写入组委派失败: %w", err)
	}
	return nil
}
