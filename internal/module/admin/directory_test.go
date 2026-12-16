package admin

// 本文件覆盖飞书通讯录 HTTP 适配器的令牌、单用户查询、归一化与失败语义。
// 只使用进程内 HTTP 替身、受控时钟和合成飞书响应，不连接真实飞书。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

const (
	directoryTestTenant      = "tenant_directory"
	directoryTestAppID       = "cli_directory"
	directoryTestAppSecret   = "app-secret-directory"
	directoryTestBaseURL     = "https://feishu.directory.test"
	directoryTestTokenValue  = "t-directory"
	directoryTestTargetUnion = "on_target"
)

func directoryTestNow() time.Time {
	return time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC)
}

// directoryTestRequireUError 断言最外层错误是带指定错误码的 UError，并校对公开诊断消息片段。
func directoryTestRequireUError(
	t *testing.T,
	label string,
	err error,
	wantCode int32,
	wantContains string,
) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: error = nil; want *uerror.UError code=%d", label, wantCode)
	}
	var coded *uerror.UError
	if !errors.As(err, &coded) {
		t.Errorf("%s: error = %v (%T); want *uerror.UError code=%d",
			label, err, err, wantCode)
	} else if got := coded.GetCode(); got != wantCode {
		t.Errorf("%s: error code = %d; want %d (err=%v)", label, got, wantCode, err)
	}
	if wantContains != "" && !strings.Contains(err.Error(), wantContains) {
		t.Errorf("%s: error = %v; want 包含 %q", label, err, wantContains)
	}
}

// directoryTestClock 是受控时钟，测试通过推进时间验证令牌到期边界。
type directoryTestClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回受控时钟当前时间。
func (c *directoryTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 推进受控时钟。
func (c *directoryTestClock) Advance(delta time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(delta)
}

// directoryTestRequest 是 HTTP 替身记录的一次请求快照。
type directoryTestRequest struct {
	method        string
	url           string
	authorization string
	contentType   string
	body          string
}

// directoryTestTransport 是 http.RoundTripper 的进程内替身，记录请求并返回合成响应。
type directoryTestTransport struct {
	mu       sync.Mutex
	requests []directoryTestRequest
	handler  func(req *http.Request, body []byte) (*http.Response, error)
}

// RoundTrip 读取请求体并调用预设处理器，不连接任何网络。
func (tr *directoryTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		read, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return nil, err
		}
		body = read
	}
	tr.mu.Lock()
	tr.requests = append(tr.requests, directoryTestRequest{
		method:        req.Method,
		url:           req.URL.String(),
		authorization: req.Header.Get("Authorization"),
		contentType:   req.Header.Get("Content-Type"),
		body:          string(body),
	})
	handler := tr.handler
	tr.mu.Unlock()
	if handler == nil {
		return directoryTestJSONResponse(http.StatusInternalServerError, `{"code":500,"msg":"missing handler"}`), nil
	}
	response, err := handler(req, body)
	if response != nil && response.Request == nil {
		response.Request = req
	}
	return response, err
}

// snapshot 返回已记录请求的拷贝，避免测试与替身共享切片。
func (tr *directoryTestTransport) snapshot() []directoryTestRequest {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]directoryTestRequest(nil), tr.requests...)
}

// directoryTestJSONResponse 构造合成长度为 body 的 JSON 响应。
func directoryTestJSONResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode:    status,
		Status:        fmt.Sprintf("%d %s", status, http.StatusText(status)),
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: int64(len(body)),
	}
}

// directoryTestClient 使用替身材质构造客户端，只注入显式配置。
func directoryTestClient(
	t *testing.T,
	transport *directoryTestTransport,
	clock *directoryTestClock,
) *DirectoryClient {
	t.Helper()
	client, err := NewDirectoryClient(DirectoryClientOptions{
		Feishu:     FeishuOptions{TenantKey: directoryTestTenant, AppID: directoryTestAppID},
		Secrets:    FeishuSecrets{AppSecret: directoryTestAppSecret},
		HTTPClient: &http.Client{Transport: transport},
		Now:        clock.Now,
		BaseURL:    directoryTestBaseURL,
	})
	if err != nil {
		t.Fatalf("NewDirectoryClient() error = %v; want nil", err)
	}
	return client
}

// directoryTestUserPayload 构造带 data.user 的合成飞书响应。
func directoryTestUserPayload(fields map[string]any) string {
	encoded, err := json.Marshal(map[string]any{
		"code": 0,
		"msg":  "success",
		"data": map[string]any{"user": fields},
	})
	if err != nil {
		panic(fmt.Sprintf("构造目录测试响应失败: %v", err))
	}
	return string(encoded)
}

// directoryTestSuccessHandler 返回令牌与固定用户响应，用于归一化表驱动场景。
func directoryTestSuccessHandler(userJSON string) func(*http.Request, []byte) (*http.Response, error) {
	return func(req *http.Request, _ []byte) (*http.Response, error) {
		if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			return directoryTestJSONResponse(
				http.StatusOK,
				`{"code":0,"msg":"success","tenant_access_token":"`+directoryTestTokenValue+`","expire":7200}`,
			), nil
		}
		return directoryTestJSONResponse(http.StatusOK, userJSON), nil
	}
}

// directoryTestLookup 走公开 LookupEmployee 入口，返回证据、错误和请求快照。
func directoryTestLookup(
	t *testing.T,
	userFields map[string]any,
) (DirectoryEvidence, error, []directoryTestRequest) {
	t.Helper()
	clock := &directoryTestClock{now: directoryTestNow()}
	transport := &directoryTestTransport{
		handler: directoryTestSuccessHandler(directoryTestUserPayload(userFields)),
	}
	client := directoryTestClient(t, transport, clock)
	evidence, err := client.LookupEmployee(context.Background(), directoryTestTenant, directoryTestTargetUnion)
	return evidence, err, transport.snapshot()
}

// directoryTestLookupWithHandler 走公开入口并允许用例定制 HTTP 响应。
func directoryTestLookupWithHandler(
	t *testing.T,
	handler func(*http.Request, []byte) (*http.Response, error),
) (DirectoryEvidence, error, []directoryTestRequest) {
	t.Helper()
	clock := &directoryTestClock{now: directoryTestNow()}
	transport := &directoryTestTransport{handler: handler}
	client := directoryTestClient(t, transport, clock)
	evidence, err := client.LookupEmployee(context.Background(), directoryTestTenant, directoryTestTargetUnion)
	return evidence, err, transport.snapshot()
}

// directoryTestBlockingTokenEnv 让令牌端点阻塞在通道屏障上，观察并发等待、取消与期限。
type directoryTestBlockingTokenEnv struct {
	client      *DirectoryClient
	transport   *directoryTestTransport
	started     chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
	tokenCalls  *atomic.Int64
}

func (e *directoryTestBlockingTokenEnv) unblock() {
	e.releaseOnce.Do(func() { close(e.release) })
}

// newDirectoryTestBlockingTokenEnv 构造令牌获取被通道阻塞的客户端；令牌端点只记录一次开始信号。
func newDirectoryTestBlockingTokenEnv(t *testing.T) *directoryTestBlockingTokenEnv {
	t.Helper()
	userJSON := directoryTestUserPayload(map[string]any{
		"union_id": directoryTestTargetUnion,
		"status": map[string]any{
			"is_activated": true, "is_frozen": false, "is_resigned": false,
			"is_exited": false, "is_unjoin": false,
		},
	})
	transport := &directoryTestTransport{}
	started := make(chan struct{})
	release := make(chan struct{})
	var startOnce sync.Once
	calls := &atomic.Int64{}
	transport.handler = func(req *http.Request, _ []byte) (*http.Response, error) {
		if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
			calls.Add(1)
			startOnce.Do(func() { close(started) })
			<-release
			return directoryTestJSONResponse(
				http.StatusOK,
				`{"code":0,"tenant_access_token":"`+directoryTestTokenValue+`","expire":7200}`,
			), nil
		}
		return directoryTestJSONResponse(http.StatusOK, userJSON), nil
	}
	env := &directoryTestBlockingTokenEnv{
		client:     directoryTestClient(t, transport, &directoryTestClock{now: directoryTestNow()}),
		transport:  transport,
		started:    started,
		release:    release,
		tokenCalls: calls,
	}
	t.Cleanup(env.unblock)
	return env
}

func directoryTestAssertNoEvidence(
	t *testing.T,
	got DirectoryEvidence,
) {
	t.Helper()
	if got.TenantKey != "" || got.UnionID != "" ||
		got.Employment.Outcome != EmploymentUnknown ||
		got.Employment.Attribution != TenureAttributionUnknown ||
		got.SuperAdmin.Outcome != SuperAdminUnavailable ||
		got.Profile.Name != nil || got.Profile.AvatarURL != nil ||
		got.Profile.Department != nil || got.Profile.JobTitle != nil {
		t.Errorf("失败查询返回了非零证据 = %+v; want 全零、不得推断离职或普通权限", got)
	}
}

func directoryTestFullActiveFields() map[string]any {
	return map[string]any{
		"union_id": directoryTestTargetUnion,
		"name":     "张三",
		"avatar": map[string]any{
			"avatar_72":     "https://img.example/72.png",
			"avatar_240":    "https://img.example/240.png",
			"avatar_640":    "https://img.example/640.png",
			"avatar_origin": "https://img.example/origin.png",
		},
		"department_ids":    []string{"od-001", "od-002"},
		"job_title":         "软件工程师",
		"is_tenant_manager": true,
		"status": map[string]any{
			"is_activated": true,
			"is_frozen":    false,
			"is_resigned":  false,
			"is_exited":    false,
			"is_unjoin":    false,
		},
	}
}

// Test_LookupDirectory_ActiveEmployee 核对单用户请求格式及在职、资料、超管证据归一化。
func Test_LookupDirectory_ActiveEmployee(t *testing.T) {
	t.Run("[BR-01/BR-02/BR-04/AC-06] 使用应用令牌查询单用户并归一化在职、资料与超管证据",
		func(t *testing.T) {
			evidence, err, requests := directoryTestLookup(t, directoryTestFullActiveFields())
			if err != nil {
				t.Fatalf("LookupEmployee() error = %v; want nil", err)
			}
			if evidence.TenantKey != directoryTestTenant ||
				evidence.UnionID != directoryTestTargetUnion {
				t.Errorf("证据主体 = (%q, %q); want (%q, %q)",
					evidence.TenantKey, evidence.UnionID,
					directoryTestTenant, directoryTestTargetUnion)
			}
			if evidence.Employment.Outcome != EmploymentActive {
				t.Errorf("Employment.Outcome = %q; want %q",
					evidence.Employment.Outcome, EmploymentActive)
			}
			if evidence.Employment.Attribution != TenureAttributionUnknown {
				t.Errorf("Employment.Attribution = %q; want %q",
					evidence.Employment.Attribution, TenureAttributionUnknown)
			}
			if evidence.SuperAdmin.Outcome != SuperAdminEligible {
				t.Errorf("SuperAdmin.Outcome = %q; want %q",
					evidence.SuperAdmin.Outcome, SuperAdminEligible)
			}
			if evidence.Profile.Name == nil || *evidence.Profile.Name != "张三" {
				t.Errorf("Profile.Name = %v; want 张三", evidence.Profile.Name)
			}
			if evidence.Profile.AvatarURL == nil ||
				*evidence.Profile.AvatarURL != "https://img.example/origin.png" {
				t.Errorf("Profile.AvatarURL = %v; want 原始头像地址", evidence.Profile.AvatarURL)
			}
			if evidence.Profile.Department == nil || *evidence.Profile.Department != "od-001" {
				t.Errorf("Profile.Department = %v; want 首个部门 od-001", evidence.Profile.Department)
			}
			if evidence.Profile.JobTitle == nil || *evidence.Profile.JobTitle != "软件工程师" {
				t.Errorf("Profile.JobTitle = %v; want 软件工程师", evidence.Profile.JobTitle)
			}
			if len(requests) != 2 {
				t.Fatalf("HTTP 请求数 = %d; want 2（令牌 + 单用户）", len(requests))
			}
			tokenRequest, userRequest := requests[0], requests[1]
			if tokenRequest.method != http.MethodPost ||
				tokenRequest.url != directoryTestBaseURL+"/open-apis/auth/v3/tenant_access_token/internal" {
				t.Errorf("令牌请求 = (%s, %s); want POST 到租户令牌端点",
					tokenRequest.method, tokenRequest.url)
			}
			if !strings.Contains(tokenRequest.contentType, "application/json") {
				t.Errorf("令牌请求 Content-Type = %q; want application/json", tokenRequest.contentType)
			}
			var credentials map[string]string
			if err := json.Unmarshal([]byte(tokenRequest.body), &credentials); err != nil {
				t.Errorf("令牌请求体不是合法 JSON: %v", err)
			}
			if credentials["app_id"] != directoryTestAppID ||
				credentials["app_secret"] != directoryTestAppSecret {
				t.Errorf("令牌请求凭据 = %v; want Gin 自身应用凭据", credentials)
			}
			if userRequest.method != http.MethodGet {
				t.Errorf("单用户请求方法 = %q; want GET", userRequest.method)
			}
			parsed, err := url.Parse(userRequest.url)
			if err != nil {
				t.Fatalf("解析单用户请求 URL 失败: %v", err)
			}
			if parsed.Path != "/open-apis/contact/v3/users/"+directoryTestTargetUnion {
				t.Errorf("单用户请求路径 = %q; want %q",
					parsed.Path, "/open-apis/contact/v3/users/"+directoryTestTargetUnion)
			}
			if parsed.Query().Get("user_id_type") != "union_id" ||
				parsed.Query().Get("department_id_type") != "open_department_id" {
				t.Errorf("单用户查询参数 = %v; want user_id_type=union_id 且 department_id_type=open_department_id",
					parsed.Query())
			}
			if userRequest.authorization != "Bearer "+directoryTestTokenValue {
				t.Errorf("单用户 Authorization = %q; want Bearer 应用令牌", userRequest.authorization)
			}
		})
}

// Test_LookupDirectory_EmploymentMapping 用表驱动核对任职三态、离职优先级与归属固定未知。
func Test_LookupDirectory_EmploymentMapping(t *testing.T) {
	cases := []struct {
		name       string
		status     map[string]any
		wantResult EmploymentOutcome
	}{
		{
			name: "[BR-05/BR-06] 明确离职优先于暂停且归属未知",
			status: map[string]any{
				"is_activated": true, "is_frozen": true, "is_resigned": true,
				"is_exited": false, "is_unjoin": false,
			},
			wantResult: EmploymentDeparted,
		},
		{
			name: "[BR-05/BR-06] 主动退出映射明确离职",
			status: map[string]any{
				"is_activated": false, "is_frozen": false, "is_resigned": false,
				"is_exited": true, "is_unjoin": false,
			},
			wantResult: EmploymentDeparted,
		},
		{
			name: "[BR-04] 冻结映射临时停用",
			status: map[string]any{
				"is_activated": true, "is_frozen": true, "is_resigned": false,
				"is_exited": false, "is_unjoin": false,
			},
			wantResult: EmploymentSuspended,
		},
		{
			name: "[BR-04/BR-06] 未加入不映射在职且不推断离职",
			status: map[string]any{
				"is_activated": true, "is_frozen": false, "is_resigned": false,
				"is_exited": false, "is_unjoin": true,
			},
			wantResult: EmploymentUnknown,
		},
		{
			name: "[BR-04/BR-06] 未激活不映射在职且不推断离职",
			status: map[string]any{
				"is_activated": false, "is_frozen": false, "is_resigned": false,
				"is_exited": false, "is_unjoin": false,
			},
			wantResult: EmploymentUnknown,
		},
		{
			name:       "[BR-04/BR-06] status 缺失时不可核验",
			status:     nil,
			wantResult: EmploymentUnknown,
		},
		{
			name: "[BR-04/BR-06] 状态字段不完整时不可核验",
			status: map[string]any{
				"is_activated": true,
				"is_frozen":    false,
			},
			wantResult: EmploymentUnknown,
		},
		{
			name: "[BR-01/BR-04] 全部条件满足才映射在职",
			status: map[string]any{
				"is_activated": true, "is_frozen": false, "is_resigned": false,
				"is_exited": false, "is_unjoin": false,
			},
			wantResult: EmploymentActive,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]any{
				"union_id": directoryTestTargetUnion,
				"status":   tc.status,
			}
			evidence, err, _ := directoryTestLookup(t, fields)
			if err != nil {
				t.Fatalf("LookupEmployee() error = %v; want nil", err)
			}
			if evidence.Employment.Outcome != tc.wantResult {
				t.Errorf("Employment.Outcome = %q; want %q",
					evidence.Employment.Outcome, tc.wantResult)
			}
			if evidence.Employment.Attribution != TenureAttributionUnknown {
				t.Errorf("Employment.Attribution = %q; want %q（飞书无归属证据）",
					evidence.Employment.Attribution, TenureAttributionUnknown)
			}
		})
	}
}

// Test_LookupDirectory_SuperAdminMapping 核对 is_tenant_manager 的肯定、否定与缺失三态。
func Test_LookupDirectory_SuperAdminMapping(t *testing.T) {
	activeStatus := map[string]any{
		"is_activated": true, "is_frozen": false, "is_resigned": false,
		"is_exited": false, "is_unjoin": false,
	}
	cases := []struct {
		name       string
		manager    any
		wantResult SuperAdminOutcome
	}{
		{
			name:       "[BR-08/AC-20] 明确 true 映射具备超管资格",
			manager:    true,
			wantResult: SuperAdminEligible,
		},
		{
			name:       "[BR-08/AC-20] 明确 false 映射不具备超管资格",
			manager:    false,
			wantResult: SuperAdminIneligible,
		},
		{
			name:       "[BR-08/AC-18] 缺失映射暂不可核验",
			manager:    nil,
			wantResult: SuperAdminUnavailable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fields := map[string]any{
				"union_id":          directoryTestTargetUnion,
				"status":            activeStatus,
				"is_tenant_manager": tc.manager,
			}
			evidence, err, _ := directoryTestLookup(t, fields)
			if err != nil {
				t.Fatalf("LookupEmployee() error = %v; want nil", err)
			}
			if evidence.SuperAdmin.Outcome != tc.wantResult {
				t.Errorf("SuperAdmin.Outcome = %q; want %q",
					evidence.SuperAdmin.Outcome, tc.wantResult)
			}
		})
	}
}

// Test_LookupDirectory_ProfileMissingFields 核对缺失资料保持 nil，不以空串清空已有资料。
func Test_LookupDirectory_ProfileMissingFields(t *testing.T) {
	t.Run("[BR-02/AC-06] 缺失资料维度保持 nil 且不填充其他维度", func(t *testing.T) {
		fields := map[string]any{
			"union_id": directoryTestTargetUnion,
			"status": map[string]any{
				"is_activated": true, "is_frozen": false, "is_resigned": false,
				"is_exited": false, "is_unjoin": false,
			},
		}
		evidence, err, _ := directoryTestLookup(t, fields)
		if err != nil {
			t.Fatalf("LookupEmployee() error = %v; want nil", err)
		}
		if evidence.Employment.Outcome != EmploymentActive {
			t.Errorf("Employment.Outcome = %q; want %q（缺失资料不影响任职证据）",
				evidence.Employment.Outcome, EmploymentActive)
		}
		if evidence.Profile.Name != nil || evidence.Profile.AvatarURL != nil ||
			evidence.Profile.Department != nil || evidence.Profile.JobTitle != nil {
			t.Errorf("缺失资料 Profile = %+v; want 四个字段全部为 nil", evidence.Profile)
		}
		if evidence.SuperAdmin.Outcome != SuperAdminUnavailable {
			t.Errorf("缺失超管字段 SuperAdmin.Outcome = %q; want %q",
				evidence.SuperAdmin.Outcome, SuperAdminUnavailable)
		}
	})
	t.Run("[BR-02/AC-06] 头像按原始、640、240、72 顺序回退且部门取首个非空 ID", func(t *testing.T) {
		fields := map[string]any{
			"union_id":       directoryTestTargetUnion,
			"avatar":         map[string]any{"avatar_72": "https://img.example/72.png", "avatar_240": "https://img.example/240.png"},
			"department_ids": []string{"", "od-second"},
			"status": map[string]any{
				"is_activated": true, "is_frozen": false, "is_resigned": false,
				"is_exited": false, "is_unjoin": false,
			},
		}
		evidence, err, _ := directoryTestLookup(t, fields)
		if err != nil {
			t.Fatalf("LookupEmployee() error = %v; want nil", err)
		}
		if evidence.Profile.AvatarURL == nil ||
			*evidence.Profile.AvatarURL != "https://img.example/240.png" {
			t.Errorf("Profile.AvatarURL = %v; want 无原图时回退到 avatar_240", evidence.Profile.AvatarURL)
		}
		if evidence.Profile.Department == nil || *evidence.Profile.Department != "od-second" {
			t.Errorf("Profile.Department = %v; want 首个非空部门 ID od-second", evidence.Profile.Department)
		}
	})
}

// Test_LookupDirectory_ProviderFailuresDoNotInferDeparture 核对供应商失败不产生离职或否定证据。
func Test_LookupDirectory_ProviderFailuresDoNotInferDeparture(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		body          string
		wantSubstring string
	}{
		{
			name:          "[BR-05/BR-07/AC-15] HTTP 401 不映射离职",
			status:        http.StatusUnauthorized,
			body:          `{"code":99991668,"msg":"invalid token"}`,
			wantSubstring: "401",
		},
		{
			name:          "[BR-05/BR-07] HTTP 403 不映射离职",
			status:        http.StatusForbidden,
			body:          `{"code":99991672,"msg":"forbidden"}`,
			wantSubstring: "403",
		},
		{
			name:          "[BR-07/AC-15] HTTP 429 不映射离职",
			status:        http.StatusTooManyRequests,
			body:          `{"code":99991400,"msg":"rate limited"}`,
			wantSubstring: "429",
		},
		{
			name:          "[BR-07/AC-15] HTTP 5xx 不映射离职",
			status:        http.StatusInternalServerError,
			body:          `{"code":500,"msg":"provider failure"}`,
			wantSubstring: "500",
		},
		{
			name:          "[BR-01/BR-07] 供应商非零错误码不映射离职",
			status:        http.StatusOK,
			body:          `{"code":41050,"msg":"no user authority"}`,
			wantSubstring: "41050",
		},
		{
			name:   "[BR-01/BR-07] 非 JSON 响应不映射离职",
			status: http.StatusOK,
			body:   `not-json`,
		},
		{
			name:          "[BR-01/BR-07] 响应缺少用户不映射离职",
			status:        http.StatusOK,
			body:          `{"code":0,"data":{}}`,
			wantSubstring: "缺少用户",
		},
		{
			name:          "[BR-01/BR-05] 响应 union_id 与查询主体不一致",
			status:        http.StatusOK,
			body:          directoryTestUserPayload(map[string]any{"union_id": "on_other"}),
			wantSubstring: "union_id",
		},
		{
			name:          "[BR-01/BR-05] 响应缺少 union_id 不映射离职",
			status:        http.StatusOK,
			body:          directoryTestUserPayload(map[string]any{"name": "无主体"}),
			wantSubstring: "union_id",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := func(req *http.Request, _ []byte) (*http.Response, error) {
				if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
					return directoryTestJSONResponse(
						http.StatusOK,
						`{"code":0,"msg":"success","tenant_access_token":"`+directoryTestTokenValue+`","expire":7200}`,
					), nil
				}
				return directoryTestJSONResponse(tc.status, tc.body), nil
			}
			evidence, err, requests := directoryTestLookupWithHandler(t, handler)
			directoryTestRequireUError(
				t, tc.name, err, int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), tc.wantSubstring,
			)
			directoryTestAssertNoEvidence(t, evidence)
			if len(requests) != 2 {
				t.Errorf("HTTP 请求数 = %d; want 2（令牌 + 单用户）", len(requests))
			}
		})
	}
}

// Test_LookupDirectory_TokenFailures 核对令牌获取失败、缺失边界和不缓存失败。
func Test_LookupDirectory_TokenFailures(t *testing.T) {
	cases := []struct {
		name          string
		status        int
		body          string
		wantSubstring string
	}{
		{
			name:          "[BR-01/BR-07] 令牌端点 HTTP 错误",
			status:        http.StatusInternalServerError,
			body:          `{"code":500,"msg":"provider failure"}`,
			wantSubstring: "500",
		},
		{
			name:          "[BR-01] 令牌响应非零错误码",
			status:        http.StatusOK,
			body:          `{"code":10003,"msg":"invalid app"}`,
			wantSubstring: "10003",
		},
		{
			name:          "[BR-01] 令牌响应缺少 tenant_access_token",
			status:        http.StatusOK,
			body:          `{"code":0,"expire":7200}`,
			wantSubstring: "tenant_access_token",
		},
		{
			name:          "[BR-01] 令牌响应 expire 非正数",
			status:        http.StatusOK,
			body:          `{"code":0,"tenant_access_token":"t","expire":0}`,
			wantSubstring: "expire",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			handler := func(*http.Request, []byte) (*http.Response, error) {
				return directoryTestJSONResponse(tc.status, tc.body), nil
			}
			evidence, err, requests := directoryTestLookupWithHandler(t, handler)
			directoryTestRequireUError(
				t, tc.name, err, int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), tc.wantSubstring,
			)
			directoryTestAssertNoEvidence(t, evidence)
			if len(requests) != 1 || requests[0].method != http.MethodPost {
				t.Errorf("请求 = %+v; want 仅一次 POST 令牌请求且不查询用户", requests)
			}
		})
	}
	t.Run("[BR-01] 令牌获取失败不缓存且后续可重试", func(t *testing.T) {
		var calls atomic.Int64
		handler := func(req *http.Request, _ []byte) (*http.Response, error) {
			if req.URL.Path != "/open-apis/auth/v3/tenant_access_token/internal" {
				return directoryTestJSONResponse(
					http.StatusOK,
					directoryTestUserPayload(map[string]any{
						"union_id": directoryTestTargetUnion,
						"status": map[string]any{
							"is_activated": true, "is_frozen": false, "is_resigned": false,
							"is_exited": false, "is_unjoin": false,
						},
					}),
				), nil
			}
			if calls.Add(1) == 1 {
				return directoryTestJSONResponse(http.StatusInternalServerError, `{"code":500}`), nil
			}
			return directoryTestJSONResponse(
				http.StatusOK,
				`{"code":0,"tenant_access_token":"`+directoryTestTokenValue+`","expire":7200}`,
			), nil
		}
		clock := &directoryTestClock{now: directoryTestNow()}
		transport := &directoryTestTransport{handler: handler}
		client := directoryTestClient(t, transport, clock)
		_, firstErr := client.LookupEmployee(
			context.Background(), directoryTestTenant, directoryTestTargetUnion,
		)
		directoryTestRequireUError(
			t, "首次令牌失败", firstErr,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "500",
		)
		evidence, err := client.LookupEmployee(
			context.Background(), directoryTestTenant, directoryTestTargetUnion,
		)
		if err != nil {
			t.Fatalf("重试 LookupEmployee() error = %v; want nil", err)
		}
		if evidence.Employment.Outcome != EmploymentActive {
			t.Errorf("重试 Employment.Outcome = %q; want %q",
				evidence.Employment.Outcome, EmploymentActive)
		}
		if calls.Load() != 2 {
			t.Errorf("令牌端点调用次数 = %d; want 2（失败不缓存）", calls.Load())
		}
	})
}

// Test_LookupDirectory_TokenCacheAndConcurrency 核对到期前 60 秒缓存边界和并发单次获取。
func Test_LookupDirectory_TokenCacheAndConcurrency(t *testing.T) {
	userJSON := directoryTestUserPayload(map[string]any{
		"union_id": directoryTestTargetUnion,
		"status": map[string]any{
			"is_activated": true, "is_frozen": false, "is_resigned": false,
			"is_exited": false, "is_unjoin": false,
		},
	})
	t.Run("[BR-01] 令牌缓存到到期前 60 秒并在边界刷新", func(t *testing.T) {
		clock := &directoryTestClock{now: directoryTestNow()}
		var tokenCalls atomic.Int64
		transport := &directoryTestTransport{}
		transport.handler = func(req *http.Request, _ []byte) (*http.Response, error) {
			if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				call := tokenCalls.Add(1)
				return directoryTestJSONResponse(
					http.StatusOK,
					fmt.Sprintf(
						`{"code":0,"tenant_access_token":"t-%d","expire":7200}`,
						call,
					),
				), nil
			}
			return directoryTestJSONResponse(http.StatusOK, userJSON), nil
		}
		client := directoryTestClient(t, transport, clock)
		for attempt := 0; attempt < 2; attempt++ {
			if _, err := client.LookupEmployee(
				context.Background(), directoryTestTenant, directoryTestTargetUnion,
			); err != nil {
				t.Fatalf("第 %d 次 LookupEmployee() error = %v; want nil", attempt+1, err)
			}
		}
		if tokenCalls.Load() != 1 {
			t.Fatalf("两次查询令牌调用次数 = %d; want 1（命中缓存）", tokenCalls.Load())
		}
		clock.Advance(7200*time.Second - 60*time.Second - time.Second)
		if _, err := client.LookupEmployee(
			context.Background(), directoryTestTenant, directoryTestTargetUnion,
		); err != nil {
			t.Fatalf("到期前一秒 LookupEmployee() error = %v; want nil", err)
		}
		if tokenCalls.Load() != 1 {
			t.Errorf("到期前一秒令牌调用次数 = %d; want 1（仍命中缓存）", tokenCalls.Load())
		}
		clock.Advance(time.Second)
		if _, err := client.LookupEmployee(
			context.Background(), directoryTestTenant, directoryTestTargetUnion,
		); err != nil {
			t.Fatalf("到期边界 LookupEmployee() error = %v; want nil", err)
		}
		if tokenCalls.Load() != 2 {
			t.Errorf("到期边界令牌调用次数 = %d; want 2（剩余 60 秒必须刷新）", tokenCalls.Load())
		}
		requests := transport.snapshot()
		if len(requests) != 6 {
			t.Fatalf("HTTP 请求数 = %d; want 6（2 次令牌 + 4 次用户）", len(requests))
		}
		lastUser := requests[len(requests)-1]
		if lastUser.authorization != "Bearer t-2" {
			t.Errorf("边界后 Authorization = %q; want 新令牌 t-2", lastUser.authorization)
		}
	})
	t.Run("[BR-01/AC-56] 并发查询共享一次令牌获取且等待者经通道屏障确认", func(t *testing.T) {
		clock := &directoryTestClock{now: directoryTestNow()}
		var tokenCalls atomic.Int64
		tokenStarted := make(chan struct{})
		releaseToken := make(chan struct{})
		var tokenStartedOnce sync.Once
		transport := &directoryTestTransport{}
		transport.handler = func(req *http.Request, _ []byte) (*http.Response, error) {
			if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				tokenCalls.Add(1)
				tokenStartedOnce.Do(func() { close(tokenStarted) })
				<-releaseToken
				return directoryTestJSONResponse(
					http.StatusOK,
					`{"code":0,"tenant_access_token":"t-shared","expire":7200}`,
				), nil
			}
			return directoryTestJSONResponse(http.StatusOK, userJSON), nil
		}
		client := directoryTestClient(t, transport, clock)
		const workers = 6
		var waiting atomic.Int64
		allWaiting := make(chan struct{})
		var allWaitingOnce sync.Once
		client.beforeTokenWait = func() {
			if waiting.Add(1) == workers-1 {
				allWaitingOnce.Do(func() { close(allWaiting) })
			}
		}
		start := make(chan struct{})
		errs := make(chan error, workers)
		var group sync.WaitGroup
		for index := 0; index < workers; index++ {
			group.Add(1)
			go func() {
				defer group.Done()
				<-start
				_, err := client.LookupEmployee(
					context.Background(), directoryTestTenant, directoryTestTargetUnion,
				)
				errs <- err
			}()
		}
		close(start)
		select {
		case <-tokenStarted:
		case <-time.After(5 * time.Second):
			t.Fatal("等待令牌获取启动超时")
		}
		select {
		case <-allWaiting:
		case <-time.After(5 * time.Second):
			t.Fatal("并发调用者未全部进入 in-flight 等待")
		}
		close(releaseToken)
		group.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Errorf("并发 LookupEmployee() error = %v; want nil", err)
			}
		}
		if tokenCalls.Load() != 1 {
			t.Errorf("并发查询令牌调用次数 = %d; want 1", tokenCalls.Load())
		}
		requests := transport.snapshot()
		userCalls := 0
		for _, request := range requests {
			if strings.HasPrefix(request.url, directoryTestBaseURL+"/open-apis/contact/v3/users/") {
				userCalls++
			}
		}
		if userCalls != workers {
			t.Errorf("并发用户查询次数 = %d; want %d", userCalls, workers)
		}
	})
	t.Run("[BR-01/BR-07/AC-15] 等待令牌的并发调用者按 ctx 截止时间及时返回", func(t *testing.T) {
		env := newDirectoryTestBlockingTokenEnv(t)
		leaderDone := make(chan error, 1)
		go func() {
			_, err := env.client.LookupEmployee(
				context.Background(), directoryTestTenant, directoryTestTargetUnion,
			)
			leaderDone <- err
		}()
		select {
		case <-env.started:
		case <-time.After(5 * time.Second):
			t.Fatal("等待令牌获取启动超时")
		}
		waiterCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		waiterDone := make(chan error, 1)
		go func() {
			_, err := env.client.LookupEmployee(waiterCtx, directoryTestTenant, directoryTestTargetUnion)
			waiterDone <- err
		}()
		select {
		case err := <-waiterDone:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("等待令牌 LookupEmployee() error = %v; want 包装 context.DeadlineExceeded", err)
			}
			directoryTestRequireUError(
				t, "等待令牌截止", err,
				int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "等待飞书应用令牌已取消",
			)
		case <-time.After(2 * time.Second):
			t.Fatal("等待令牌的并发调用者未在 ctx 截止后及时返回")
		}
		if env.tokenCalls.Load() != 1 {
			t.Errorf("等待者截止后令牌调用次数 = %d; want 1（不追加令牌请求）", env.tokenCalls.Load())
		}
		if requests := env.transport.snapshot(); len(requests) != 1 {
			t.Errorf("等待者截止时 HTTP 请求 = %+v; want 仅慢令牌请求", requests)
		}
		env.unblock()
		select {
		case err := <-leaderDone:
			if err != nil {
				t.Errorf("慢令牌获取 LookupEmployee() error = %v; want nil", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("慢令牌获取未在释放后完成")
		}
	})
	t.Run("[BR-01/BR-07] 等待令牌的并发调用者 ctx 取消后及时返回", func(t *testing.T) {
		env := newDirectoryTestBlockingTokenEnv(t)
		waiterWaiting := make(chan struct{})
		var waitOnce sync.Once
		env.client.beforeTokenWait = func() {
			waitOnce.Do(func() { close(waiterWaiting) })
		}
		leaderDone := make(chan error, 1)
		go func() {
			_, err := env.client.LookupEmployee(
				context.Background(), directoryTestTenant, directoryTestTargetUnion,
			)
			leaderDone <- err
		}()
		select {
		case <-env.started:
		case <-time.After(5 * time.Second):
			t.Fatal("等待令牌获取启动超时")
		}
		waiterCtx, cancel := context.WithCancel(context.Background())
		waiterDone := make(chan error, 1)
		go func() {
			_, err := env.client.LookupEmployee(waiterCtx, directoryTestTenant, directoryTestTargetUnion)
			waiterDone <- err
		}()
		select {
		case <-waiterWaiting:
		case <-time.After(2 * time.Second):
			t.Fatal("等待者未进入 in-flight 等待")
		}
		cancel()
		select {
		case err := <-waiterDone:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("等待令牌取消 LookupEmployee() error = %v; want 包装 context.Canceled", err)
			}
			directoryTestRequireUError(
				t, "等待令牌取消", err,
				int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "等待飞书应用令牌已取消",
			)
		case <-time.After(2 * time.Second):
			t.Fatal("等待令牌的并发调用者未在 ctx 取消后及时返回")
		}
		if env.tokenCalls.Load() != 1 {
			t.Errorf("等待者取消后令牌调用次数 = %d; want 1（不追加令牌请求）", env.tokenCalls.Load())
		}
		if requests := env.transport.snapshot(); len(requests) != 1 {
			t.Errorf("等待者取消时 HTTP 请求 = %+v; want 仅慢令牌请求", requests)
		}
		env.unblock()
		select {
		case err := <-leaderDone:
			if err != nil {
				t.Errorf("慢令牌获取 LookupEmployee() error = %v; want nil", err)
			}
		case <-time.After(2 * time.Second):
			t.Error("慢令牌获取未在释放后完成")
		}
	})
}

// Test_LookupDirectory_BoundsAndCancellation 核对主体校验、取消、超时和有界读取。
func Test_LookupDirectory_BoundsAndCancellation(t *testing.T) {
	t.Run("[BR-01/AC-05] 异租户或空 union_id 在发起 HTTP 前拒绝", func(t *testing.T) {
		transport := &directoryTestTransport{handler: directoryTestSuccessHandler(
			directoryTestUserPayload(map[string]any{"union_id": directoryTestTargetUnion}),
		)}
		client := directoryTestClient(t, transport, &directoryTestClock{now: directoryTestNow()})
		_, tenantErr := client.LookupEmployee(
			context.Background(), "tenant_other", directoryTestTargetUnion,
		)
		directoryTestRequireUError(
			t, "异租户查询", tenantErr,
			int32(pb.ErrorCode_INVALID_REQUEST), "租户与 Gin 飞书应用配置不一致",
		)
		_, unionErr := client.LookupEmployee(
			context.Background(), directoryTestTenant, "  ",
		)
		directoryTestRequireUError(
			t, "空 union_id 查询", unionErr,
			int32(pb.ErrorCode_INVALID_REQUEST), "union_id 不合法",
		)
		if requests := transport.snapshot(); len(requests) != 0 {
			t.Errorf("拒绝路径 HTTP 请求 = %+v; want 0 次", requests)
		}
	})
	t.Run("[BR-07/AC-15] 已取消上下文在发起 HTTP 前返回取消错误", func(t *testing.T) {
		transport := &directoryTestTransport{handler: directoryTestSuccessHandler("{}")}
		client := directoryTestClient(t, transport, &directoryTestClock{now: directoryTestNow()})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		evidence, err := client.LookupEmployee(ctx, directoryTestTenant, directoryTestTargetUnion)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("LookupEmployee() error = %v; want 包装 context.Canceled", err)
		}
		directoryTestRequireUError(
			t, "预取消查询", err,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "已取消",
		)
		directoryTestAssertNoEvidence(t, evidence)
		if requests := transport.snapshot(); len(requests) != 0 {
			t.Errorf("取消路径 HTTP 请求 = %+v; want 0 次", requests)
		}
	})
	t.Run("[BR-07/BR-08] 单次查询超时原样传回且不映射离职", func(t *testing.T) {
		transport := &directoryTestTransport{handler: func(
			req *http.Request,
			_ []byte,
		) (*http.Response, error) {
			if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				return directoryTestJSONResponse(
					http.StatusOK,
					`{"code":0,"tenant_access_token":"t","expire":7200}`,
				), nil
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		}}
		client := directoryTestClient(t, transport, &directoryTestClock{now: directoryTestNow()})
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		evidence, err := client.LookupEmployee(ctx, directoryTestTenant, directoryTestTargetUnion)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("LookupEmployee() error = %v; want 包装 context.DeadlineExceeded", err)
		}
		directoryTestRequireUError(
			t, "单次查询超时", err,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "查询飞书通讯录失败",
		)
		directoryTestAssertNoEvidence(t, evidence)
	})
	t.Run("[BR-01/BR-07] 超限响应体被有界读取拒绝且不映射离职", func(t *testing.T) {
		huge := directoryTestUserPayload(map[string]any{
			"union_id": directoryTestTargetUnion,
			"name":     strings.Repeat("甲", _FEISHU_MAX_RESPONSE_BYTES),
		})
		handler := func(req *http.Request, _ []byte) (*http.Response, error) {
			if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				return directoryTestJSONResponse(
					http.StatusOK,
					`{"code":0,"tenant_access_token":"t","expire":7200}`,
				), nil
			}
			return directoryTestJSONResponse(http.StatusOK, huge), nil
		}
		evidence, err, _ := directoryTestLookupWithHandler(t, handler)
		if !errors.Is(err, errFeishuBodyTooLarge) {
			t.Errorf("LookupEmployee() error = %v; want %v", err, errFeishuBodyTooLarge)
		}
		directoryTestRequireUError(
			t, "超限响应体", err,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE), "超出有界读取上限",
		)
		directoryTestAssertNoEvidence(t, evidence)
	})
	t.Run("[BR-01] union_id 在路径段中按 URL 规则转义", func(t *testing.T) {
		const rawUnionID = "on/escaped"
		fields := map[string]any{
			"union_id": rawUnionID,
			"status": map[string]any{
				"is_activated": true, "is_frozen": false, "is_resigned": false,
				"is_exited": false, "is_unjoin": false,
			},
		}
		transport := &directoryTestTransport{handler: func(
			req *http.Request,
			_ []byte,
		) (*http.Response, error) {
			if req.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal" {
				return directoryTestJSONResponse(
					http.StatusOK,
					`{"code":0,"tenant_access_token":"t","expire":7200}`,
				), nil
			}
			if req.URL.EscapedPath() != "/open-apis/contact/v3/users/on%2Fescaped" {
				return directoryTestJSONResponse(
					http.StatusBadRequest,
					`{"code":400,"msg":"unexpected path"}`,
				), nil
			}
			return directoryTestJSONResponse(http.StatusOK, directoryTestUserPayload(fields)), nil
		}}
		client := directoryTestClient(t, transport, &directoryTestClock{now: directoryTestNow()})
		evidence, err := client.LookupEmployee(context.Background(), directoryTestTenant, rawUnionID)
		if err != nil {
			t.Fatalf("LookupEmployee() error = %v; want nil", err)
		}
		if evidence.UnionID != rawUnionID {
			t.Errorf("证据 UnionID = %q; want %q", evidence.UnionID, rawUnionID)
		}
	})
}

// Test_LoadFeishuSecrets_ResolvesEnvAndFileRefs 核对密钥只经 env/file 引用解析。
func Test_LoadFeishuSecrets_ResolvesEnvAndFileRefs(t *testing.T) {
	options := FeishuOptions{
		TenantKey:            directoryTestTenant,
		AppID:                directoryTestAppID,
		AppSecretRef:         "env:TEST_FEISHU_DIRECTORY_APP_SECRET",
		VerificationTokenRef: "env:TEST_FEISHU_DIRECTORY_VERIFY_TOKEN",
		EncryptKeyRef:        "file:" + filepath.Join(t.TempDir(), "encrypt-key"),
	}
	t.Setenv("TEST_FEISHU_DIRECTORY_APP_SECRET", "env-app-secret")
	t.Setenv("TEST_FEISHU_DIRECTORY_VERIFY_TOKEN", "env-verify-token")
	keyPath := strings.TrimPrefix(options.EncryptKeyRef, "file:")
	if err := os.WriteFile(keyPath, []byte("file-encrypt-key\n"), 0o600); err != nil {
		t.Fatalf("写入临时加密密钥失败: %v", err)
	}
	secrets, err := LoadFeishuSecrets(context.Background(), options)
	if err != nil {
		t.Fatalf("LoadFeishuSecrets() error = %v; want nil", err)
	}
	if secrets.AppSecret != "env-app-secret" ||
		secrets.VerificationToken != "env-verify-token" ||
		secrets.EncryptKey != "file-encrypt-key" {
		t.Errorf("LoadFeishuSecrets() = %+v; want env/env/file 三份密钥且文件尾换行去除", secrets)
	}
	missing := options
	missing.AppSecretRef = "env:TEST_FEISHU_DIRECTORY_MISSING_SECRET"
	_, missingErr := LoadFeishuSecrets(context.Background(), missing)
	directoryTestRequireUError(
		t, "缺失环境变量", missingErr,
		int32(packet.ErrorCode_UNKNOWN), "引用的环境变量缺失",
	)
	plaintext := options
	plaintext.AppSecretRef = "plain-secret"
	_, plaintextErr := LoadFeishuSecrets(context.Background(), plaintext)
	directoryTestRequireUError(
		t, "明文引用", plaintextErr,
		int32(packet.ErrorCode_UNKNOWN), "必须使用 env: 或 file: 引用",
	)
	missingFile := options
	missingFile.EncryptKeyRef = "file:" + filepath.Join(t.TempDir(), "absent-key")
	_, missingFileErr := LoadFeishuSecrets(context.Background(), missingFile)
	directoryTestRequireUError(
		t, "缺失密钥文件", missingFileErr,
		int32(packet.ErrorCode_UNKNOWN), "读取密钥文件失败",
	)
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, canceledErr := LoadFeishuSecrets(canceledCtx, options)
	directoryTestRequireUError(
		t, "取消密钥解析", canceledErr,
		int32(packet.ErrorCode_UNKNOWN), "已取消",
	)
	if !errors.Is(canceledErr, context.Canceled) {
		t.Errorf("取消密钥解析 error = %v; want 保留 context.Canceled 原因链", canceledErr)
	}
}

// Test_LookupDirectory_NewClientValidation 核对 DirectoryClient 构造参数拒绝的具体错误码与原因。
func Test_LookupDirectory_NewClientValidation(t *testing.T) {
	valid := DirectoryClientOptions{
		Feishu:  FeishuOptions{TenantKey: directoryTestTenant, AppID: directoryTestAppID},
		Secrets: FeishuSecrets{AppSecret: directoryTestAppSecret},
	}
	cases := []struct {
		name       string
		mutate     func(*DirectoryClientOptions)
		wantDetail string
	}{
		{
			name:       "[BR-01] 缺失 tenant_key 拒绝构造",
			mutate:     func(options *DirectoryClientOptions) { options.Feishu.TenantKey = "" },
			wantDetail: "tenant_key",
		},
		{
			name: "[BR-01] tenant_key 未归一化拒绝构造",
			mutate: func(options *DirectoryClientOptions) {
				options.Feishu.TenantKey = " tenant_directory "
			},
			wantDetail: "tenant_key",
		},
		{
			name:       "[BR-01] 缺失 app_id 拒绝构造",
			mutate:     func(options *DirectoryClientOptions) { options.Feishu.AppID = "" },
			wantDetail: "app_id",
		},
		{
			name:       "[BR-01] 缺失应用密钥拒绝构造",
			mutate:     func(options *DirectoryClientOptions) { options.Secrets.AppSecret = " " },
			wantDetail: "应用密钥未配置",
		},
		{
			name:       "[BR-01] 非法基址协议拒绝构造",
			mutate:     func(options *DirectoryClientOptions) { options.BaseURL = "ftp://feishu.example" },
			wantDetail: "HTTP(S) 基址",
		},
		{
			name: "[BR-01] 带查询串的基址拒绝构造",
			mutate: func(options *DirectoryClientOptions) {
				options.BaseURL = "https://feishu.directory.test?tenant=a"
			},
			wantDetail: "HTTP(S) 基址",
		},
		{
			name: "[BR-01] 带用户信息的基址拒绝构造",
			mutate: func(options *DirectoryClientOptions) {
				options.BaseURL = "https://user:pass@feishu.directory.test"
			},
			wantDetail: "HTTP(S) 基址",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			options := valid
			tc.mutate(&options)
			client, err := NewDirectoryClient(options)
			if client != nil {
				t.Errorf("拒绝构造返回 client = %+v; want nil", client)
			}
			directoryTestRequireUError(
				t, tc.name, err, int32(pb.ErrorCode_INTERNAL), tc.wantDetail,
			)
		})
	}
	if _, err := NewDirectoryClient(valid); err != nil {
		t.Errorf("有效 NewDirectoryClient() error = %v; want nil", err)
	}
}
