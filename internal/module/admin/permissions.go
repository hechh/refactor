package admin

// 本文件集中实现 admin 模块的权限标识、有效权限计算和生效前操作范围裁决。
// 判定只依赖权威账户、启用组、成员、委派与当前会话资格，不读取 Gin 路由或展示名。

// Permission 是七项管理权限之一的稳定标识，不承载展示名或 HTTP 路由语义。
type Permission string

const (
	// PermissionViewAccountPermissions 表示「查看账号权限管理」。
	PermissionViewAccountPermissions Permission = "view_account_permissions"
	// PermissionAssignAccountPermissions 表示「分配账号权限」。
	PermissionAssignAccountPermissions Permission = "assign_account_permissions"
	// PermissionViewRolePermissions 表示「查看角色权限管理」。
	PermissionViewRolePermissions Permission = "view_role_permissions"
	// PermissionCreateRolePermissions 表示「新建角色权限」。
	PermissionCreateRolePermissions Permission = "create_role_permissions"
	// PermissionEditRolePermissions 表示「编辑角色权限」。
	PermissionEditRolePermissions Permission = "edit_role_permissions"
	// PermissionCopyRolePermissions 表示「复制角色权限」。
	PermissionCopyRolePermissions Permission = "copy_role_permissions"
	// PermissionDeleteRolePermissions 表示「删除角色权限」。
	PermissionDeleteRolePermissions Permission = "delete_role_permissions"
)

// PermissionSet 是一组不重复的权限标识；调用方可以读取或复制返回集合，不应把它当作共享状态。
type PermissionSet map[Permission]struct{}

// NewPermissionSet 从给定权限项构造新的集合，自动去除重复项。
func NewPermissionSet(permissions ...Permission) PermissionSet {
	set := make(PermissionSet, len(permissions))
	for _, permission := range permissions {
		set[permission] = struct{}{}
	}
	return set
}

// Contains 判断集合是否包含指定权限；nil 集合返回 false。
func (s PermissionSet) Contains(permission Permission) bool {
	_, ok := s[permission]
	return ok
}

// ContainsAll 判断集合是否覆盖 required 中的每一项权限；nil 集合不覆盖任何非空要求。
func (s PermissionSet) ContainsAll(required PermissionSet) bool {
	for permission := range required {
		if !s.Contains(permission) {
			return false
		}
	}
	return true
}

// Equal 判断两个集合是否包含完全相同的权限项，忽略 nil 与空集合的差异。
func (s PermissionSet) Equal(other PermissionSet) bool {
	if len(s) != len(other) {
		return false
	}
	for permission := range s {
		if !other.Contains(permission) {
			return false
		}
	}
	return true
}

// AccountStatus 是权限裁决所需的权威账号状态摘要。
type AccountStatus string

const (
	// AccountStatusActive 表示账号仍具备登录资格且未被人工禁用。
	AccountStatusActive AccountStatus = "active"
	// AccountStatusManuallyDisabled 表示账号仍在职、仅被人工禁用；Q-04 只允许撤销绑定。
	AccountStatusManuallyDisabled AccountStatus = "manually_disabled"
	// AccountStatusUnavailable 表示其他不可用或未确认状态；其人工绑定边界受 Q-12 限制，不得据此放行。
	AccountStatusUnavailable AccountStatus = "unavailable"
)

// PermissionAccount 是计算权限与目标范围时读取的权威账号快照。
type PermissionAccount struct {
	ID                     string        // 账号稳定标识
	Status                 AccountStatus // 当前可登录性与人工禁用状态
	SuperAdmin             bool          // 当前已核验的超管资格，用于普通管理员目标范围判定
	HasPrivilegedSession   bool          // 是否至少存在一个有效且可行使超管特权的会话
	PausedBuiltInPrivilege bool          // 是否存在内置组权限因资格暂挂而暂停的有效会话，仅供人工超管计数判断；计数口径待 Q-12 确认
}

// PermissionRoleGroup 是计算权限与角色组成员范围时读取的角色组快照。
type PermissionRoleGroup struct {
	ID          string       // 角色组稳定标识
	DisplayName string       // 展示名，仅用于展示，不参与任何授权判定
	Enabled     bool         // 停用组不提供有效权限
	BuiltIn     bool         // 内置超管组必须显式标记，不能由名称或权限项推断
	Permissions []Permission // 该组登记的权限项集合
}

// PermissionMembership 表示账号与角色组的持久绑定，禁用账号保留的绑定同样计数。
type PermissionMembership struct {
	AccountID string // 被绑定账号的稳定标识
	GroupID   string // 目标角色组稳定标识
}

// PermissionDelegation 表示某个账号获准对指定角色组进行「谁可分配」名单委派。
type PermissionDelegation struct {
	GroupID   string // 被委派的角色组稳定标识
	AccountID string // 获得该组委派资格的账号稳定标识
}

// PermissionState 是权限裁决读取的内存权威快照；调用方应把它当只读值传入。
type PermissionState struct {
	Accounts    []PermissionAccount    // 权威账户状态与超管资格
	Groups      []PermissionRoleGroup  // 角色组启用状态、内置标记及权限项
	Memberships []PermissionMembership // 账号与角色组的全部绑定
	Delegations []PermissionDelegation // 角色组与委派账号的全部关系
}

// PermissionSession 是当前会话已经验明的身份与超管使用资格。
type PermissionSession struct {
	AccountID              string // 当前有效会话所属账号
	HasSuperAdminPrivilege bool   // 会话校验路径联合权威资格得出的超管特权结论
}

// ResolvePermissions 计算当前会话的有效权限集合。
// 有效权限只取当前启用组的并集；内置组额外要求当前会话具有超管使用资格，
// 委派关系和展示名不贡献权限。
func ResolvePermissions(state PermissionState, session PermissionSession) PermissionSet {
	permissions := make(PermissionSet)
	account, ok := findPermissionAccount(state, session.AccountID)
	if !ok || account.Status != AccountStatusActive {
		return permissions
	}

	for _, membership := range state.Memberships {
		if membership.AccountID != account.ID {
			continue
		}
		group, found := findPermissionRoleGroup(state, membership.GroupID)
		if !found || !group.Enabled {
			continue
		}
		// 内置超管组的启用与绑定不等于当前会话可以使用超管权限。
		if group.BuiltIn && !session.HasSuperAdminPrivilege {
			continue
		}
		for _, permission := range group.Permissions {
			permissions[permission] = struct{}{}
		}
	}
	return permissions
}

// MutationKind 标识由 AuthorizeMutation 裁决的管理变更类型。
type MutationKind string

const (
	// MutationSetAccountEnabled 请求变更目标账号的人工启用状态。
	MutationSetAccountEnabled MutationKind = "set_account_enabled"
	// MutationReplaceBindings 请求以目标绑定差集整份替换账号角色组绑定。
	MutationReplaceBindings MutationKind = "replace_bindings"
	// MutationCreateRoleGroup 请求新建普通角色组。
	MutationCreateRoleGroup MutationKind = "create_role_group"
	// MutationCopyRoleGroup 请求复制一个普通源角色组为新组。
	MutationCopyRoleGroup MutationKind = "copy_role_group"
	// MutationEditRoleGroup 请求修改角色组的权限项或启停状态。
	MutationEditRoleGroup MutationKind = "edit_role_group"
	// MutationDeleteRoleGroup 请求删除角色组。
	MutationDeleteRoleGroup MutationKind = "delete_role_group"
	// MutationReplaceRoleDelegates 请求整份替换角色组的「谁可分配」名单。
	MutationReplaceRoleDelegates MutationKind = "replace_role_delegates"
)

// MutationRequest 汇总授权裁决需要的变更输入；不同变更类型只读取对应字段。
type MutationRequest struct {
	Kind              MutationKind        // 本次管理变更的类型
	TargetAccountID   string              // 账号启停或绑定变更的目标账号 ID
	DesiredEnabled    bool                // 账号启停请求期望的最终启用状态
	AddGroupIDs       []string            // 绑定整份替换中拟新增的组 ID
	RemoveGroupIDs    []string            // 绑定整份替换中拟移除的组 ID
	TargetRoleGroupID string              // 编辑、删除或维护名单的目标组 ID
	SourceRoleGroupID string              // 复制操作的源组 ID
	ProposedRoleGroup PermissionRoleGroup // 新建或编辑后的目标组状态
	DelegateIDs       []string            // 整份替换后的「谁可分配」名单账号 ID
}

// MutationDenial 是拒绝管理变更的稳定原因；空值仅用于允许结果。
type MutationDenial string

const (
	// MutationAllowed 表示没有拒绝原因。
	MutationAllowed MutationDenial = ""
	// DenialActorUnavailable 表示操作人账号不存在或当前不是启用状态。
	DenialActorUnavailable MutationDenial = "actor_unavailable"
	// DenialMissingPermission 表示普通管理员缺少当前操作要求的权限项。
	DenialMissingPermission MutationDenial = "missing_permission"
	// DenialInvalidMutation 表示变更类型未知或输入自相矛盾。
	DenialInvalidMutation MutationDenial = "invalid_mutation"
	// DenialTargetAccountNotFound 表示目标账号不在权威账户快照中。
	DenialTargetAccountNotFound MutationDenial = "target_account_not_found"
	// DenialTargetSelf 表示普通管理员试图修改本人账号。
	DenialTargetSelf MutationDenial = "target_self"
	// DenialTargetSuperAdmin 表示普通管理员以超管账号为目标。
	DenialTargetSuperAdmin MutationDenial = "target_super_admin"
	// DenialTargetUnavailable 表示账号处于不可用状态，不能执行该启停操作。
	DenialTargetUnavailable MutationDenial = "target_unavailable"
	// DenialTargetNotEligibleForEnable 表示目标不具备启用所需的在职资格。
	DenialTargetNotEligibleForEnable MutationDenial = "target_not_eligible_for_enable"
	// DenialLastEffectiveSuperAdmin 表示人工操作会移除最后一位已确认有效超管。
	DenialLastEffectiveSuperAdmin MutationDenial = "last_effective_super_admin"
	// DenialPendingQ12SuperAdminCount 表示暂停内置组权限的账号是否计数待 Q-12 确认，不能按放行处理。
	DenialPendingQ12SuperAdminCount MutationDenial = "pending_q12_super_admin_count"
	// DenialPendingQ12UnavailableTarget 表示其他不可用目标的人工绑定边界待 Q-12 确认，不能按放行处理。
	DenialPendingQ12UnavailableTarget MutationDenial = "pending_q12_unavailable_target"
	// DenialBindingAddWhileManuallyDisabled 表示人工禁用期间禁止新增授权，整次请求拒绝。
	DenialBindingAddWhileManuallyDisabled MutationDenial = "binding_add_while_manually_disabled"
	// DenialBindingToDisabledGroup 表示任何人不得新增已停用组的绑定。
	DenialBindingToDisabledGroup MutationDenial = "binding_to_disabled_group"
	// DenialDelegationNotGranted 表示普通管理员不在某个拟变动组的「谁可分配」名单中。
	DenialDelegationNotGranted MutationDenial = "delegation_not_granted"
	// DenialBuiltInRoleProtected 表示内置超管组受保护，或普通授予流程试图绕过超管资格要求。
	DenialBuiltInRoleProtected MutationDenial = "built_in_role_protected"
	// DenialRoleGroupNotFound 表示目标或源角色组不在权威快照中。
	DenialRoleGroupNotFound MutationDenial = "role_group_not_found"
	// DenialRolePermissionsExceedActor 表示普通管理员请求的角色权限项超出其当前有效权限。
	DenialRolePermissionsExceedActor MutationDenial = "role_permissions_exceed_actor"
	// DenialSelfBoundRole 表示普通管理员试图变更本人已绑定组的权限项或启停状态。
	DenialSelfBoundRole MutationDenial = "self_bound_role"
	// DenialRoleMemberScopeRequiresAssign 表示有成员绑定的组变更还要求普通管理员持有分配账号权限。
	DenialRoleMemberScopeRequiresAssign MutationDenial = "role_member_scope_requires_assign"
	// DenialRoleGroupHasBindings 表示普通管理员试图删除仍有成员绑定的角色组。
	DenialRoleGroupHasBindings MutationDenial = "role_group_has_bindings"
	// DenialSuperAdminRequired 表示该操作只允许当前会话有效超管执行。
	DenialSuperAdminRequired MutationDenial = "super_admin_required"
	// DenialPendingQ12DelegateEligibility 表示新增委派对象的资格待 Q-12 确认，不能按放行处理。
	DenialPendingQ12DelegateEligibility MutationDenial = "pending_q12_delegate_eligibility"
)

// MutationDecision 是 AuthorizeMutation 的可观察结果，只表达是否允许及拒绝原因。
type MutationDecision struct {
	Allowed bool           // 是否允许执行该管理变更
	Reason  MutationDenial // 不允许时的稳定拒绝原因；允许时为空
}

// mutationActor 汇总当前操作人已经验明的会话资格与有效权限，避免在裁决分支重复计算。
type mutationActor struct {
	session     PermissionSession // 当前操作人的会话身份与超管资格
	permissions PermissionSet     // 当前操作人的有效权限集合
	isSuperuser bool              // 当前会话是否具有有效超管特权
}

// AuthorizeMutation 在写入生效时判断当前会话是否可执行指定管理变更。
// 它只读取快照，不修改账号、绑定、角色组或委派状态；所有拒绝原因都表示整次拒绝，
// 未确认的 Q-12 分支一律不返回允许结果。
func AuthorizeMutation(
	state PermissionState,
	session PermissionSession,
	request *MutationRequest,
) MutationDecision {
	if request == nil {
		return denyMutation(DenialInvalidMutation)
	}
	actor, ok := findPermissionAccount(state, session.AccountID)
	if !ok || actor.Status != AccountStatusActive {
		return denyMutation(DenialActorUnavailable)
	}
	context := mutationActor{
		session:     session,
		permissions: ResolvePermissions(state, session),
		isSuperuser: session.HasSuperAdminPrivilege,
	}

	switch request.Kind {
	case MutationSetAccountEnabled:
		return authorizeSetAccountEnabled(state, context, request)
	case MutationReplaceBindings:
		return authorizeReplaceBindings(state, context, request)
	case MutationCreateRoleGroup:
		return authorizeCreateRoleGroup(context, request)
	case MutationCopyRoleGroup:
		return authorizeCopyRoleGroup(state, context, request)
	case MutationEditRoleGroup:
		return authorizeEditRoleGroup(state, context, request)
	case MutationDeleteRoleGroup:
		return authorizeDeleteRoleGroup(state, context, request)
	case MutationReplaceRoleDelegates:
		return authorizeReplaceRoleDelegates(state, context, request)
	default:
		return denyMutation(DenialInvalidMutation)
	}
}

// authorizeSetAccountEnabled 核对启停的目标范围、全部保留绑定的委派以及最后一位超管保护。
func authorizeSetAccountEnabled(
	state PermissionState,
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	target, ok := findPermissionAccount(state, request.TargetAccountID)
	if !ok {
		return denyMutation(DenialTargetAccountNotFound)
	}
	switch target.Status {
	case AccountStatusActive, AccountStatusManuallyDisabled:
	case AccountStatusUnavailable:
		if request.DesiredEnabled {
			return denyMutation(DenialTargetNotEligibleForEnable)
		}
		return denyMutation(DenialTargetUnavailable)
	default:
		// 未识别的目标状态不能按可操作账号处理，避免把待定分支默认为放行。
		return denyMutation(DenialTargetUnavailable)
	}
	if !actor.isSuperuser {
		decision := authorizeOrdinaryAccountTarget(state, actor, target)
		if !decision.Allowed {
			return decision
		}
	}

	if request.DesiredEnabled || target.Status != AccountStatusActive {
		return allowMutation()
	}
	return authorizeDisableSuperAdmin(state, target)
}

// authorizeOrdinaryAccountTarget 核对普通管理员对账号启停共有的目标范围和绑定委派边界。
func authorizeOrdinaryAccountTarget(
	state PermissionState,
	actor mutationActor,
	target *PermissionAccount,
) MutationDecision {
	if !actor.permissions.Contains(PermissionAssignAccountPermissions) {
		return denyMutation(DenialMissingPermission)
	}
	if target.ID == actor.session.AccountID {
		return denyMutation(DenialTargetSelf)
	}
	if target.SuperAdmin {
		return denyMutation(DenialTargetSuperAdmin)
	}
	if !allBoundGroupsDelegatedTo(state, target.ID, actor.session.AccountID) {
		return denyMutation(DenialDelegationNotGranted)
	}
	return allowMutation()
}

// authorizeDisableSuperAdmin 在人工禁用时保护最后一位已确认有效超管；
// 暂停内置组权限的账号是否计数未由 Q-12 确认，存在此类候选时不放行。
func authorizeDisableSuperAdmin(state PermissionState, target *PermissionAccount) MutationDecision {
	if !target.SuperAdmin && !target.PausedBuiltInPrivilege {
		return allowMutation()
	}

	remainingClear := 0
	hasPausedCandidate := false
	for _, candidate := range state.Accounts {
		if candidate.ID == target.ID || candidate.Status != AccountStatusActive {
			continue
		}
		if !candidate.HasPrivilegedSession {
			continue
		}
		if candidate.PausedBuiltInPrivilege {
			hasPausedCandidate = true
			continue
		}
		if candidate.SuperAdmin {
			remainingClear++
		}
	}
	if target.PausedBuiltInPrivilege && target.HasPrivilegedSession {
		hasPausedCandidate = true
	}

	if remainingClear > 0 {
		return allowMutation()
	}
	if hasPausedCandidate {
		return denyMutation(DenialPendingQ12SuperAdminCount)
	}
	if target.SuperAdmin && target.HasPrivilegedSession && !target.PausedBuiltInPrivilege {
		return denyMutation(DenialLastEffectiveSuperAdmin)
	}
	return allowMutation()
}

// authorizeReplaceBindings 只对实际新增或移除的组检查停用状态、委派和内置组保护。
func authorizeReplaceBindings(
	state PermissionState,
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	target, ok := findPermissionAccount(state, request.TargetAccountID)
	if !ok {
		return denyMutation(DenialTargetAccountNotFound)
	}
	if requestedGroupIDOverlap(request.AddGroupIDs, request.RemoveGroupIDs) {
		return denyMutation(DenialInvalidMutation)
	}
	if target.Status != AccountStatusActive && target.Status != AccountStatusManuallyDisabled {
		return denyMutation(DenialPendingQ12UnavailableTarget)
	}

	change := bindingChange{
		target:  target,
		added:   actualAddedGroupIDs(state, target.ID, request.AddGroupIDs),
		removed: actualRemovedGroupIDs(state, target.ID, request.RemoveGroupIDs),
	}
	if decision := validateBindingGroupChanges(state, change); !decision.Allowed {
		return decision
	}
	if target.Status == AccountStatusManuallyDisabled && len(change.added) > 0 {
		return denyMutation(DenialBindingAddWhileManuallyDisabled)
	}
	if actor.isSuperuser {
		return allowMutation()
	}
	return authorizeOrdinaryBindingChange(state, actor, change)
}

// bindingChange 保存已经按当前绑定计算出的拟新增与拟移除组，避免对未变化绑定追加检查。
type bindingChange struct {
	target  *PermissionAccount // 本次绑定变更的目标账号
	added   []string           // 相对当前成员关系实际新增的组 ID
	removed []string           // 相对当前成员关系实际移除的组 ID
}

// validateBindingGroupChanges 按顺序校验实际变动组是否存在、是否内置以及新增组是否启用。
func validateBindingGroupChanges(state PermissionState, change bindingChange) MutationDecision {
	for _, groupID := range change.added {
		group, found := findPermissionRoleGroup(state, groupID)
		if !found {
			return denyMutation(DenialRoleGroupNotFound)
		}
		if group.BuiltIn {
			return denyMutation(DenialBuiltInRoleProtected)
		}
		if !group.Enabled {
			return denyMutation(DenialBindingToDisabledGroup)
		}
	}
	for _, groupID := range change.removed {
		group, found := findPermissionRoleGroup(state, groupID)
		if !found {
			return denyMutation(DenialRoleGroupNotFound)
		}
		if group.BuiltIn {
			return denyMutation(DenialBuiltInRoleProtected)
		}
	}
	return allowMutation()
}

// authorizeOrdinaryBindingChange 核对普通管理员对账号的自身/超管目标限制和每个变动组委派。
func authorizeOrdinaryBindingChange(
	state PermissionState,
	actor mutationActor,
	change bindingChange,
) MutationDecision {
	if !actor.permissions.Contains(PermissionAssignAccountPermissions) {
		return denyMutation(DenialMissingPermission)
	}
	if change.target.ID == actor.session.AccountID {
		return denyMutation(DenialTargetSelf)
	}
	if change.target.SuperAdmin {
		return denyMutation(DenialTargetSuperAdmin)
	}
	for _, groupID := range change.added {
		if !isPermissionDelegate(state, groupID, actor.session.AccountID) {
			return denyMutation(DenialDelegationNotGranted)
		}
	}
	for _, groupID := range change.removed {
		if !isPermissionDelegate(state, groupID, actor.session.AccountID) {
			return denyMutation(DenialDelegationNotGranted)
		}
	}
	return allowMutation()
}

// authorizeCreateRoleGroup 要求普通管理员的全部新建权限项都来自自身有效权限。
func authorizeCreateRoleGroup(
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	proposed := &request.ProposedRoleGroup
	if proposed.BuiltIn {
		return denyMutation(DenialBuiltInRoleProtected)
	}
	if actor.isSuperuser {
		return allowMutation()
	}
	if !actor.permissions.Contains(PermissionCreateRolePermissions) {
		return denyMutation(DenialMissingPermission)
	}
	requested := NewPermissionSet(proposed.Permissions...)
	if !actor.permissions.ContainsAll(requested) {
		return denyMutation(DenialRolePermissionsExceedActor)
	}
	return allowMutation()
}

// authorizeCopyRoleGroup 先保护内置源组，再要求普通管理员覆盖源组全部权限项。
func authorizeCopyRoleGroup(
	state PermissionState,
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	source, ok := findPermissionRoleGroup(state, request.SourceRoleGroupID)
	if !ok {
		return denyMutation(DenialRoleGroupNotFound)
	}
	if source.BuiltIn || request.ProposedRoleGroup.BuiltIn {
		return denyMutation(DenialBuiltInRoleProtected)
	}
	if actor.isSuperuser {
		return allowMutation()
	}
	if !actor.permissions.Contains(PermissionCopyRolePermissions) {
		return denyMutation(DenialMissingPermission)
	}
	sourcePermissions := NewPermissionSet(source.Permissions...)
	if !actor.permissions.ContainsAll(sourcePermissions) {
		return denyMutation(DenialRolePermissionsExceedActor)
	}
	return allowMutation()
}

// authorizeEditRoleGroup 检查权限项改前改后覆盖、本人绑定和有成员绑定时的额外范围。
func authorizeEditRoleGroup(
	state PermissionState,
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	current, ok := findPermissionRoleGroup(state, request.TargetRoleGroupID)
	if !ok {
		return denyMutation(DenialRoleGroupNotFound)
	}
	proposed := &request.ProposedRoleGroup
	if current.BuiltIn || proposed.BuiltIn {
		return denyMutation(DenialBuiltInRoleProtected)
	}
	changedPermissions := !permissionListsEqual(current.Permissions, proposed.Permissions)
	changedEnabled := current.Enabled != proposed.Enabled
	if actor.isSuperuser {
		return allowMutation()
	}

	if !actor.permissions.Contains(PermissionEditRolePermissions) {
		return denyMutation(DenialMissingPermission)
	}
	required := NewPermissionSet(current.Permissions...)
	for _, permission := range proposed.Permissions {
		required[permission] = struct{}{}
	}
	if !actor.permissions.ContainsAll(required) {
		return denyMutation(DenialRolePermissionsExceedActor)
	}
	if !changedPermissions && !changedEnabled {
		return allowMutation()
	}
	if permissionAccountHasGroup(state, actor.session.AccountID, current.ID) {
		return denyMutation(DenialSelfBoundRole)
	}
	if !permissionRoleGroupHasMember(state, current.ID) {
		return allowMutation()
	}
	if !actor.permissions.Contains(PermissionAssignAccountPermissions) {
		return denyMutation(DenialRoleMemberScopeRequiresAssign)
	}
	if !isPermissionDelegate(state, current.ID, actor.session.AccountID) {
		return denyMutation(DenialDelegationNotGranted)
	}
	return allowMutation()
}

// authorizeDeleteRoleGroup 保护内置组，并限制普通管理员只能删除零绑定组。
func authorizeDeleteRoleGroup(
	state PermissionState,
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	current, ok := findPermissionRoleGroup(state, request.TargetRoleGroupID)
	if !ok {
		return denyMutation(DenialRoleGroupNotFound)
	}
	if current.BuiltIn {
		return denyMutation(DenialBuiltInRoleProtected)
	}
	if actor.isSuperuser {
		return allowMutation()
	}
	if !actor.permissions.Contains(PermissionDeleteRolePermissions) {
		return denyMutation(DenialMissingPermission)
	}
	if permissionRoleGroupHasMember(state, current.ID) {
		return denyMutation(DenialRoleGroupHasBindings)
	}
	return allowMutation()
}

// authorizeReplaceRoleDelegates 只允许有效超管维护名单；
// 新增对象的资格待 Q-12 确认，保留或移除既有对象不触发新增分支。
func authorizeReplaceRoleDelegates(
	state PermissionState,
	actor mutationActor,
	request *MutationRequest,
) MutationDecision {
	group, ok := findPermissionRoleGroup(state, request.TargetRoleGroupID)
	if !ok {
		return denyMutation(DenialRoleGroupNotFound)
	}
	if !actor.isSuperuser {
		return denyMutation(DenialSuperAdminRequired)
	}
	for _, accountID := range request.DelegateIDs {
		if !isPermissionDelegate(state, group.ID, accountID) {
			return denyMutation(DenialPendingQ12DelegateEligibility)
		}
	}
	return allowMutation()
}

func findPermissionAccount(state PermissionState, accountID string) (*PermissionAccount, bool) {
	for index := range state.Accounts {
		if state.Accounts[index].ID == accountID {
			return &state.Accounts[index], true
		}
	}
	return nil, false
}

func findPermissionRoleGroup(state PermissionState, groupID string) (*PermissionRoleGroup, bool) {
	for index := range state.Groups {
		if state.Groups[index].ID == groupID {
			return &state.Groups[index], true
		}
	}
	return nil, false
}

func isPermissionDelegate(state PermissionState, groupID string, accountID string) bool {
	for _, delegation := range state.Delegations {
		if delegation.GroupID == groupID && delegation.AccountID == accountID {
			return true
		}
	}
	return false
}

func allBoundGroupsDelegatedTo(state PermissionState, accountID string, actorID string) bool {
	for _, membership := range state.Memberships {
		if membership.AccountID != accountID {
			continue
		}
		if !isPermissionDelegate(state, membership.GroupID, actorID) {
			return false
		}
	}
	return true
}

func permissionAccountHasGroup(state PermissionState, accountID string, groupID string) bool {
	for _, membership := range state.Memberships {
		if membership.AccountID == accountID && membership.GroupID == groupID {
			return true
		}
	}
	return false
}

// permissionRoleGroupHasMember 不对成员账号状态做过滤：人工禁用保留的绑定同样计数。
func permissionRoleGroupHasMember(state PermissionState, groupID string) bool {
	for _, membership := range state.Memberships {
		if membership.GroupID == groupID {
			return true
		}
	}
	return false
}

func actualAddedGroupIDs(state PermissionState, accountID string, requested []string) []string {
	added := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, groupID := range requested {
		if _, duplicate := seen[groupID]; duplicate {
			continue
		}
		seen[groupID] = struct{}{}
		if permissionAccountHasGroup(state, accountID, groupID) {
			continue
		}
		added = append(added, groupID)
	}
	return added
}

func actualRemovedGroupIDs(state PermissionState, accountID string, requested []string) []string {
	removed := make([]string, 0, len(requested))
	seen := make(map[string]struct{}, len(requested))
	for _, groupID := range requested {
		if _, duplicate := seen[groupID]; duplicate {
			continue
		}
		seen[groupID] = struct{}{}
		if !permissionAccountHasGroup(state, accountID, groupID) {
			continue
		}
		removed = append(removed, groupID)
	}
	return removed
}

func requestedGroupIDOverlap(addGroupIDs []string, removeGroupIDs []string) bool {
	for _, added := range addGroupIDs {
		for _, removed := range removeGroupIDs {
			if added == removed {
				return true
			}
		}
	}
	return false
}

func permissionListsEqual(left []Permission, right []Permission) bool {
	return NewPermissionSet(left...).Equal(NewPermissionSet(right...))
}

func allowMutation() MutationDecision {
	return MutationDecision{Allowed: true}
}

func denyMutation(reason MutationDenial) MutationDecision {
	return MutationDecision{Reason: reason}
}
