// admin_protocol_test.go 通过生成描述符和协议源注释冻结 BFF v1 的字段、枚举、分页、版本根与路由契约。
// 本文件只使用标准库、Protobuf 运行时和同包生成的契约类型，不导入任何项目业务实现。
package pb

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

const (
	adminProtocolProtoPath  = "../proto/admin_protocol.proto"
	adminErrorCodeProtoPath = "../proto/error_code.proto"
)

// 以下断言用的形态模式只检查契约名称是否保持 ProtoJSON 的 snake_case。
var (
	errorValueLinePattern = regexp.MustCompile(`^\s*([A-Z][A-Z0-9_]*)\s*=\s*(-?\d+)\s*;\s*//\s*(.*)$`)
	httpStatusPattern     = regexp.MustCompile(`HTTP (\d{3})`)
	routeLinePattern      = regexp.MustCompile(`(?m)^//\s+(GET|POST|PUT|DELETE)\s+(/bff/v1/\S+)\s+->\s+(Admin[A-Za-z0-9]+Req)\s*$`)
	snakeCasePattern      = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// errorCodeComment 保存错误枚举值的同行公开消息和前一行的 HTTP 映射说明。
type errorCodeComment struct {
	message   string
	preceding string
}

// expectedErrorCode 是 10001–10013 业务错误码的唯一测试登记表，固定编号、HTTP 映射与中文公开消息。
type expectedErrorCode struct {
	scenario   string
	name       string
	number     int32
	httpStatus int
	message    string
}

var expectedErrorCodes = []expectedErrorCode{
	{
		scenario: "[BR-11/AC-23]", name: "TOKEN_EXPIRED", number: 10001, httpStatus: 401,
		message: "访问凭证已过期，请刷新后重试",
	},
	{
		scenario: "[BR-01/AC-31]", name: "INVALID_CREDENTIAL", number: 10002, httpStatus: 401,
		message: "登录凭证无效",
	},
	{
		scenario: "[BR-12/AC-31]", name: "FORBIDDEN", number: 10003, httpStatus: 403,
		message: "无权执行该操作",
	},
	{
		scenario: "[BR-07/AC-16]", name: "QUALIFICATION_UNAVAILABLE", number: 10004, httpStatus: 503,
		message: "账号资格暂时无法核验，请稍后重试",
	},
	{
		scenario: "[BR-17/AC-46]", name: "VERSION_CONFLICT", number: 10005, httpStatus: 409,
		message: "配置版本已变化，请重新读取后重试",
	},
	{
		scenario: "[BR-10/AC-29]", name: "REFRESH_RETRY_REJECTED", number: 10006, httpStatus: 409,
		message: "刷新尝试被拒绝，请重新读取会话状态",
	},
	{
		scenario: "[BR-19/AC-50]", name: "SECURITY_UNAVAILABLE", number: 10007, httpStatus: 503,
		message: "安全状态暂时不可用，请稍后重试",
	},
	{
		scenario: "[BR-22/AC-57]", name: "INVALID_REQUEST", number: 10008, httpStatus: 400,
		message: "请求参数无效",
	},
	{
		scenario: "[BR-03/AC-07]", name: "ACCOUNT_DISABLED", number: 10009, httpStatus: 401,
		message: "账号已被禁用",
	},
	{
		scenario: "[BR-01/AC-05]", name: "LOGIN_DECLARATION_REJECTED", number: 10010, httpStatus: 401,
		message: "登录声明无效或已过期",
	},
	{
		scenario: "[BR-12/AC-31]", name: "RESOURCE_NOT_FOUND", number: 10011, httpStatus: 404,
		message: "请求的资源不存在",
	},
	{
		scenario: "[BR-20/AC-32]", name: "INTERNAL", number: 10012, httpStatus: 500,
		message: "服务内部错误",
	},
	{
		scenario: "[BR-10/AC-30]", name: "REFRESH_REUSED", number: 10013, httpStatus: 401,
		message: "刷新凭证已被重复使用，请重新登录",
	},
}

// expectedRoute 描述 design §2.4 冻结的一条 Method、路由与 Req 映射。
type expectedRoute struct {
	scenario string
	method   string
	path     string
	req      string
}

var expectedRoutes = []expectedRoute{
	{"[BR-01/AC-31]", "POST", "/bff/v1/login", "AdminLoginReq"},
	{"[BR-10/AC-32]", "POST", "/bff/v1/refresh", "AdminRefreshReq"},
	{"[BR-09/AC-31]", "POST", "/bff/v1/logout", "AdminLogoutReq"},
	{"[BR-02/AC-31]", "GET", "/bff/v1/me", "AdminProfileReq"},
	{"[BR-12/AC-31]", "GET", "/bff/v1/me/permissions", "AdminEffectivePermissionsReq"},
	{"[BR-12/AC-31]", "GET", "/bff/v1/accounts", "AdminListAccountsReq"},
	{"[BR-12/AC-31]", "GET", "/bff/v1/accounts/{account_id}", "AdminGetAccountReq"},
	{"[BR-17/AC-46]", "GET", "/bff/v1/accounts/{account_id}/bindings", "AdminGetAccountBindingsReq"},
	{"[BR-13/AC-46]", "PUT", "/bff/v1/accounts/{account_id}/bindings", "AdminReplaceAccountBindingsReq"},
	{"[BR-03/AC-31]", "POST", "/bff/v1/accounts/{account_id}/enabled", "AdminSetAccountEnabledReq"},
	{"[BR-12/AC-31]", "GET", "/bff/v1/role-groups", "AdminListRoleGroupsReq"},
	{"[BR-14/AC-31]", "POST", "/bff/v1/role-groups", "AdminCreateRoleGroupReq"},
	{"[BR-15/AC-31]", "GET", "/bff/v1/role-groups/{group_id}", "AdminGetRoleGroupReq"},
	{"[BR-15/AC-31]", "PUT", "/bff/v1/role-groups/{group_id}", "AdminUpdateRoleGroupReq"},
	{"[BR-16/AC-31]", "DELETE", "/bff/v1/role-groups/{group_id}", "AdminDeleteRoleGroupReq"},
	{"[BR-15/AC-31]", "POST", "/bff/v1/role-groups/{group_id}/enabled", "AdminSetRoleGroupEnabledReq"},
	{"[BR-14/AC-31]", "POST", "/bff/v1/role-groups/{group_id}/copy", "AdminCopyRoleGroupReq"},
	{"[BR-15/AC-46]", "PUT", "/bff/v1/role-groups/{group_id}/permissions", "AdminReplaceRoleGroupPermissionsReq"},
	{"[BR-16/AC-46]", "PUT", "/bff/v1/role-groups/{group_id}/delegates", "AdminReplaceRoleGroupDelegatesReq"},
	{"[BR-18/AC-31]", "GET", "/bff/v1/audits", "AdminListAuditsReq"},
}

// fieldSpec 描述一个消息字段的契约；编号由声明位置推导，要求字段连续从 1 编号。
type fieldSpec struct {
	name    string
	kind    protoreflect.Kind
	list    bool
	message string
}

func specString(name string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.StringKind}
}

func specRepeatedString(name string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.StringKind, list: true}
}

func specInt32(name string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.Int32Kind}
}

func specInt64(name string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.Int64Kind}
}

func specUint64(name string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.Uint64Kind}
}

func specBool(name string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.BoolKind}
}

func specMessage(name, fullName string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.MessageKind, message: fullName}
}

func specRepeatedMessage(name, fullName string) fieldSpec {
	return fieldSpec{name: name, kind: protoreflect.MessageKind, list: true, message: fullName}
}

// specResponse 为业务 Rsp 前插固定的 code=1、msg=2 信封字段，保证 rspgen 能识别全部响应。
func specResponse(business ...fieldSpec) []fieldSpec {
	fields := make([]fieldSpec, 0, len(business)+2)
	fields = append(fields,
		fieldSpec{name: "code", kind: protoreflect.Int32Kind},
		fieldSpec{name: "msg", kind: protoreflect.StringKind},
	)
	fields = append(fields, business...)
	return fields
}

// protocolMessageSpec 绑定一条消息、其关联场景标签和完整字段顺序。
type protocolMessageSpec struct {
	name     string
	scenario string
	fields   []fieldSpec
}

var protocolMessageSchemas = []protocolMessageSpec{
	{
		name: "AdminLoginReq", scenario: "[BR-01/AC-31]",
		fields: []fieldSpec{
			specString("tenant_key"),
			specString("union_id"),
			specString("login_result_id"),
			specInt64("authenticated_at"),
		},
	},
	{
		name: "AdminLoginRsp", scenario: "[BR-01/AC-31]",
		fields: specResponse(
			specString("access_token"),
			specString("refresh_token"),
			specString("session_id"),
			specInt64("access_token_expires_at"),
			specInt64("last_qualified_activity_at"),
			specInt64("absolute_expires_at"),
		),
	},
	{
		name: "AdminRefreshReq", scenario: "[BR-10/AC-32]",
		fields: []fieldSpec{
			specString("refresh_token"),
			specString("refresh_attempt_id"),
		},
	},
	{
		name: "AdminRefreshRsp", scenario: "[BR-10/AC-32]",
		fields: specResponse(
			specString("access_token"),
			specString("refresh_token"),
			specString("session_id"),
			specString("refresh_attempt_id"),
			specInt64("access_token_expires_at"),
			specInt64("last_qualified_activity_at"),
			specInt64("absolute_expires_at"),
		),
	},
	{
		name: "AdminLogoutReq", scenario: "[BR-09/AC-31]",
		fields: []fieldSpec{},
	},
	{
		name: "AdminLogoutRsp", scenario: "[BR-09/AC-31]",
		fields: specResponse(),
	},
	{
		name: "AdminProfileReq", scenario: "[BR-02/AC-31]",
		fields: []fieldSpec{},
	},
	{
		name: "AdminProfileRsp", scenario: "[BR-02/AC-31]",
		fields: specResponse(
			specString("account_id"),
			specString("union_id"),
			specString("name"),
			specString("avatar_url"),
			specString("department"),
			specString("job_title"),
		),
	},
	{
		name: "AdminEffectivePermissionsReq", scenario: "[BR-12/AC-31]",
		fields: []fieldSpec{},
	},
	{
		name: "AdminEffectivePermissionsRsp", scenario: "[BR-12/AC-31]",
		fields: specResponse(
			specRepeatedString("permissions"),
		),
	},
	{
		name: "AdminListAccountsReq", scenario: "[BR-12/AC-31]",
		fields: []fieldSpec{
			specInt32("page"),
			specInt32("page_size"),
		},
	},
	{
		name: "AdminAccount", scenario: "[BR-02/AC-31]",
		fields: []fieldSpec{
			specString("account_id"),
			specString("union_id"),
			specString("name"),
			specString("avatar_url"),
			specString("department"),
			specString("job_title"),
			specBool("manually_disabled"),
			specBool("super_admin"),
			specUint64("binding_version"),
			specInt64("last_verified_at"),
			specInt64("created_at"),
			specInt64("updated_at"),
		},
	},
	{
		name: "AdminListAccountsRsp", scenario: "[BR-12/AC-31]",
		fields: specResponse(
			specRepeatedMessage("items", "admin.AdminAccount"),
			specInt64("total"),
			specInt32("page"),
			specInt32("page_size"),
		),
	},
	{
		name: "AdminGetAccountReq", scenario: "[BR-12/AC-31]",
		fields: []fieldSpec{
			specString("account_id"),
		},
	},
	{
		name: "AdminGetAccountRsp", scenario: "[BR-12/AC-31]",
		fields: specResponse(
			specMessage("account", "admin.AdminAccount"),
		),
	},
	{
		name: "AdminGetAccountBindingsReq", scenario: "[BR-17/AC-46]",
		fields: []fieldSpec{
			specString("account_id"),
		},
	},
	{
		name: "AdminGetAccountBindingsRsp", scenario: "[BR-17/AC-46]",
		fields: specResponse(
			specUint64("binding_version"),
			specRepeatedString("group_ids"),
		),
	},
	{
		name: "AdminReplaceAccountBindingsReq", scenario: "[BR-17/AC-46]",
		fields: []fieldSpec{
			specString("account_id"),
			specUint64("binding_version"),
			specRepeatedString("add_group_ids"),
			specRepeatedString("remove_group_ids"),
		},
	},
	{
		name: "AdminReplaceAccountBindingsRsp", scenario: "[BR-17/AC-46]",
		fields: specResponse(
			specUint64("binding_version"),
		),
	},
	{
		name: "AdminSetAccountEnabledReq", scenario: "[BR-03/AC-31]",
		fields: []fieldSpec{
			specString("account_id"),
			specBool("enabled"),
		},
	},
	{
		name: "AdminSetAccountEnabledRsp", scenario: "[BR-03/AC-31]",
		fields: specResponse(),
	},
	{
		name: "AdminListRoleGroupsReq", scenario: "[BR-12/AC-31]",
		fields: []fieldSpec{
			specInt32("page"),
			specInt32("page_size"),
		},
	},
	{
		name: "AdminRoleGroupSummary", scenario: "[BR-15/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
			specString("name"),
			specBool("built_in"),
			specBool("enabled"),
			specUint64("permission_version"),
			specUint64("delegation_version"),
			specInt64("created_at"),
			specInt64("updated_at"),
		},
	},
	{
		name: "AdminListRoleGroupsRsp", scenario: "[BR-12/AC-31]",
		fields: specResponse(
			specRepeatedMessage("items", "admin.AdminRoleGroupSummary"),
			specInt64("total"),
			specInt32("page"),
			specInt32("page_size"),
		),
	},
	{
		name: "AdminGetRoleGroupReq", scenario: "[BR-15/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
		},
	},
	{
		name: "AdminRoleGroupDetail", scenario: "[BR-15/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
			specString("name"),
			specBool("built_in"),
			specBool("enabled"),
			specUint64("permission_version"),
			specUint64("delegation_version"),
			specRepeatedString("permission_ids"),
			specRepeatedString("member_account_ids"),
			specRepeatedString("delegate_account_ids"),
			specInt64("created_at"),
			specInt64("updated_at"),
		},
	},
	{
		name: "AdminGetRoleGroupRsp", scenario: "[BR-15/AC-31]",
		fields: specResponse(
			specMessage("group", "admin.AdminRoleGroupDetail"),
		),
	},
	{
		name: "AdminCreateRoleGroupReq", scenario: "[BR-14/AC-31]",
		fields: []fieldSpec{
			specString("name"),
			specRepeatedString("permission_ids"),
			specBool("enabled"),
		},
	},
	{
		name: "AdminCreateRoleGroupRsp", scenario: "[BR-14/AC-31]",
		fields: specResponse(
			specString("group_id"),
		),
	},
	{
		name: "AdminUpdateRoleGroupReq", scenario: "[BR-15/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
			specString("name"),
		},
	},
	{
		name: "AdminUpdateRoleGroupRsp", scenario: "[BR-15/AC-31]",
		fields: specResponse(),
	},
	{
		name: "AdminDeleteRoleGroupReq", scenario: "[BR-16/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
		},
	},
	{
		name: "AdminDeleteRoleGroupRsp", scenario: "[BR-16/AC-31]",
		fields: specResponse(),
	},
	{
		name: "AdminSetRoleGroupEnabledReq", scenario: "[BR-15/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
			specBool("enabled"),
		},
	},
	{
		name: "AdminSetRoleGroupEnabledRsp", scenario: "[BR-15/AC-31]",
		fields: specResponse(),
	},
	{
		name: "AdminCopyRoleGroupReq", scenario: "[BR-14/AC-31]",
		fields: []fieldSpec{
			specString("group_id"),
			specString("name"),
			specBool("enabled"),
		},
	},
	{
		name: "AdminCopyRoleGroupRsp", scenario: "[BR-14/AC-31]",
		fields: specResponse(
			specString("group_id"),
		),
	},
	{
		name: "AdminReplaceRoleGroupPermissionsReq", scenario: "[BR-15/AC-46]",
		fields: []fieldSpec{
			specString("group_id"),
			specUint64("permission_version"),
			specRepeatedString("permission_ids"),
		},
	},
	{
		name: "AdminReplaceRoleGroupPermissionsRsp", scenario: "[BR-15/AC-46]",
		fields: specResponse(
			specUint64("permission_version"),
		),
	},
	{
		name: "AdminReplaceRoleGroupDelegatesReq", scenario: "[BR-16/AC-46]",
		fields: []fieldSpec{
			specString("group_id"),
			specUint64("delegation_version"),
			specRepeatedString("delegate_account_ids"),
		},
	},
	{
		name: "AdminReplaceRoleGroupDelegatesRsp", scenario: "[BR-16/AC-46]",
		fields: specResponse(
			specUint64("delegation_version"),
		),
	},
	{
		name: "AdminListAuditsReq", scenario: "[BR-18/AC-31]",
		fields: []fieldSpec{
			specInt32("page"),
			specInt32("page_size"),
		},
	},
	{
		name: "AdminAudit", scenario: "[BR-18/AC-31]",
		fields: []fieldSpec{
			specString("audit_id"),
			specString("source"),
			specString("actor_type"),
			specString("actor_id"),
			specString("action"),
			specString("target_type"),
			specString("target_id"),
			specString("before_snapshot"),
			specString("after_snapshot"),
			specInt64("occurred_at"),
			specString("trace_id"),
		},
	},
	{
		name: "AdminListAuditsRsp", scenario: "[BR-18/AC-31]",
		fields: specResponse(
			specRepeatedMessage("items", "admin.AdminAudit"),
			specInt64("total"),
			specInt32("page"),
			specInt32("page_size"),
		),
	},
}

// readProtocolSource 读取相对于测试包目录的协议源并归一化换行，便于逐行核对注释契约。
func readProtocolSource(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读取协议源 %q 失败: got error %v; want readable source", path, err)
	}
	return strings.ReplaceAll(string(content), "\r\n", "\n")
}

// adminProtocolFile 从全局注册表查找本文件生成的文件描述符。
func adminProtocolFile(t *testing.T) protoreflect.FileDescriptor {
	t.Helper()
	for _, path := range []string{"admin_protocol.proto", "protobuf/proto/admin_protocol.proto"} {
		file, err := protoregistry.GlobalFiles.FindFileByPath(path)
		if err == nil {
			return file
		}
	}
	t.Fatalf("查找 admin_protocol.proto 文件描述符失败；got 未注册; want protobuf/pb 已注册 admin_protocol.proto")
	return nil
}

// adminErrorCodeEnum 从全局注册表查找 admin.ErrorCode 枚举描述符。
func adminErrorCodeEnum(t *testing.T) protoreflect.EnumDescriptor {
	t.Helper()
	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName("admin.ErrorCode")
	if err != nil {
		t.Fatalf("查找 admin.ErrorCode 枚举描述符失败: got error %v; want enum", err)
	}
	enum, ok := descriptor.(protoreflect.EnumDescriptor)
	if !ok {
		t.Fatalf("查找 admin.ErrorCode 枚举描述符失败: got %T; want protoreflect.EnumDescriptor", descriptor)
	}
	return enum
}

// parseErrorCodeComments 解析 error_code.proto 中每个枚举值同一行的公开消息和紧邻上一行的 HTTP 说明。
func parseErrorCodeComments(t *testing.T, source string) map[string]errorCodeComment {
	t.Helper()
	comments := make(map[string]errorCodeComment)
	lines := strings.Split(source, "\n")
	for index, line := range lines {
		match := errorValueLinePattern.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		name := match[1]
		if _, duplicate := comments[name]; duplicate {
			t.Errorf("error_code.proto 重复定义枚举值 %s；got 重复行; want 每码仅一行", name)
			continue
		}
		preceding := ""
		if index > 0 {
			previous := strings.TrimSpace(lines[index-1])
			if strings.HasPrefix(previous, "//") {
				preceding = strings.TrimSpace(strings.TrimPrefix(previous, "//"))
			}
		}
		comments[name] = errorCodeComment{
			message:   strings.TrimSpace(match[3]),
			preceding: preceding,
		}
	}
	return comments
}

// Test_AdminProtocol_ErrorCodes 冻结业务错误码的编号、分段、零值含义、HTTP 映射和中文公开消息。
func Test_AdminProtocol_ErrorCodes(t *testing.T) {
	t.Run("[BR-20/AC-31] 业务段只登记零值占位与 10001–10013", func(t *testing.T) {
		enum := adminErrorCodeEnum(t)
		want := map[string]int32{"UNSPECIFIED": 0}
		for _, code := range expectedErrorCodes {
			want[code.name] = code.number
		}
		if got := enum.Values().Len(); got != len(want) {
			t.Errorf("admin.ErrorCode 值数量: got %d; want %d", got, len(want))
		}
		seen := make(map[string]bool, len(want))
		for index := 0; index < enum.Values().Len(); index++ {
			value := enum.Values().Get(index)
			name := string(value.Name())
			number := int32(value.Number())
			if number < 0 {
				t.Errorf("admin.ErrorCode.%s 使用负值: got %d; want 非负（框架段由 packet 登记）", name, number)
			}
			if number > 0 && number < 10001 {
				t.Errorf("admin.ErrorCode.%s 落入框架保留段: got %d; want 0 或 >=10001", name, number)
			}
			wantNumber, ok := want[name]
			if !ok {
				t.Errorf("admin.ErrorCode.%s 未在测试登记表: got number %d; want 已登记业务码", name, number)
				continue
			}
			if number != wantNumber {
				t.Errorf("admin.ErrorCode.%s 编号: got %d; want %d", name, number, wantNumber)
			}
			if seen[name] {
				t.Errorf("admin.ErrorCode.%s 重复出现: got duplicate; want 唯一名称", name)
			}
			seen[name] = true
		}
		for name, number := range want {
			if !seen[name] {
				t.Errorf("admin.ErrorCode 缺少 %s=%d: got 未找到; want 已登记", name, number)
			}
		}
		zero := enum.Values().ByNumber(0)
		if zero == nil || zero.Name() != "UNSPECIFIED" {
			t.Errorf("admin.ErrorCode 零值: got %v; want UNSPECIFIED（仅占位，不是业务错误码）", zero)
		}
		comments := parseErrorCodeComments(t, readProtocolSource(t, adminErrorCodeProtoPath))
		zeroComment, ok := comments["UNSPECIFIED"]
		if !ok || !strings.Contains(zeroComment.message, "不是业务错误码") {
			t.Errorf("UNSPECIFIED 同行注释: got %q; want 说明其不是业务错误码", zeroComment.message)
		}
	})

	for _, code := range expectedErrorCodes {
		code := code
		t.Run(fmt.Sprintf("%s %s 编号、HTTP 与公开消息", code.scenario, code.name), func(t *testing.T) {
			enum := adminErrorCodeEnum(t)
			value := enum.Values().ByName(protoreflect.Name(code.name))
			if value == nil {
				t.Fatalf("admin.ErrorCode.%s: got 未找到; want number %d", code.name, code.number)
			}
			if got := int32(value.Number()); got != code.number {
				t.Errorf("admin.ErrorCode.%s 编号: got %d; want %d", code.name, got, code.number)
			}
			comments := parseErrorCodeComments(t, readProtocolSource(t, adminErrorCodeProtoPath))
			comment, ok := comments[code.name]
			if !ok {
				t.Fatalf("error_code.proto 缺少 %s 的同文件同行注释: got 未找到; want %q", code.name, code.message)
			}
			if comment.message != code.message {
				t.Errorf("error_code.proto %s 同行公开消息: got %q; want %q", code.name, comment.message, code.message)
			}
			match := httpStatusPattern.FindStringSubmatch(comment.preceding)
			if len(match) != 2 {
				t.Errorf("error_code.proto %s 前一行 HTTP 映射: got %q; want 含 HTTP %d", code.name, comment.preceding, code.httpStatus)
				return
			}
			gotHTTP, err := strconv.Atoi(match[1])
			if err != nil || gotHTTP != code.httpStatus {
				t.Errorf("error_code.proto %s HTTP 映射: got %q; want HTTP %d", code.name, comment.preceding, code.httpStatus)
			}
		})
	}
}

// Test_AdminProtocol_Routes 冻结 BFF v1 的路由表，并证明所有 Req 与唯一路由对应且不存在组侧成员写入口。
func Test_AdminProtocol_Routes(t *testing.T) {
	source := readProtocolSource(t, adminProtocolProtoPath)
	matches := routeLinePattern.FindAllStringSubmatch(source, -1)
	actual := make(map[string]string, len(matches))
	for _, match := range matches {
		method, path, req := match[1], match[2], match[3]
		key := method + " " + path
		if previous, duplicate := actual[key]; duplicate {
			t.Errorf("admin_protocol.proto 路由 %s 重复: got %s 与 %s; want 唯一 Req", key, previous, req)
			continue
		}
		actual[key] = req
	}
	want := make(map[string]string, len(expectedRoutes))
	for _, route := range expectedRoutes {
		want[route.method+" "+route.path] = route.req
	}
	for _, route := range expectedRoutes {
		route := route
		t.Run(fmt.Sprintf("%s %s %s", route.scenario, route.method, route.path), func(t *testing.T) {
			key := route.method + " " + route.path
			got, ok := actual[key]
			if !ok {
				t.Errorf("路由 %s: got 缺失; want -> %s", key, route.req)
				return
			}
			if got != route.req {
				t.Errorf("路由 %s 的 Req: got %s; want %s", key, got, route.req)
			}
		})
	}
	t.Run("[BR-17/AC-46] 路由集合严格一致且无组侧成员写入入口", func(t *testing.T) {
		if len(actual) != len(want) {
			t.Errorf("BFF v1 路由数量: got %d; want %d", len(actual), len(want))
		}
		for key, req := range actual {
			if wantReq, ok := want[key]; !ok {
				t.Errorf("BFF v1 多余路由: got %s -> %s; want 仅 design §2.4 路由表", key, req)
			} else if wantReq != req {
				t.Errorf("BFF v1 路由 %s 的 Req: got %s; want %s", key, req, wantReq)
			}
			// 委派名单不是组成员；成员关系的唯一整份写入口是账号绑定路径，不得出现组侧成员路径。
			if strings.Contains(strings.ToLower(key), "member") {
				t.Errorf("BFF v1 出现组侧成员写入口: got %s; want 仅账号绑定 /accounts/{account_id}/bindings", key)
			}
		}
		reqNames := make(map[string]bool)
		for _, schema := range protocolMessageSchemas {
			if strings.HasSuffix(schema.name, "Req") {
				reqNames[schema.name] = true
			}
		}
		routedReqs := make(map[string]bool)
		for _, req := range actual {
			if routedReqs[req] {
				t.Errorf("Req %s 被多条路由映射: got 重复; want 一条路由", req)
			}
			routedReqs[req] = true
			if !reqNames[req] {
				t.Errorf("路由目标 %s 未登记协议 Req 字段契约: got 未登记; want 至少一条 Admin*Req 消息", req)
			}
		}
		for name := range reqNames {
			if !routedReqs[name] {
				t.Errorf("协议 Req %s 缺少 BFF v1 路由: got 无路由; want 唯一 Method + 路径", name)
			}
		}
	})
}

// Test_AdminProtocol_MessageSchemas 逐消息比对字段名、顺序编号、标量/列表类型和嵌套消息类型。
func Test_AdminProtocol_MessageSchemas(t *testing.T) {
	for _, schema := range protocolMessageSchemas {
		schema := schema
		t.Run(fmt.Sprintf("%s %s 字段类型与连续编号", schema.scenario, schema.name), func(t *testing.T) {
			file := adminProtocolFile(t)
			message := file.Messages().ByName(protoreflect.Name(schema.name))
			if message == nil {
				t.Fatalf("admin_protocol.proto 缺少消息 %s: got nil; want %d 个字段", schema.name, len(schema.fields))
			}
			if got := message.Fields().Len(); got != len(schema.fields) {
				t.Errorf("%s 字段数量: got %d; want %d", schema.name, got, len(schema.fields))
			}
			for index, wanted := range schema.fields {
				number := protoreflect.FieldNumber(index + 1)
				field := message.Fields().ByNumber(number)
				if field == nil {
					t.Errorf("%s 字段 #%d: got 缺失; want name=%q kind=%s list=%t", schema.name, number, wanted.name, wanted.kind, wanted.list)
					continue
				}
				if got := string(field.Name()); got != wanted.name {
					t.Errorf("%s 字段 #%d 名称: got %q; want %q", schema.name, number, got, wanted.name)
				}
				if got := field.Kind(); got != wanted.kind {
					t.Errorf("%s.%s 类型: got %s; want %s", schema.name, wanted.name, got, wanted.kind)
				}
				if got := field.IsList(); got != wanted.list {
					t.Errorf("%s.%s 是否列表: got %t; want %t", schema.name, wanted.name, got, wanted.list)
				}
				if wanted.kind == protoreflect.MessageKind {
					if field.Message() == nil {
						t.Errorf("%s.%s 消息类型: got nil; want %s", schema.name, wanted.name, wanted.message)
					} else if got := string(field.Message().FullName()); got != wanted.message {
						t.Errorf("%s.%s 消息类型: got %s; want %s", schema.name, wanted.name, got, wanted.message)
					}
				}
				if !snakeCasePattern.MatchString(wanted.name) {
					t.Errorf("%s.%s 字段名不是 snake_case: got %q; want ^[a-z][a-z0-9_]*$", schema.name, wanted.name, wanted.name)
				}
			}
			response := strings.HasSuffix(schema.name, "Rsp")
			if response {
				if len(schema.fields) < 2 ||
					schema.fields[0].name != "code" || schema.fields[0].kind != protoreflect.Int32Kind || schema.fields[0].list ||
					schema.fields[1].name != "msg" || schema.fields[1].kind != protoreflect.StringKind || schema.fields[1].list {
					t.Errorf("%s 响应信封: got %v; want code=1 int32、msg=2 string，业务字段从 #3 开始", schema.name, schema.fields)
				}
			} else {
				codeField := message.Fields().ByName("code")
				msgField := message.Fields().ByName("msg")
				if codeField != nil || msgField != nil {
					t.Errorf("%s 非响应消息不应携带响应信封字段: got code=%v msg=%v; want nil", schema.name, codeField, msgField)
				}
			}
		})
	}

	t.Run("[BR-20/AC-31] admin_protocol.proto 消息集合无缺失无多余且不携带枚举", func(t *testing.T) {
		file := adminProtocolFile(t)
		if got := file.Messages().Len(); got != len(protocolMessageSchemas) {
			t.Errorf("admin_protocol.proto 消息数量: got %d; want %d", got, len(protocolMessageSchemas))
		}
		want := make(map[string]bool, len(protocolMessageSchemas))
		for _, schema := range protocolMessageSchemas {
			want[schema.name] = true
		}
		for index := 0; index < file.Messages().Len(); index++ {
			name := string(file.Messages().Get(index).Name())
			if !want[name] {
				t.Errorf("admin_protocol.proto 存在未登记消息 %s: got 未登记; want 测试契约登记", name)
			}
		}
		if got := file.Enums().Len(); got != 0 {
			t.Errorf("admin_protocol.proto 枚举数量: got %d; want 0（业务错误枚举在 error_code.proto）", got)
		}
	})
}

// Test_AdminProtocol_ResponseAdapter 验证 rspgen 为全部且仅为 Rsp 追加 SetErrorRsp，并冻结成功/失败信封输出。
func Test_AdminProtocol_ResponseAdapter(t *testing.T) {
	type settableResponse interface {
		proto.Message
		SetErrorRsp(code int32, msg string)
		GetCode() int32
		GetMsg() string
	}
	responses := []struct {
		name string
		rsp  settableResponse
	}{
		{"AdminLoginRsp", &AdminLoginRsp{}},
		{"AdminRefreshRsp", &AdminRefreshRsp{}},
		{"AdminLogoutRsp", &AdminLogoutRsp{}},
		{"AdminProfileRsp", &AdminProfileRsp{}},
		{"AdminEffectivePermissionsRsp", &AdminEffectivePermissionsRsp{}},
		{"AdminListAccountsRsp", &AdminListAccountsRsp{}},
		{"AdminGetAccountRsp", &AdminGetAccountRsp{}},
		{"AdminGetAccountBindingsRsp", &AdminGetAccountBindingsRsp{}},
		{"AdminReplaceAccountBindingsRsp", &AdminReplaceAccountBindingsRsp{}},
		{"AdminSetAccountEnabledRsp", &AdminSetAccountEnabledRsp{}},
		{"AdminListRoleGroupsRsp", &AdminListRoleGroupsRsp{}},
		{"AdminGetRoleGroupRsp", &AdminGetRoleGroupRsp{}},
		{"AdminCreateRoleGroupRsp", &AdminCreateRoleGroupRsp{}},
		{"AdminUpdateRoleGroupRsp", &AdminUpdateRoleGroupRsp{}},
		{"AdminDeleteRoleGroupRsp", &AdminDeleteRoleGroupRsp{}},
		{"AdminSetRoleGroupEnabledRsp", &AdminSetRoleGroupEnabledRsp{}},
		{"AdminCopyRoleGroupRsp", &AdminCopyRoleGroupRsp{}},
		{"AdminReplaceRoleGroupPermissionsRsp", &AdminReplaceRoleGroupPermissionsRsp{}},
		{"AdminReplaceRoleGroupDelegatesRsp", &AdminReplaceRoleGroupDelegatesRsp{}},
		{"AdminListAuditsRsp", &AdminListAuditsRsp{}},
	}

	t.Run("[BR-20/AC-31] 全部 Rsp 都具备生成的 SetErrorRsp", func(t *testing.T) {
		want := 0
		for _, schema := range protocolMessageSchemas {
			if strings.HasSuffix(schema.name, "Rsp") {
				want++
			}
		}
		if got := len(responses); got != want {
			t.Errorf("测试中的 Rsp 列表数量: got %d; want %d（每条 Rsp 必须验证）", got, want)
		}
		names := make(map[string]bool, len(responses))
		for _, item := range responses {
			if names[item.name] {
				t.Errorf("Rsp %s 重复登记: got duplicate; want 唯一", item.name)
			}
			names[item.name] = true
		}
		for _, schema := range protocolMessageSchemas {
			if strings.HasSuffix(schema.name, "Rsp") && !names[schema.name] {
				t.Errorf("Rsp %s 未验证 SetErrorRsp: got 缺失; want 纳入响应列表", schema.name)
			}
		}
	})

	for _, item := range responses {
		item := item
		t.Run(fmt.Sprintf("[BR-11/AC-31] %s 错误信封写入和成功零值省略", item.name), func(t *testing.T) {
			const (
				publicCode = int32(10001)
				publicMsg  = "访问凭证已过期，请刷新后重试"
			)
			item.rsp.SetErrorRsp(publicCode, publicMsg)
			if got := item.rsp.GetCode(); got != publicCode {
				t.Errorf("%s.SetErrorRsp code: got %d; want %d", item.name, got, publicCode)
			}
			if got := item.rsp.GetMsg(); got != publicMsg {
				t.Errorf("%s.SetErrorRsp msg: got %q; want %q", item.name, got, publicMsg)
			}
			encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(item.rsp)
			if err != nil {
				t.Fatalf("%s 失败信封 ProtoJSON 序列化: got error %v; want JSON", item.name, err)
			}
			var got map[string]any
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatalf("%s 失败信封 JSON 解码: got %q error %v; want JSON object", item.name, encoded, err)
			}
			if got["code"] != float64(publicCode) {
				t.Errorf("%s 失败信封 code 字段: got %v; want %d（失败时必须显式输出非零 code）", item.name, got["code"], publicCode)
			}
			if got["msg"] != publicMsg {
				t.Errorf("%s 失败信封 msg 字段: got %v; want %q（非空兼容消息必须显式输出）", item.name, got["msg"], publicMsg)
			}

			item.rsp.SetErrorRsp(0, "")
			if got := item.rsp.GetCode(); got != 0 {
				t.Errorf("%s 复位 code: got %d; want 0", item.name, got)
			}
			if got := item.rsp.GetMsg(); got != "" {
				t.Errorf("%s 复位 msg: got %q; want 空串", item.name, got)
			}
			encoded, err = protojson.MarshalOptions{UseProtoNames: true}.Marshal(item.rsp)
			if err != nil {
				t.Fatalf("%s 成功响应 ProtoJSON 序列化: got error %v; want JSON", item.name, err)
			}
			var success map[string]any
			if err := json.Unmarshal(encoded, &success); err != nil {
				t.Fatalf("%s 成功响应 JSON 解码: got %q error %v; want JSON object", item.name, encoded, err)
			}
			if got := len(success); got != 0 {
				t.Errorf("%s 成功响应的零值 code/msg 应可省略: got %q; want {}", item.name, encoded)
			}
		})
	}
}

// lookupSchemaField 按消息名和字段名读取描述符字段，供版本根专项断言使用。
func lookupSchemaField(t *testing.T, messageName, fieldName string) protoreflect.FieldDescriptor {
	t.Helper()
	file := adminProtocolFile(t)
	message := file.Messages().ByName(protoreflect.Name(messageName))
	if message == nil {
		t.Fatalf("admin_protocol.proto 缺少消息 %s: got nil; want message", messageName)
	}
	field := message.Fields().ByName(protoreflect.Name(fieldName))
	if field == nil {
		t.Fatalf("%s 缺少字段 %s: got nil; want field", messageName, fieldName)
	}
	return field
}

// Test_AdminProtocol_VersionRoots 冻结三类整份配置的版本根，并确认协议不携带会话代次。
func Test_AdminProtocol_VersionRoots(t *testing.T) {
	t.Run("[BR-17/AC-46] 账号绑定版本按账号根携带", func(t *testing.T) {
		for _, item := range []struct {
			message string
			field   string
		}{
			{"AdminAccount", "binding_version"},
			{"AdminGetAccountBindingsRsp", "binding_version"},
			{"AdminReplaceAccountBindingsReq", "binding_version"},
			{"AdminReplaceAccountBindingsRsp", "binding_version"},
		} {
			field := lookupSchemaField(t, item.message, item.field)
			if got := field.Kind(); got != protoreflect.Uint64Kind {
				t.Errorf("%s.%s 类型: got %s; want uint64 版本根", item.message, item.field, got)
			}
		}
	})
	t.Run("[BR-17/AC-46] 组权限项版本按组根携带", func(t *testing.T) {
		for _, item := range []struct {
			message string
			field   string
		}{
			{"AdminRoleGroupSummary", "permission_version"},
			{"AdminRoleGroupDetail", "permission_version"},
			{"AdminReplaceRoleGroupPermissionsReq", "permission_version"},
			{"AdminReplaceRoleGroupPermissionsRsp", "permission_version"},
		} {
			field := lookupSchemaField(t, item.message, item.field)
			if got := field.Kind(); got != protoreflect.Uint64Kind {
				t.Errorf("%s.%s 类型: got %s; want uint64 版本根", item.message, item.field, got)
			}
		}
	})
	t.Run("[BR-17/AC-46] 组委派名单版本按组根携带", func(t *testing.T) {
		for _, item := range []struct {
			message string
			field   string
		}{
			{"AdminRoleGroupSummary", "delegation_version"},
			{"AdminRoleGroupDetail", "delegation_version"},
			{"AdminReplaceRoleGroupDelegatesReq", "delegation_version"},
			{"AdminReplaceRoleGroupDelegatesRsp", "delegation_version"},
		} {
			field := lookupSchemaField(t, item.message, item.field)
			if got := field.Kind(); got != protoreflect.Uint64Kind {
				t.Errorf("%s.%s 类型: got %s; want uint64 版本根", item.message, item.field, got)
			}
		}
	})
	t.Run("[BR-17/AC-46] 管理协议不复用会话或账号代次字段", func(t *testing.T) {
		file := adminProtocolFile(t)
		for index := 0; index < file.Messages().Len(); index++ {
			message := file.Messages().Get(index)
			for fieldIndex := 0; fieldIndex < message.Fields().Len(); fieldIndex++ {
				name := string(message.Fields().Get(fieldIndex).Name())
				if strings.Contains(name, "generation") {
					t.Errorf("%s.%s 不应出现在管理协议中: got %q; want 仅使用三类配置版本根", message.Name(), name, name)
				}
			}
		}
	})
}

// Test_AdminProtocol_Pagination 冻结分页字段形状、默认值和越界语义的源注释。
func Test_AdminProtocol_Pagination(t *testing.T) {
	listPairs := []struct {
		req  string
		rsp  string
		item string
	}{
		{"AdminListAccountsReq", "AdminListAccountsRsp", "admin.AdminAccount"},
		{"AdminListRoleGroupsReq", "AdminListRoleGroupsRsp", "admin.AdminRoleGroupSummary"},
		{"AdminListAuditsReq", "AdminListAuditsRsp", "admin.AdminAudit"},
	}
	for _, pair := range listPairs {
		pair := pair
		t.Run(fmt.Sprintf("[BR-12/AC-31] %s 分页契约", pair.req), func(t *testing.T) {
			for _, want := range []struct {
				message string
				field   string
				number  protoreflect.FieldNumber
				kind    protoreflect.Kind
				list    bool
			}{
				{pair.req, "page", 1, protoreflect.Int32Kind, false},
				{pair.req, "page_size", 2, protoreflect.Int32Kind, false},
				{pair.rsp, "items", 3, protoreflect.MessageKind, true},
				{pair.rsp, "total", 4, protoreflect.Int64Kind, false},
				{pair.rsp, "page", 5, protoreflect.Int32Kind, false},
				{pair.rsp, "page_size", 6, protoreflect.Int32Kind, false},
			} {
				field := lookupSchemaField(t, want.message, want.field)
				if field.Number() != want.number || field.Kind() != want.kind || field.IsList() != want.list {
					t.Errorf("%s.%s: got number=%d kind=%s list=%t; want number=%d kind=%s list=%t",
						want.message, want.field, field.Number(), field.Kind(), field.IsList(), want.number, want.kind, want.list)
				}
			}
			items := lookupSchemaField(t, pair.rsp, "items")
			if items.Message() == nil || string(items.Message().FullName()) != pair.item {
				t.Errorf("%s.items 元素类型: got %v; want %s", pair.rsp, items.Message(), pair.item)
			}
		})
	}
	t.Run("[BR-12/AC-31] 分页默认值与最大值写入契约源", func(t *testing.T) {
		source := readProtocolSource(t, adminProtocolProtoPath)
		for _, phrase := range []string{"page 从 1 开始", "page_size 默认 20，最大 100"} {
			if !strings.Contains(source, phrase) {
				t.Errorf("admin_protocol.proto 分页语义缺少固定说明: got 未找到 %q; want 契约源包含该说明", phrase)
			}
		}
	})
}

// Test_AdminProtocol_ProtoJSON 验证按 ProtoJSON 蛇形字段名序列化时使用冻结的字段名。
func Test_AdminProtocol_ProtoJSON(t *testing.T) {
	t.Run("[BR-20/AC-31] ProtoJSON 输出使用 snake_case 字段名", func(t *testing.T) {
		request := &AdminReplaceAccountBindingsReq{
			AccountId:      "0123456789abcdef0123456789abcdef",
			BindingVersion: 2,
			AddGroupIds:    []string{"group-a"},
			RemoveGroupIds: []string{"group-b"},
		}
		encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(request)
		if err != nil {
			t.Fatalf("AdminReplaceAccountBindingsReq ProtoJSON 序列化: got error %v; want JSON object", err)
		}
		var got map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &got); err != nil {
			t.Fatalf("AdminReplaceAccountBindingsReq JSON 解码: got %q error %v; want JSON object", encoded, err)
		}
		for _, key := range []string{"account_id", "binding_version", "add_group_ids", "remove_group_ids"} {
			if _, ok := got[key]; !ok {
				t.Errorf("AdminReplaceAccountBindingsReq ProtoJSON 缺少字段 %q: got %q; want snake_case 字段", key, encoded)
			}
		}
		if len(got) != 4 {
			t.Errorf("AdminReplaceAccountBindingsReq ProtoJSON 字段数量: got %d (%q); want 4", len(got), encoded)
		}
		for key := range got {
			if !snakeCasePattern.MatchString(key) {
				t.Errorf("ProtoJSON 字段名不是 snake_case: got %q; want ^[a-z][a-z0-9_]*$", key)
			}
		}
	})
}
