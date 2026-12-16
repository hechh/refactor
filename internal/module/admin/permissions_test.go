package admin

import (
	"reflect"
	"testing"
)

func permissionTestAll() []Permission {
	return []Permission{
		PermissionViewAccountPermissions,
		PermissionAssignAccountPermissions,
		PermissionViewRolePermissions,
		PermissionCreateRolePermissions,
		PermissionEditRolePermissions,
		PermissionCopyRolePermissions,
		PermissionDeleteRolePermissions,
	}
}

func permissionTestCloneState(state PermissionState) PermissionState {
	clone := PermissionState{
		Accounts:    append([]PermissionAccount(nil), state.Accounts...),
		Groups:      make([]PermissionRoleGroup, len(state.Groups)),
		Memberships: append([]PermissionMembership(nil), state.Memberships...),
		Delegations: append([]PermissionDelegation(nil), state.Delegations...),
	}
	for index, group := range state.Groups {
		group.Permissions = append([]Permission(nil), group.Permissions...)
		clone.Groups[index] = group
	}
	return clone
}

func permissionTestAssertSet(
	t *testing.T,
	got PermissionSet,
	want PermissionSet,
	state PermissionState,
	session PermissionSession,
) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Errorf(
			"权限集合不匹配: got %v；want %v；session=%+v；state=%+v",
			got,
			want,
			session,
			state,
		)
	}
}

func permissionTestAssertDecision(
	t *testing.T,
	got MutationDecision,
	wantAllowed bool,
	wantReason MutationDenial,
	state PermissionState,
	session PermissionSession,
	request *MutationRequest,
) {
	t.Helper()

	if got.Allowed != wantAllowed || got.Reason != wantReason {
		t.Errorf(
			"授权判定不匹配: got Allowed=%v Reason=%q；want Allowed=%v Reason=%q；session=%+v；request=%+v；state=%+v",
			got.Allowed,
			got.Reason,
			wantAllowed,
			wantReason,
			session,
			request,
			state,
		)
	}
}

func permissionTestBaseState() PermissionState {
	return PermissionState{
		Accounts: []PermissionAccount{
			{ID: "ordinary", Status: AccountStatusActive},
			{ID: "target", Status: AccountStatusActive},
			{ID: "super", Status: AccountStatusActive, SuperAdmin: true, HasPrivilegedSession: true},
			{ID: "super-target", Status: AccountStatusActive, SuperAdmin: true, HasPrivilegedSession: true},
			{ID: "manual-target", Status: AccountStatusManuallyDisabled},
			{ID: "unavailable-target", Status: AccountStatusUnavailable},
		},
		Groups: []PermissionRoleGroup{
			{
				ID:          "assign",
				DisplayName: "分配权限",
				Enabled:     true,
				Permissions: []Permission{PermissionAssignAccountPermissions},
			},
			{
				ID:          "team-a",
				DisplayName: "甲组",
				Enabled:     true,
				Permissions: []Permission{PermissionViewAccountPermissions},
			},
			{
				ID:          "team-b",
				DisplayName: "乙组",
				Enabled:     true,
				Permissions: []Permission{PermissionViewAccountPermissions},
			},
			{
				ID:          "team-c",
				DisplayName: "丙组",
				Enabled:     true,
				Permissions: []Permission{PermissionViewAccountPermissions},
			},
			{
				ID:          "closed",
				DisplayName: "停用组",
				Enabled:     false,
				Permissions: []Permission{PermissionViewAccountPermissions},
			},
			{
				ID:          "builtin",
				DisplayName: "值班组",
				Enabled:     true,
				BuiltIn:     true,
				Permissions: permissionTestAll(),
			},
		},
		Memberships: []PermissionMembership{
			{AccountID: "ordinary", GroupID: "assign"},
			{AccountID: "super", GroupID: "builtin"},
			{AccountID: "super-target", GroupID: "builtin"},
			{AccountID: "target", GroupID: "team-a"},
			{AccountID: "manual-target", GroupID: "team-a"},
			{AccountID: "unavailable-target", GroupID: "team-a"},
		},
		Delegations: []PermissionDelegation{
			{GroupID: "team-a", AccountID: "ordinary"},
			{GroupID: "team-b", AccountID: "ordinary"},
			{GroupID: "closed", AccountID: "ordinary"},
		},
	}
}

func permissionTestRemoveAccount(state *PermissionState, accountID string) {
	kept := make([]PermissionAccount, 0, len(state.Accounts))
	for _, account := range state.Accounts {
		if account.ID != accountID {
			kept = append(kept, account)
		}
	}
	state.Accounts = kept
}

func permissionTestRemoveMembership(state *PermissionState, accountID string, groupID string) {
	kept := make([]PermissionMembership, 0, len(state.Memberships))
	for _, membership := range state.Memberships {
		if membership.AccountID == accountID && membership.GroupID == groupID {
			continue
		}
		kept = append(kept, membership)
	}
	state.Memberships = kept
}

func permissionTestSetAccountStatus(state *PermissionState, accountID string, status AccountStatus) {
	for index := range state.Accounts {
		if state.Accounts[index].ID == accountID {
			state.Accounts[index].Status = status
		}
	}
}

func permissionTestRoleState() PermissionState {
	return PermissionState{
		Accounts: []PermissionAccount{
			{ID: "ordinary", Status: AccountStatusActive},
			{ID: "other", Status: AccountStatusActive},
			{ID: "disabled-member", Status: AccountStatusManuallyDisabled},
			{ID: "super", Status: AccountStatusActive, SuperAdmin: true, HasPrivilegedSession: true},
		},
		Groups: []PermissionRoleGroup{
			{
				ID:          "actor-base",
				DisplayName: "操作人基础角色",
				Enabled:     true,
				Permissions: []Permission{
					PermissionViewRolePermissions,
					PermissionCreateRolePermissions,
					PermissionEditRolePermissions,
					PermissionCopyRolePermissions,
					PermissionDeleteRolePermissions,
				},
			},
			{
				ID:          "assign-role",
				DisplayName: "角色分配权限",
				Enabled:     true,
				Permissions: []Permission{PermissionAssignAccountPermissions},
			},
			{
				ID:          "builtin",
				DisplayName: "值班组",
				Enabled:     true,
				BuiltIn:     true,
				Permissions: permissionTestAll(),
			},
			{
				ID:          "role-empty",
				DisplayName: "空绑定角色",
				Enabled:     true,
				Permissions: []Permission{PermissionViewRolePermissions},
			},
			{
				ID:          "role-bound",
				DisplayName: "有绑定角色",
				Enabled:     true,
				Permissions: []Permission{PermissionViewRolePermissions},
			},
			{
				ID:          "role-disabled-bound",
				DisplayName: "禁用成员角色",
				Enabled:     true,
				Permissions: []Permission{PermissionViewRolePermissions},
			},
			{
				ID:          "role-source",
				DisplayName: "可复制角色",
				Enabled:     true,
				Permissions: []Permission{PermissionViewRolePermissions},
			},
			{
				ID:          "role-source-wide",
				DisplayName: "含越权项角色",
				Enabled:     true,
				Permissions: []Permission{
					PermissionViewRolePermissions,
					PermissionViewAccountPermissions,
				},
			},
		},
		Memberships: []PermissionMembership{
			{AccountID: "ordinary", GroupID: "actor-base"},
			{AccountID: "super", GroupID: "builtin"},
			{AccountID: "other", GroupID: "role-bound"},
			{AccountID: "disabled-member", GroupID: "role-disabled-bound"},
		},
	}
}

// Test_ResolvePermissions_EffectiveSet 验证启用组并集、会话超管资格和委派边界。
func Test_ResolvePermissions_EffectiveSet(t *testing.T) {
	tests := []struct {
		name    string
		state   PermissionState
		session PermissionSession
		want    PermissionSet
	}{
		{
			name: "[BR-12/AC-33] 启用组取并集且停用组不贡献权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{ID: "member", Status: AccountStatusActive},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:      "first",
						Enabled: true,
						Permissions: []Permission{
							PermissionViewAccountPermissions,
							PermissionAssignAccountPermissions,
						},
					},
					{
						ID:      "second",
						Enabled: true,
						Permissions: []Permission{
							PermissionViewAccountPermissions,
							PermissionViewRolePermissions,
						},
					},
					{
						ID:          "disabled",
						Enabled:     false,
						Permissions: []Permission{PermissionDeleteRolePermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "member", GroupID: "first"},
					{AccountID: "member", GroupID: "second"},
					{AccountID: "member", GroupID: "disabled"},
				},
			},
			session: PermissionSession{AccountID: "member"},
			want: NewPermissionSet(
				PermissionViewAccountPermissions,
				PermissionAssignAccountPermissions,
				PermissionViewRolePermissions,
			),
		},
		{
			name: "[BR-12/AC-33] 停用一组后其他启用组提供的相同权限仍保留",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{ID: "member", Status: AccountStatusActive},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:      "stopped-contribution",
						Enabled: false,
						Permissions: []Permission{
							PermissionViewAccountPermissions,
							PermissionAssignAccountPermissions,
						},
					},
					{
						ID:          "remaining-contribution",
						Enabled:     true,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "member", GroupID: "stopped-contribution"},
					{AccountID: "member", GroupID: "remaining-contribution"},
				},
			},
			session: PermissionSession{AccountID: "member"},
			want:    NewPermissionSet(PermissionViewAccountPermissions),
		},
		{
			name: "[BR-12] 没有任何成员绑定时权限集合为空",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{ID: "member", Status: AccountStatusActive},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "enabled",
						Enabled:     true,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
				},
			},
			session: PermissionSession{AccountID: "member"},
			want:    NewPermissionSet(),
		},
		{
			name: "[BR-12] 非启用账号不计算有效权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{ID: "member", Status: AccountStatusManuallyDisabled},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "enabled",
						Enabled:     true,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "member", GroupID: "enabled"},
				},
			},
			session: PermissionSession{AccountID: "member", HasSuperAdminPrivilege: true},
			want:    NewPermissionSet(),
		},
		{
			name: "[BR-12/BR-16] 显示名不参与内置组判定",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{ID: "member", Status: AccountStatusActive},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "named-like-builtin",
						DisplayName: "内置超管组",
						Enabled:     true,
						BuiltIn:     false,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
					{
						ID:          "flagged-builtin",
						DisplayName: "普通值班组",
						Enabled:     true,
						BuiltIn:     true,
						Permissions: permissionTestAll(),
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "member", GroupID: "named-like-builtin"},
					{AccountID: "member", GroupID: "flagged-builtin"},
				},
			},
			session: PermissionSession{AccountID: "member"},
			want:    NewPermissionSet(PermissionViewAccountPermissions),
		},
		{
			name: "[BR-16] 只在委派名单中不获得该组权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{ID: "delegate", Status: AccountStatusActive},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "delegated",
						Enabled:     true,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
				},
				Delegations: []PermissionDelegation{
					{GroupID: "delegated", AccountID: "delegate"},
				},
			},
			session: PermissionSession{AccountID: "delegate"},
			want:    NewPermissionSet(),
		},
		{
			name: "[BR-08/AC-18] 超管资格暂不可查时仅暂停内置组权限并保留普通权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{
						ID:                     "super",
						Status:                 AccountStatusActive,
						SuperAdmin:             true,
						PausedBuiltInPrivilege: true,
					},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "builtin",
						Enabled:     true,
						BuiltIn:     true,
						Permissions: permissionTestAll(),
					},
					{
						ID:          "ordinary",
						Enabled:     true,
						Permissions: []Permission{PermissionAssignAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "super", GroupID: "builtin"},
					{AccountID: "super", GroupID: "ordinary"},
				},
			},
			session: PermissionSession{AccountID: "super"},
			want:    NewPermissionSet(PermissionAssignAccountPermissions),
		},
		{
			name: "[BR-08/AC-19] 重新确认超管资格后原会话恢复内置组权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{
						ID:         "super",
						Status:     AccountStatusActive,
						SuperAdmin: true,
					},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "builtin",
						Enabled:     true,
						BuiltIn:     true,
						Permissions: permissionTestAll(),
					},
					{
						ID:          "ordinary",
						Enabled:     true,
						Permissions: []Permission{PermissionAssignAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "super", GroupID: "builtin"},
					{AccountID: "super", GroupID: "ordinary"},
				},
			},
			session: PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true},
			want:    NewPermissionSet(permissionTestAll()...),
		},
		{
			name: "[BR-08/AC-21] 旧会话不因账号当前获授超管资格而取得内置组权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{
						ID:         "super",
						Status:     AccountStatusActive,
						SuperAdmin: true,
					},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "builtin",
						Enabled:     true,
						BuiltIn:     true,
						Permissions: permissionTestAll(),
					},
					{
						ID:          "ordinary",
						Enabled:     true,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "super", GroupID: "builtin"},
					{AccountID: "super", GroupID: "ordinary"},
				},
			},
			session: PermissionSession{AccountID: "super"},
			want:    NewPermissionSet(PermissionViewAccountPermissions),
		},
		{
			name: "[BR-08/AC-21] 经核验的新会话可使用内置组权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{
						ID:         "super",
						Status:     AccountStatusActive,
						SuperAdmin: true,
					},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "builtin",
						Enabled:     true,
						BuiltIn:     true,
						Permissions: permissionTestAll(),
					},
					{
						ID:          "ordinary",
						Enabled:     true,
						Permissions: []Permission{PermissionViewAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "super", GroupID: "builtin"},
					{AccountID: "super", GroupID: "ordinary"},
				},
			},
			session: PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true},
			want:    NewPermissionSet(permissionTestAll()...),
		},
		{
			name: "[BR-12/BR-08] 未绑定内置组时超管会话也不取得七项权限",
			state: PermissionState{
				Accounts: []PermissionAccount{
					{
						ID:                   "super",
						Status:               AccountStatusActive,
						SuperAdmin:           true,
						HasPrivilegedSession: true,
					},
				},
				Groups: []PermissionRoleGroup{
					{
						ID:          "builtin",
						Enabled:     true,
						BuiltIn:     true,
						Permissions: permissionTestAll(),
					},
					{
						ID:          "ordinary",
						Enabled:     true,
						Permissions: []Permission{PermissionAssignAccountPermissions},
					},
				},
				Memberships: []PermissionMembership{
					{AccountID: "super", GroupID: "ordinary"},
				},
			},
			session: PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true},
			want:    NewPermissionSet(PermissionAssignAccountPermissions),
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			before := permissionTestCloneState(testCase.state)
			got := ResolvePermissions(testCase.state, testCase.session)
			permissionTestAssertSet(t, got, testCase.want, testCase.state, testCase.session)
			if !reflect.DeepEqual(testCase.state, before) {
				t.Errorf("ResolvePermissions 不应修改输入状态: got %+v；want %+v", testCase.state, before)
			}
		})
	}
}

// Test_AuthorizeMutation_Bindings 验证绑定差集、委派范围和人工禁用目标边界。
func Test_AuthorizeMutation_Bindings(t *testing.T) {
	ordinarySession := func(*PermissionState) PermissionSession {
		return PermissionSession{AccountID: "ordinary"}
	}
	superSession := func(*PermissionState) PermissionSession {
		return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
	}

	tests := []struct {
		name        string
		arrange     func(*PermissionState) PermissionSession
		request     MutationRequest
		wantAllowed bool
		wantReason  MutationDenial
	}{
		{
			name:    "[BR-13/AC-34] 全部变动组均获委派时不要求操作人持有目标组",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-b"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-13/AC-34] 任一拟变动组未获委派时整次拒绝",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-b", "team-c"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialDelegationNotGranted,
		},
		{
			name: "[BR-13] 不对未变化绑定追加名单检查",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "target", GroupID: "team-c"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-b"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-13/AC-35] 普通管理员不得修改本人绑定",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "ordinary",
				AddGroupIDs:     []string{"team-b"},
			},
			wantReason: DenialTargetSelf,
		},
		{
			name:    "[BR-13/AC-35] 普通管理员不得以超管为目标",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "super-target",
				AddGroupIDs:     []string{"team-b"},
			},
			wantReason: DenialTargetSuperAdmin,
		},
		{
			name: "[BR-16/AC-34] 具备委派资格但缺分配账号权限仍拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveMembership(state, "ordinary", "assign")
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-b"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-08/AC-18] 超管资格暂挂时内置组权限暂停且不能绕过分配权限",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super"}
			},
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-b"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialMissingPermission,
		},
		{
			name:    "[BR-13] 有效超管不受普通管理员的目标与变动组委派范围限制",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-c"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-13] 有效超管可管理超管目标的普通组绑定",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "super-target",
				AddGroupIDs:     []string{"team-b"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-13/AC-38] 超管也不得新增已停用组绑定",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"closed"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialBindingToDisabledGroup,
		},
		{
			name: "[BR-13/AC-38] 停用组保留绑定仍可按委派撤销",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "target", GroupID: "closed"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				RemoveGroupIDs:  []string{"closed"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-13/AC-36] 人工禁用目标可只撤销已委派普通组",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "manual-target",
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-13/AC-37] 人工禁用目标的混合增删整次拒绝",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "manual-target",
				AddGroupIDs:     []string{"team-b"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialBindingAddWhileManuallyDisabled,
		},
		{
			name:    "[BR-13] 超管也不得向人工禁用目标新增授权",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "manual-target",
				AddGroupIDs:     []string{"team-b"},
			},
			wantReason: DenialBindingAddWhileManuallyDisabled,
		},
		{
			name:    "[Q-12] 其他不可用目标的普通管理员绑定分支不默认授权",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "unavailable-target",
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialPendingQ12UnavailableTarget,
		},
		{
			name:    "[Q-12] 其他不可用目标的超管绑定分支也不默认授权",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "unavailable-target",
				AddGroupIDs:     []string{"team-b"},
			},
			wantReason: DenialPendingQ12UnavailableTarget,
		},
		{
			name: "[Q-12] 未识别的目标状态在绑定裁绝不默认放行",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestSetAccountStatus(state, "target", AccountStatus("unconfirmed"))
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialPendingQ12UnavailableTarget,
		},
		{
			name:    "[BR-08/BR-16] 普通授予流程不得手工新增内置组绑定",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"builtin"},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name:    "[BR-08/BR-16] 普通授予流程不得手工移除内置组绑定",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "super-target",
				RemoveGroupIDs:  []string{"builtin"},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name:    "[BR-13] 目标账号不存在时拒绝",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "missing-account",
				AddGroupIDs:     []string{"team-b"},
			},
			wantReason: DenialTargetAccountNotFound,
		},
		{
			name:    "[BR-13] 变动组不存在时拒绝",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"missing-group"},
			},
			wantReason: DenialRoleGroupNotFound,
		},
		{
			name:    "[BR-13] 同一变动组不得同时列入新增和移除",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationReplaceBindings,
				TargetAccountID: "target",
				AddGroupIDs:     []string{"team-a"},
				RemoveGroupIDs:  []string{"team-a"},
			},
			wantReason: DenialInvalidMutation,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			state := permissionTestBaseState()
			session := testCase.arrange(&state)
			request := &testCase.request
			before := permissionTestCloneState(state)

			got := AuthorizeMutation(state, session, request)

			permissionTestAssertDecision(
				t,
				got,
				testCase.wantAllowed,
				testCase.wantReason,
				state,
				session,
				request,
			)
			if !reflect.DeepEqual(state, before) {
				t.Errorf("AuthorizeMutation 不应修改输入状态: got %+v；want %+v", state, before)
			}
		})
	}
}

// Test_AuthorizeMutation_AccountStates 验证启停范围与人工最后一位有效超管保护。
func Test_AuthorizeMutation_AccountStates(t *testing.T) {
	ordinarySession := func(*PermissionState) PermissionSession {
		return PermissionSession{AccountID: "ordinary"}
	}
	superSession := func(*PermissionState) PermissionSession {
		return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
	}

	tests := []struct {
		name        string
		arrange     func(*PermissionState) PermissionSession
		request     MutationRequest
		wantAllowed bool
		wantReason  MutationDenial
	}{
		{
			name:    "[BR-03] 普通管理员具备分配权限且目标各组均已委派时可禁用",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "target",
				DesiredEnabled:  false,
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-03] 目标有任一组未获委派时普通管理员拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "target", GroupID: "team-c"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "target",
				DesiredEnabled:  false,
			},
			wantReason: DenialDelegationNotGranted,
		},
		{
			name:    "[BR-03/AC-35] 普通管理员不能对本人启停",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "ordinary",
				DesiredEnabled:  false,
			},
			wantReason: DenialTargetSelf,
		},
		{
			name:    "[BR-03] 普通管理员不能对超管启停",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "super-target",
				DesiredEnabled:  false,
			},
			wantReason: DenialTargetSuperAdmin,
		},
		{
			name: "[BR-03] 普通管理员缺少分配账号权限时拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveMembership(state, "ordinary", "assign")
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "target",
				DesiredEnabled:  false,
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-08/AC-18] 暂停超管资格后不能凭普通管理员范围操作账号",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super"}
			},
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "target",
				DesiredEnabled:  false,
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-03/BR-08/AC-22] 人工操作不得禁用最后一位有效超管",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveAccount(state, "super-target")
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "super",
				DesiredEnabled:  false,
			},
			wantReason: DenialLastEffectiveSuperAdmin,
		},
		{
			name:    "[BR-03/BR-08/AC-22] 仍有其他有效超管时允许禁用当前超管",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "super-target",
				DesiredEnabled:  false,
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[Q-12] 暂停内置组权限的账号是否计入最后一位超管待定时不默认放行",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveAccount(state, "super-target")
				state.Accounts = append(state.Accounts, PermissionAccount{
					ID:                     "paused-peer",
					Status:                 AccountStatusActive,
					SuperAdmin:             true,
					HasPrivilegedSession:   true,
					PausedBuiltInPrivilege: true,
				})
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "super",
				DesiredEnabled:  false,
			},
			wantReason: DenialPendingQ12SuperAdminCount,
		},
		{
			name:    "[BR-03] 有效超管不受普通管理员目标各组委派名单限制",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "target",
				DesiredEnabled:  false,
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-03] 目标仅被人工禁用且已获委派时可恢复启用",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "manual-target",
				DesiredEnabled:  true,
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name:    "[BR-03] 目标不具备启用资格时超管也不得启用",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "unavailable-target",
				DesiredEnabled:  true,
			},
			wantReason: DenialTargetNotEligibleForEnable,
		},
		{
			name:    "[BR-03] 不可用目标不得被人工禁用",
			arrange: superSession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "unavailable-target",
				DesiredEnabled:  false,
			},
			wantReason: DenialTargetUnavailable,
		},
		{
			name: "[Q-12] 未识别的目标状态在启停裁绝不默认放行",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestSetAccountStatus(state, "target", AccountStatus("unconfirmed"))
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "target",
				DesiredEnabled:  false,
			},
			wantReason: DenialTargetUnavailable,
		},
		{
			name:    "[BR-03] 目标账号不存在时拒绝",
			arrange: ordinarySession,
			request: MutationRequest{
				Kind:            MutationSetAccountEnabled,
				TargetAccountID: "missing-account",
				DesiredEnabled:  false,
			},
			wantReason: DenialTargetAccountNotFound,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			state := permissionTestBaseState()
			session := testCase.arrange(&state)
			request := &testCase.request
			before := permissionTestCloneState(state)

			got := AuthorizeMutation(state, session, request)

			permissionTestAssertDecision(
				t,
				got,
				testCase.wantAllowed,
				testCase.wantReason,
				state,
				session,
				request,
			)
			if !reflect.DeepEqual(state, before) {
				t.Errorf("AuthorizeMutation 不应修改输入状态: got %+v；want %+v", state, before)
			}
		})
	}
}

// Test_AuthorizeMutation_RoleGroups 验证角色组权限上限、内置组保护和成员范围。
func Test_AuthorizeMutation_RoleGroups(t *testing.T) {
	tests := []struct {
		name        string
		arrange     func(*PermissionState) PermissionSession
		request     MutationRequest
		wantAllowed bool
		wantReason  MutationDenial
	}{
		{
			name: "[BR-14] 普通管理员新建权限项不超出有效权限时允许",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind: MutationCreateRoleGroup,
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionCreateRolePermissions},
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-14/AC-39] 普通管理员新建含未持有权限时整次拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind: MutationCreateRoleGroup,
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionViewAccountPermissions},
				},
			},
			wantReason: DenialRolePermissionsExceedActor,
		},
		{
			name: "[BR-14] 普通管理员缺少新建权限时拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveMembership(state, "ordinary", "actor-base")
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind: MutationCreateRoleGroup,
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-14] 有效超管可新建包含任意普通权限项的非内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind: MutationCreateRoleGroup,
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: permissionTestAll(),
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-16/AC-44] 任何人都不能新建内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind: MutationCreateRoleGroup,
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					BuiltIn:     true,
					Permissions: permissionTestAll(),
				},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name: "[BR-14] 普通管理员复制源权限在自身范围内时允许",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "role-source",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-14/AC-39] 复制源含任一越权项时整次拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "role-source-wide",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true},
			},
			wantReason: DenialRolePermissionsExceedActor,
		},
		{
			name: "[BR-14] 普通管理员缺少复制权限时拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveMembership(state, "ordinary", "actor-base")
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "role-source",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true},
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-14] 有效超管可复制非内置普通源组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "role-source-wide",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-14/BR-16/AC-44] 有效超管也不能复制内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "builtin",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name: "[BR-14] 复制出的新组不能声明为内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "role-source",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true, BuiltIn: true},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name: "[BR-14] 复制源不存在时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationCopyRoleGroup,
				SourceRoleGroupID: "missing-group",
				ProposedRoleGroup: PermissionRoleGroup{Enabled: true},
			},
			wantReason: DenialRoleGroupNotFound,
		},
		{
			name: "[BR-16/AC-43] 有删除权限的普通管理员可删除零绑定普通组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-empty",
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-16/AC-43] 普通管理员不得删除仍有绑定的普通组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-bound",
			},
			wantReason: DenialRoleGroupHasBindings,
		},
		{
			name: "[BR-16/AC-43] 人工禁用账号保留的绑定也阻止普通管理员删除组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-disabled-bound",
			},
			wantReason: DenialRoleGroupHasBindings,
		},
		{
			name: "[BR-16/AC-43] 有效超管可删除仍有绑定的普通组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-bound",
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-16/AC-44] 任何人都不能删除内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "builtin",
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name: "[BR-16] 普通管理员缺少删除权限时拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveMembership(state, "ordinary", "actor-base")
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-empty",
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-15/AC-41] 普通管理员不得变更本人已绑定组的权限项与启停",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "ordinary", GroupID: "role-bound"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialSelfBoundRole,
		},
		{
			name: "[BR-15/AC-41] 普通管理员无法覆盖改前权限时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-source-wide",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialRolePermissionsExceedActor,
		},
		{
			name: "[BR-15] 普通管理员无法覆盖改后权限时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionViewAccountPermissions},
				},
			},
			wantReason: DenialRolePermissionsExceedActor,
		},
		{
			name: "[BR-15/AC-42] 零绑定组仅按覆盖规则修改权限项",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-empty",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionCreateRolePermissions},
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-15/AC-42] 零绑定组启停同样不需要额外分配权限",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-empty",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-15/AC-42] 有保留绑定的组缺分配权限时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialRoleMemberScopeRequiresAssign,
		},
		{
			name: "[BR-15/AC-42] 人工禁用成员保留的绑定也需分配权限",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-disabled-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionCreateRolePermissions},
				},
			},
			wantReason: DenialRoleMemberScopeRequiresAssign,
		},
		{
			name: "[BR-15] 有分配权限但不在组委派名单时拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "ordinary", GroupID: "assign-role"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialDelegationNotGranted,
		},
		{
			name: "[BR-15/AC-42] 覆盖权限、分配权限和成员组委派均满足时允许启停",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "ordinary", GroupID: "assign-role"},
				)
				state.Delegations = append(
					state.Delegations,
					PermissionDelegation{GroupID: "role-bound", AccountID: "ordinary"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-15] 满足分配权限和名单后修改权限项也允许",
			arrange: func(state *PermissionState) PermissionSession {
				state.Memberships = append(
					state.Memberships,
					PermissionMembership{AccountID: "ordinary", GroupID: "assign-role"},
				)
				state.Delegations = append(
					state.Delegations,
					PermissionDelegation{GroupID: "role-bound", AccountID: "ordinary"},
				)
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionCreateRolePermissions},
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-15] 有效超管不受普通管理员编辑范围限制",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-bound",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions, PermissionViewAccountPermissions},
				},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-15] 普通管理员缺少编辑权限时拒绝",
			arrange: func(state *PermissionState) PermissionSession {
				permissionTestRemoveMembership(state, "ordinary", "actor-base")
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "role-empty",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialMissingPermission,
		},
		{
			name: "[BR-16/AC-44] 任何有效超管也不能编辑内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "builtin",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name: "[BR-16/AC-44] 任何有效超管也不能禁用内置组",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "builtin",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     false,
					Permissions: permissionTestAll(),
				},
			},
			wantReason: DenialBuiltInRoleProtected,
		},
		{
			name: "[BR-15] 编辑目标组不存在时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationEditRoleGroup,
				TargetRoleGroupID: "missing-group",
				ProposedRoleGroup: PermissionRoleGroup{
					Enabled:     true,
					Permissions: []Permission{PermissionViewRolePermissions},
				},
			},
			wantReason: DenialRoleGroupNotFound,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			state := permissionTestRoleState()
			session := testCase.arrange(&state)
			request := &testCase.request
			before := permissionTestCloneState(state)

			got := AuthorizeMutation(state, session, request)

			permissionTestAssertDecision(
				t,
				got,
				testCase.wantAllowed,
				testCase.wantReason,
				state,
				session,
				request,
			)
			if !reflect.DeepEqual(state, before) {
				t.Errorf("AuthorizeMutation 不应修改输入状态: got %+v；want %+v", state, before)
			}
		})
	}
}

// Test_AuthorizeMutation_Delegates 验证只有有效超管可以维护名单且新增对象受 Q-12 约束。
func Test_AuthorizeMutation_Delegates(t *testing.T) {
	tests := []struct {
		name        string
		arrange     func(*PermissionState) PermissionSession
		request     MutationRequest
		wantAllowed bool
		wantReason  MutationDenial
	}{
		{
			name: "[BR-16] 普通管理员即使具备角色权限也不能维护委派名单",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "ordinary"}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "role-bound",
				DelegateIDs:       []string{},
			},
			wantReason: DenialSuperAdminRequired,
		},
		{
			name: "[BR-08/AC-18] 超管资格暂挂时不能执行仅超管可做的名单维护",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super"}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "role-bound",
				DelegateIDs:       []string{},
			},
			wantReason: DenialSuperAdminRequired,
		},
		{
			name: "[BR-16] 有效超管可清空既有委派名单",
			arrange: func(state *PermissionState) PermissionSession {
				state.Delegations = append(
					state.Delegations,
					PermissionDelegation{GroupID: "role-bound", AccountID: "other"},
				)
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "role-bound",
				DelegateIDs:       []string{},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[BR-16] 超管保留既有对象并移除其他既有对象时可保存名单",
			arrange: func(state *PermissionState) PermissionSession {
				state.Delegations = append(
					state.Delegations,
					PermissionDelegation{GroupID: "role-bound", AccountID: "other"},
					PermissionDelegation{GroupID: "role-bound", AccountID: "disabled-member"},
				)
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "role-bound",
				DelegateIDs:       []string{"other"},
			},
			wantAllowed: true,
			wantReason:  MutationAllowed,
		},
		{
			name: "[Q-12] 超管新增未确认资格的委派对象时整次不默认放行",
			arrange: func(state *PermissionState) PermissionSession {
				state.Delegations = append(
					state.Delegations,
					PermissionDelegation{GroupID: "role-bound", AccountID: "other"},
				)
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "role-bound",
				DelegateIDs:       []string{"other", "new-candidate"},
			},
			wantReason: DenialPendingQ12DelegateEligibility,
		},
		{
			name: "[Q-12] 向原为空的名单新增对象同样不默认授权",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "role-bound",
				DelegateIDs:       []string{"new-candidate"},
			},
			wantReason: DenialPendingQ12DelegateEligibility,
		},
		{
			name: "[BR-16] 维护名单的目标组不存在时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationReplaceRoleDelegates,
				TargetRoleGroupID: "missing-group",
				DelegateIDs:       []string{},
			},
			wantReason: DenialRoleGroupNotFound,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			state := permissionTestRoleState()
			session := testCase.arrange(&state)
			request := &testCase.request
			before := permissionTestCloneState(state)

			got := AuthorizeMutation(state, session, request)

			permissionTestAssertDecision(
				t,
				got,
				testCase.wantAllowed,
				testCase.wantReason,
				state,
				session,
				request,
			)
			if !reflect.DeepEqual(state, before) {
				t.Errorf("AuthorizeMutation 不应修改输入状态: got %+v；want %+v", state, before)
			}
		})
	}
}

// Test_AuthorizeMutation_RequiresActiveActor 验证缺失或非启用操作人及未知变更均被拒绝。
func Test_AuthorizeMutation_RequiresActiveActor(t *testing.T) {
	tests := []struct {
		name       string
		arrange    func(*PermissionState) PermissionSession
		request    MutationRequest
		wantReason MutationDenial
	}{
		{
			name: "[BR-12] 操作人账号不存在时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "missing-actor", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-empty",
			},
			wantReason: DenialActorUnavailable,
		},
		{
			name: "[BR-03] 操作人已被人工禁用时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "disabled-member", HasSuperAdminPrivilege: true}
			},
			request: MutationRequest{
				Kind:              MutationDeleteRoleGroup,
				TargetRoleGroupID: "role-empty",
			},
			wantReason: DenialActorUnavailable,
		},
		{
			name: "[BR-12] 未知变更类型时拒绝",
			arrange: func(*PermissionState) PermissionSession {
				return PermissionSession{AccountID: "super", HasSuperAdminPrivilege: true}
			},
			request:    MutationRequest{Kind: MutationKind("unknown")},
			wantReason: DenialInvalidMutation,
		},
	}

	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			state := permissionTestRoleState()
			session := testCase.arrange(&state)
			request := &testCase.request
			before := permissionTestCloneState(state)

			got := AuthorizeMutation(state, session, request)

			permissionTestAssertDecision(
				t,
				got,
				false,
				testCase.wantReason,
				state,
				session,
				request,
			)
			if !reflect.DeepEqual(state, before) {
				t.Errorf("AuthorizeMutation 不应修改输入状态: got %+v；want %+v", state, before)
			}
		})
	}
}
