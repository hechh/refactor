package admin

// 本文件通过进程中真实注册的 BFF 与飞书路由覆盖模块装配边界：
// 路由权限表与注册结果一一对应，BFF 安全门/鉴权/参数适配/错误映射/副作用，
// 以及独立飞书回调入口不经过 BFF 门也不暴露 BFF 方法。
// 外部 I/O 只由内存事务替身、受控时钟和目录替身承担，保留被测模块与真实用例入口。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"platform-admin/framework/handler"
	"platform-admin/framework/lifecycle"
	"platform-admin/framework/middleware"
	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
	"platform-admin/protobuf/pb"
)

// _routeTestRequestContextKey 是框架 Ingress 写入 gin.Context 的请求上下文键；
// 本测试的入口替身按框架实际行动模拟 Ingress 写入的已验视图与最小上下文。
const _routeTestRequestContextKey = "platform-admin.framework.middleware.request-context"

// routeTestRequestKey 携带测试入口替身要写入的已验视图与请求上下文。
type routeTestRequestKey struct{}

// routeTestIngressData 是测试入口替身要在 gin.Context 中恢复的框架产物。
type routeTestIngressData struct {
	view       handler.IRequestView // 已验请求视图；nil 表示模拟缺少视图
	rc         middleware.RequestContext
	setContext bool // 是否写入请求上下文
}

// routeTestLedgerState 保存会话账本中登录消费与刷新材料的已提交结果。
type routeTestLedgerState struct {
	mu           sync.Mutex
	consumptions map[string]*pb.AdminLoginConsumptionModel
	histories    []*pb.AdminRefreshHistoryModel
	retries      map[string]*pb.AdminRefreshRetryModel
}

// newRouteTestLedgerState 创建空的测试会话账本状态。
func newRouteTestLedgerState() *routeTestLedgerState {
	return &routeTestLedgerState{
		consumptions: make(map[string]*pb.AdminLoginConsumptionModel),
		retries:      make(map[string]*pb.AdminRefreshRetryModel),
	}
}

func routeTestConsumptionKey(tenantKey, loginResultID string) string {
	return tenantKey + "|" + loginResultID
}

func routeTestRetryKey(tenantKey, sessionID, attemptID string) string {
	return tenantKey + "|" + sessionID + "|" + attemptID
}

// routeTestFake 在既有 query 事务替身上补齐会话账本原语，使登录、刷新与迁出真实被测入口。
type routeTestFake struct {
	*queryTestFake
	ledger *routeTestLedgerState
}

var _ ITenantTransactionOpener = (*routeTestFake)(nil)

// BeginTenantTransaction 开启既有事务替身并包装为完整会话账本事务。
func (f *routeTestFake) BeginTenantTransaction(
	ctx context.Context,
	readOnly bool,
) (ITenantTransaction, error) {
	tx, err := f.queryTestFake.BeginTenantTransaction(ctx, readOnly)
	if err != nil {
		return nil, err
	}
	base, ok := tx.(*queryTestTx)
	if !ok {
		return nil, errors.New("路由测试替身：未知的暂存事务类型")
	}
	return &routeTestTx{queryTestTx: base, ledger: f.ledger}, nil
}

// routeTestTx 复用既有暂存事务并实现会话账本读写；额外账本只用于观察登录消费与刷新材料。
type routeTestTx struct {
	*queryTestTx
	ledger *routeTestLedgerState
}

var (
	_ ITenantTransaction = (*routeTestTx)(nil)
	_ ISessionLedger     = (*routeTestTx)(nil)
)

// FindLoginConsumption 按租户与登录结果 ID 返回已提交的消费记录副本。
func (t *routeTestTx) FindLoginConsumption(
	_ context.Context,
	tenantKey, loginResultID string,
) (*pb.AdminLoginConsumptionModel, error) {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	value := t.ledger.consumptions[routeTestConsumptionKey(tenantKey, loginResultID)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminLoginConsumptionModel), nil
}

// InsertLoginConsumption 保存登录消费记录，重复消费同一结果 ID 时返回错误。
func (t *routeTestTx) InsertLoginConsumption(
	_ context.Context,
	consumption *pb.AdminLoginConsumptionModel,
) error {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	key := routeTestConsumptionKey(consumption.TenantKey, consumption.LoginResultId)
	if _, exists := t.ledger.consumptions[key]; exists {
		return errors.New("路由测试替身：登录消费记录重复")
	}
	t.ledger.consumptions[key] = proto.Clone(consumption).(*pb.AdminLoginConsumptionModel)
	return nil
}

// InsertSession 把新会话写入暂存状态，ID 重复时返回错误。
func (t *routeTestTx) InsertSession(
	_ context.Context,
	session *pb.AdminSessionModel,
) error {
	if _, exists := t.state.sessions[session.SessionId]; exists {
		return errors.New("路由测试替身：会话 ID 重复")
	}
	t.state.sessions[session.SessionId] = proto.Clone(session).(*pb.AdminSessionModel)
	return nil
}

// FindRefreshHistory 按租户与旧 Refresh 摘要返回历史轮换证明。
func (t *routeTestTx) FindRefreshHistory(
	_ context.Context,
	tenantKey string,
	digest []byte,
) (*pb.AdminRefreshHistoryModel, error) {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	for _, history := range t.ledger.histories {
		if history.TenantKey == tenantKey && bytes.Equal(history.RefreshDigest, digest) {
			return proto.Clone(history).(*pb.AdminRefreshHistoryModel), nil
		}
	}
	return nil, nil
}

// InsertRefreshHistory 追加被轮换旧 Refresh 的历史证明。
func (t *routeTestTx) InsertRefreshHistory(
	_ context.Context,
	history *pb.AdminRefreshHistoryModel,
) error {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	t.ledger.histories = append(t.ledger.histories, proto.Clone(history).(*pb.AdminRefreshHistoryModel))
	return nil
}

// RefreshAttemptUsed 判断同一会话是否已使用过指定刷新尝试 ID。
func (t *routeTestTx) RefreshAttemptUsed(
	_ context.Context,
	tenantKey, sessionID, attemptID string,
) (bool, error) {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	for _, history := range t.ledger.histories {
		if history.TenantKey == tenantKey && history.SessionId == sessionID &&
			history.SupersededByAttemptId == attemptID {
			return true, nil
		}
	}
	return false, nil
}

// FindRefreshRetry 返回同一次刷新尝试的受保护重试材料副本。
func (t *routeTestTx) FindRefreshRetry(
	_ context.Context,
	tenantKey, sessionID, attemptID string,
) (*pb.AdminRefreshRetryModel, error) {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	value := t.ledger.retries[routeTestRetryKey(tenantKey, sessionID, attemptID)]
	if value == nil {
		return nil, nil
	}
	return proto.Clone(value).(*pb.AdminRefreshRetryModel), nil
}

// InsertRefreshRetry 保存刷新重试材料，重复尝试 ID 时返回错误。
func (t *routeTestTx) InsertRefreshRetry(
	_ context.Context,
	retry *pb.AdminRefreshRetryModel,
) error {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	key := routeTestRetryKey(retry.TenantKey, retry.SessionId, retry.RefreshAttemptId)
	if _, exists := t.ledger.retries[key]; exists {
		return errors.New("路由测试替身：刷新尝试已存在")
	}
	t.ledger.retries[key] = proto.Clone(retry).(*pb.AdminRefreshRetryModel)
	return nil
}

// DeleteExpiredRefreshRetries 删除指定会话中逻辑已过期的重试材料。
func (t *routeTestTx) DeleteExpiredRefreshRetries(
	_ context.Context,
	tenantKey, sessionID string,
	at int64,
) error {
	t.ledger.mu.Lock()
	defer t.ledger.mu.Unlock()
	for key, retry := range t.ledger.retries {
		if retry.TenantKey == tenantKey && retry.SessionId == sessionID &&
			retry.LogicalExpiresAt <= at {
			delete(t.ledger.retries, key)
		}
	}
	return nil
}

// routeTestProtector 是进程内刷新重试结果保护替身，只做可逆封装，不连接外部密钥服务。
type routeTestProtector struct{}

var _ IRefreshResultProtector = routeTestProtector{}

// Seal 为刷新重试结果添加可逆测试前缀并返回固定密钥标识。
func (routeTestProtector) Seal(_ context.Context, plaintext []byte) (string, []byte, error) {
	return "route-test-key", append([]byte("route-test:"), plaintext...), nil
}

// Unseal 校验固定密钥标识与测试前缀后返回原始重试数据。
func (routeTestProtector) Unseal(
	_ context.Context,
	keyID string,
	ciphertext []byte,
) ([]byte, error) {
	if keyID != "route-test-key" || !bytes.HasPrefix(ciphertext, []byte("route-test:")) {
		return nil, errors.New("路由测试替身：刷新保护材料不可解封")
	}
	return append([]byte(nil), ciphertext[len("route-test:"):]...), nil
}

// routeTestRequestView 是按原始字符串字段保存已验请求的只读视图替身。
type routeTestRequestView struct {
	method     string
	pathParams map[string]string
	query      url.Values
	hasBody    bool
	body       []byte
	bodyCalls  int
}

var _ handler.IRequestView = (*routeTestRequestView)(nil)

// Method 返回已验 HTTP 方法。
func (v *routeTestRequestView) Method() string { return v.method }

// PathParams 返回已验路径参数。
func (v *routeTestRequestView) PathParams() map[string]string { return v.pathParams }

// Query 返回已验查询参数。
func (v *routeTestRequestView) Query() url.Values { return v.query }

// HasBody 记录并返回是否存在已解密请求体。
func (v *routeTestRequestView) HasBody() bool {
	v.bodyCalls++
	return v.hasBody
}

// Body 记录并返回已解密请求体字节。
func (v *routeTestRequestView) Body() []byte {
	v.bodyCalls++
	return v.body
}

// routeTestEnv 聚合被测模块、真实 gin 路由与进程内事务/目录/时钟替身。
type routeTestEnv struct {
	*queryTestEnv
	module        *Module
	moduleOptions ModuleOptions
	directory     *reviewTestDirectory
	routeFake     *routeTestFake
	responder     *handler.ErrorResponder
	engine        *gin.Engine
	ingressCalls  *int
	tenant        string
}

// routeTestOptions 返回满足模块校验的配置；租户与既有 mutation 测试夹具一致。
func routeTestOptions() Options {
	return Options{
		Feishu: FeishuOptions{
			TenantKey:            mutationTestTenant,
			AppID:                "cli_route_test",
			AppSecretRef:         "env:ROUTE_TEST_APP_SECRET",
			VerificationTokenRef: "env:ROUTE_TEST_VERIFICATION_TOKEN",
			EncryptKeyRef:        "env:ROUTE_TEST_ENCRYPT_KEY",
		},
		Review: reviewTestDefaultOptions(),
	}
}

// routeTestReviewRuntime 返回满足 15 分钟总上限的复核运行参数。
func routeTestReviewRuntime() ReviewRuntimeOptions {
	return ReviewRuntimeOptions{
		InstanceID:        "route-test",
		LeaseDuration:     5*time.Minute + 3*time.Second,
		DueAfter:          time.Minute,
		PersistenceBudget: 5 * time.Millisecond,
		Interval:          30 * time.Second,
	}
}

// routeTestLogger 丢弃测试日志，避免访问日志与错误日志污染定向输出。
func routeTestLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// routeTestSecrets 是仅用于测试的合成飞书密钥。
func routeTestSecrets() FeishuSecrets {
	return FeishuSecrets{
		AppSecret:         "route-test-app-secret",
		VerificationToken: "route-test-verification-token",
		EncryptKey:        "route-test-encrypt-key",
	}
}

// routeTestModuleOptions 以给定依赖构造完整模块选项，供正向装配与负向校验共用。
func routeTestModuleOptions(
	opener ITenantTransactionOpener,
	now func() time.Time,
	directory IDirectory,
	responder *handler.ErrorResponder,
) ModuleOptions {
	return ModuleOptions{
		Options:   routeTestOptions(),
		Opener:    opener,
		Now:       now,
		Directory: directory,
		Protector: routeTestProtector{},
		Alerts:    mutationTestAlertsStub{},
		Secrets:   routeTestSecrets(),
		Review:    routeTestReviewRuntime(),
		Logger:    routeTestLogger(),
		Responder: responder,
	}
}

// newRouteTestEnv 建立真实注册了 BFF 路由的被测模块与 gin 引擎。
func newRouteTestEnv(t *testing.T) *routeTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	base := newQueryTestEnv(t)
	routeFake := &routeTestFake{
		queryTestFake: &queryTestFake{mutationTestFake: base.fake},
		ledger:        newRouteTestLedgerState(),
	}
	directory := &reviewTestDirectory{}
	responder, err := handler.NewErrorResponder(BusinessErrorMapping())
	if err != nil {
		t.Fatalf("handler.NewErrorResponder() error = %v", err)
	}
	options := routeTestModuleOptions(routeFake, base.clock.Now, directory, responder)
	module, err := NewModule(options)
	if err != nil {
		t.Fatalf("NewModule() error = %v", err)
	}
	env := &routeTestEnv{
		queryTestEnv:  base,
		module:        module,
		moduleOptions: options,
		directory:     directory,
		routeFake:     routeFake,
		responder:     responder,
		tenant:        mutationTestTenant,
	}
	calls := 0
	env.ingressCalls = &calls
	engine := gin.New()
	if err := module.RegisterBFF(engine, env.testIngress); err != nil {
		t.Fatalf("Module.RegisterBFF() error = %v", err)
	}
	env.engine = engine
	return env
}

// testIngress 模拟框架 Ingress 的已验证产物写入；测试不绕过注册的路由处理链。
func (e *routeTestEnv) testIngress(c *gin.Context) {
	*e.ingressCalls++
	handler.SetTraceID(c, "route-test-trace")
	data, ok := c.Request.Context().Value(routeTestRequestKey{}).(routeTestIngressData)
	if !ok {
		c.Next()
		return
	}
	if data.view != nil {
		handler.SetRequestView(c, data.view)
	}
	if data.setContext {
		c.Set(_routeTestRequestContextKey, data.rc)
	}
	c.Next()
}

// routeTestRequest 描述一次经实际注册路由发出的进程内请求。
type routeTestRequest struct {
	method    string
	path      string
	params    map[string]string
	query     url.Values
	body      []byte
	token     string
	cookie    string
	purpose   string
	headers   map[string]string
	noView    bool
	noContext bool
	noFence   bool
	noPurpose bool
	custom    handler.IRequestView
}

// routeTestDefaultPurpose 为未显式指定用途的旧用例按注册路由补齐合法已验用途；
// AC-26 与路由失配用例显式设置 purpose/noPurpose，避免以缺失用途推断为 interactive。
func routeTestDefaultPurpose(path string) string {
	switch path {
	case BFFBasePath + "/login":
		return string(ActivityPurposeLogin)
	case BFFBasePath + "/refresh":
		return string(ActivityPurposeRefresh)
	default:
		return string(ActivityPurposeInteractive)
	}
}

// routeTestResponse 是一次进程内路由调用的原始响应。
type routeTestResponse struct {
	status int
	body   []byte
	header http.Header
}

// do 通过实际注册的 gin 引擎执行请求，并注入框架已验请求视图与最小请求上下文。
func (e *routeTestEnv) do(t *testing.T, spec routeTestRequest) routeTestResponse {
	t.Helper()
	target := spec.path
	if len(spec.query) > 0 {
		target += "?" + spec.query.Encode()
	}
	var reader io.Reader
	if spec.body != nil {
		reader = bytes.NewReader(spec.body)
	}
	request := httptest.NewRequest(spec.method, "https://admin.route.test"+target, reader)
	if spec.token != "" {
		request.Header.Set("Authorization", "Bearer "+spec.token)
	}
	if spec.cookie != "" {
		request.Header.Set("Cookie", spec.cookie)
	}
	for name, value := range spec.headers {
		request.Header.Set(name, value)
	}
	var view handler.IRequestView = &routeTestRequestView{
		method:     spec.method,
		pathParams: spec.params,
		query:      spec.query,
		hasBody:    spec.body != nil,
		body:       spec.body,
	}
	if spec.custom != nil {
		view = spec.custom
	}
	if spec.disableView() {
		view = nil
	}
	fence := any(e.fence)
	if spec.noFence {
		fence = nil
	}
	purpose := spec.purpose
	if purpose == "" && !spec.noPurpose {
		purpose = routeTestDefaultPurpose(spec.path)
	}
	data := routeTestIngressData{
		view: view,
		rc: middleware.RequestContext{
			RequestID: "route-test-trace",
			Fence:     fence,
			Purpose:   purpose,
		},
		setContext: !spec.noContext,
	}
	request = request.WithContext(context.WithValue(request.Context(), routeTestRequestKey{}, data))
	recorder := httptest.NewRecorder()
	e.engine.ServeHTTP(recorder, request)
	return routeTestResponse{status: recorder.Code, body: recorder.Body.Bytes(), header: recorder.Header()}
}

func (spec routeTestRequest) disableView() bool { return spec.noView }

// requireBusinessError 断言响应的业务错误码、HTTP 状态与冻结公开兼容消息一致。
func (r routeTestResponse) requireBusinessError(t *testing.T, want pb.ErrorCode, wantHTTP int) {
	t.Helper()
	if r.status != wantHTTP {
		t.Fatalf("HTTP 状态 = %d; want %d; body = %s", r.status, wantHTTP, r.body)
	}
	var envelope struct {
		Code int32  `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(r.body, &envelope); err != nil {
		t.Fatalf("解析业务错误响应失败: %v; body = %s", err, r.body)
	}
	if envelope.Code != int32(want) {
		t.Fatalf("业务错误码 = %d; want %d; body = %s", envelope.Code, want, r.body)
	}
	public, ok := BusinessErrorMapping()[int32(want)]
	if !ok {
		t.Fatalf("BusinessErrorMapping() 缺少 %v 的公开映射", want)
	}
	if envelope.Msg == "" || envelope.Msg != public.Msg {
		t.Fatalf("公开兼容消息 = %q; want %q; body = %s", envelope.Msg, public.Msg, r.body)
	}
	if len(r.header.Get(handler.TRACE_ID_HEADER)) == 0 {
		t.Fatalf("业务错误响应缺少链路响应头 %s", handler.TRACE_ID_HEADER)
	}
}

// requireFrameworkError 断言统一框架错误信封的公开码、状态与消息。
func (r routeTestResponse) requireFrameworkError(
	t *testing.T,
	wantCode packet.ErrorCode,
	wantHTTP int,
	wantMsg string,
) {
	t.Helper()
	if r.status != wantHTTP {
		t.Fatalf("HTTP 状态 = %d; want %d; body = %s", r.status, wantHTTP, r.body)
	}
	var envelope struct {
		Code int32  `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(r.body, &envelope); err != nil {
		t.Fatalf("解析框架错误响应失败: %v; body = %s", err, r.body)
	}
	if envelope.Code != int32(wantCode) || envelope.Msg != wantMsg {
		t.Fatalf("框架错误 = (code=%d,msg=%q); want (code=%d,msg=%q); body = %s",
			envelope.Code, envelope.Msg, int32(wantCode), wantMsg, r.body)
	}
}

// requireSuccess 断言 HTTP 200 并把 ProtoJSON 响应解回生成响应类型。
func (r routeTestResponse) requireSuccess(t *testing.T, dst proto.Message) {
	t.Helper()
	if r.status != http.StatusOK {
		t.Fatalf("HTTP 状态 = %d; want 200; body = %s", r.status, r.body)
	}
	var envelope struct {
		Code int32  `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(r.body, &envelope); err != nil {
		t.Fatalf("解析成功响应失败: %v; body = %s", err, r.body)
	}
	if envelope.Code != 0 || envelope.Msg != "" {
		t.Fatalf("成功响应携带非零业务错误: code=%d msg=%q; body = %s", envelope.Code, envelope.Msg, r.body)
	}
	if dst != nil {
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(r.body, dst); err != nil {
			t.Fatalf("ProtoJSON 解码失败: %v; body = %s", err, r.body)
		}
	}
}

// routeTestCanonicalPath 按 Gin 路径模板与路径参数构造实际请求路径。
func routeTestCanonicalPath(template string, params map[string]string) string {
	path := template
	for name, value := range params {
		path = strings.ReplaceAll(path, ":"+name, value)
	}
	return path
}

// routeTestDefaultParams 返回覆盖两类路径参数的默认合法 ID。
func routeTestDefaultParams() map[string]string {
	return map[string]string{
		"account_id": mutationTestID(4),
		"group_id":   mutationTestID(104),
	}
}

// routeTestListQuery 为三个分页接口返回合法的默认查询；其余路由返回空查询。
func routeTestListQuery(path string) url.Values {
	switch path {
	case BFFBasePath + "/accounts", BFFBasePath + "/role-groups", BFFBasePath + "/audits":
		return url.Values{"page": {"1"}, "page_size": {"20"}}
	default:
		return nil
	}
}

// routeTestRequireStateEqual 逐对象比较已提交状态，确保拒绝没有产生任何写入或审计。
func routeTestRequireStateEqual(t *testing.T, label string, got, want *mutationTestState) {
	t.Helper()
	routeTestDiff := func(kind string, key string) {
		t.Fatalf("%s: 状态发生非预期变化，kind=%s key=%s", label, kind, key)
	}
	if len(got.accounts) != len(want.accounts) {
		routeTestDiff("accounts-len", "")
	}
	for key, value := range want.accounts {
		other, ok := got.accounts[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("accounts", key)
		}
	}
	if len(got.groups) != len(want.groups) {
		routeTestDiff("groups-len", "")
	}
	for key, value := range want.groups {
		other, ok := got.groups[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("groups", key)
		}
	}
	if len(got.permissions) != len(want.permissions) {
		routeTestDiff("permissions-len", "")
	}
	for key, value := range want.permissions {
		other, ok := got.permissions[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("permissions", key)
		}
	}
	if len(got.members) != len(want.members) {
		routeTestDiff("members-len", "")
	}
	for key, value := range want.members {
		other, ok := got.members[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("members", key)
		}
	}
	if len(got.delegates) != len(want.delegates) {
		routeTestDiff("delegates-len", "")
	}
	for key, value := range want.delegates {
		other, ok := got.delegates[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("delegates", key)
		}
	}
	if len(got.sessions) != len(want.sessions) {
		routeTestDiff("sessions-len", "")
	}
	for key, value := range want.sessions {
		other, ok := got.sessions[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("sessions", key)
		}
	}
	if len(got.audits) != len(want.audits) {
		routeTestDiff("audits-len", "")
	}
	for key, value := range want.audits {
		other, ok := got.audits[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("audits", key)
		}
	}
	if len(got.securityStates) != len(want.securityStates) {
		routeTestDiff("securityStates-len", "")
	}
	for key, value := range want.securityStates {
		other, ok := got.securityStates[key]
		if !ok || !proto.Equal(value, other) {
			routeTestDiff("securityStates", key)
		}
	}
}

// routeTestSessionForAccount 返回账号当前唯一的已提交会话；多个时失败以避免误判。
func routeTestSessionForAccount(
	t *testing.T,
	state *mutationTestState,
	accountID string,
) *pb.AdminSessionModel {
	t.Helper()
	var found *pb.AdminSessionModel
	for _, session := range state.sessions {
		if session.AccountId != accountID {
			continue
		}
		if found != nil {
			t.Fatalf("账号 %s 存在多条会话，无法唯一观察", accountID)
		}
		found = session
	}
	if found == nil {
		t.Fatalf("账号 %s 的会话不存在", accountID)
	}
	return found
}

// routeTestAllPermissionStrings 返回按字典序升序的七项权限字符串。
func routeTestAllPermissionStrings() []string {
	values := make([]string, 0, 7)
	for _, permission := range mutationTestAllPermissions() {
		values = append(values, string(permission))
	}
	sort.Strings(values)
	return values
}

// Test_RegisterRoutes_BFF 验证冻结的 BFF v1 二十条路由与 Method+Path 权限表一一对应。
func Test_RegisterRoutes_BFF(t *testing.T) {
	t.Run("[BR-12/AC-33] 二十条注册路由与权限表逐项一致且同路径不同方法各有权限", func(t *testing.T) {
		env := newRouteTestEnv(t)
		registered := env.engine.Routes()
		if len(registered) != 20 {
			t.Fatalf("注册路由数 = %d; want 20", len(registered))
		}
		type wantRoute struct {
			permission Permission
			session    bool
		}
		wants := map[string]wantRoute{
			"POST " + BFFBasePath + "/login":                         {"", false},
			"POST " + BFFBasePath + "/refresh":                       {"", false},
			"POST " + BFFBasePath + "/logout":                        {"", true},
			"GET " + BFFBasePath + "/me":                             {"", true},
			"GET " + BFFBasePath + "/me/permissions":                 {"", true},
			"GET " + BFFBasePath + "/accounts":                       {PermissionViewAccountPermissions, true},
			"GET " + BFFBasePath + "/accounts/:account_id":           {PermissionViewAccountPermissions, true},
			"GET " + BFFBasePath + "/accounts/:account_id/bindings":  {PermissionViewAccountPermissions, true},
			"PUT " + BFFBasePath + "/accounts/:account_id/bindings":  {PermissionAssignAccountPermissions, true},
			"POST " + BFFBasePath + "/accounts/:account_id/enabled":  {PermissionAssignAccountPermissions, true},
			"GET " + BFFBasePath + "/role-groups":                    {PermissionViewRolePermissions, true},
			"POST " + BFFBasePath + "/role-groups":                   {PermissionCreateRolePermissions, true},
			"GET " + BFFBasePath + "/role-groups/:group_id":          {PermissionViewRolePermissions, true},
			"PUT " + BFFBasePath + "/role-groups/:group_id":          {PermissionEditRolePermissions, true},
			"DELETE " + BFFBasePath + "/role-groups/:group_id":       {PermissionDeleteRolePermissions, true},
			"POST " + BFFBasePath + "/role-groups/:group_id/enabled": {PermissionEditRolePermissions, true},
			"POST " + BFFBasePath + "/role-groups/:group_id/copy":    {PermissionCopyRolePermissions, true},
			"PUT " + BFFBasePath + "/role-groups/:group_id/permissions": {
				PermissionEditRolePermissions, true,
			},
			// 「谁可分配」名单仅有效超管可维护，不属于七项普通权限，由写入用例在生效边界裁决。
			"PUT " + BFFBasePath + "/role-groups/:group_id/delegates": {"", true},
			"GET " + BFFBasePath + "/audits":                          {PermissionViewAccountPermissions, true},
		}
		table := BFFRoutePermissions()
		if len(table) != len(wants) {
			t.Fatalf("权限表条目数 = %d; want %d", len(table), len(wants))
		}
		seen := make(map[string]BFFRoutePermission, len(table))
		for _, entry := range table {
			key := entry.Method + " " + entry.Path
			if _, duplicate := seen[key]; duplicate {
				t.Fatalf("权限表出现重复的 Method+Path: %s", key)
			}
			if _, ok := wants[key]; !ok {
				t.Fatalf("权限表出现未登记的路由: %s", key)
			}
			seen[key] = entry
			if entry.Permission != "" && !isKnownMutationPermission(entry.Permission) {
				t.Fatalf("路由 %s 的权限标识未登记: %q", key, entry.Permission)
			}
		}
		for _, route := range registered {
			key := route.Method + " " + route.Path
			want, ok := wants[key]
			if !ok {
				t.Fatalf("注册了冻结路由表之外的路由: %s", key)
			}
			entry, ok := seen[key]
			if !ok {
				t.Fatalf("注册路由 %s 未出现在权限表", key)
			}
			if entry.Permission != want.permission || entry.RequiresSession != want.session {
				t.Fatalf("路由 %s 权限表 = (%q,session=%v); want (%q,session=%v)",
					key, entry.Permission, entry.RequiresSession, want.permission, want.session)
			}
			delete(seen, key)
		}
		if len(seen) != 0 {
			t.Fatalf("权限表存在未注册的路由: %v", seen)
		}
		// 返回副本，调用方修改不会污染注册所用权限表。
		table[0].Permission = PermissionDeleteRolePermissions
		if BFFRoutePermissions()[0].Permission != "" {
			t.Fatal("BFFRoutePermissions() 返回了共享可变权限表")
		}
	})

	t.Run("[BR-22/AC-57] 空依赖或非法回调路径拒绝注册且不挂载路由", func(t *testing.T) {
		env := newRouteTestEnv(t)
		if err := env.module.RegisterBFF(nil, env.testIngress); err == nil {
			t.Fatal("RegisterBFF(nil, ingress) error = nil; want 注册期错误")
		}
		if err := env.module.RegisterBFF(gin.New(), nil); err == nil {
			t.Fatal("RegisterBFF(engine, nil) error = nil; want 注册期错误")
		}
		if err := env.module.RegisterFeishu(nil, eventTestPath); err == nil {
			t.Fatal("RegisterFeishu(nil, path) error = nil; want 注册期错误")
		}
		for _, path := range []string{
			"",
			"feishu/events",
			"/",
			"/feishu/:event",
			"/feishu/*path",
			BFFBasePath,
			BFFBasePath + "/login",
		} {
			if err := env.module.RegisterFeishu(gin.New(), path); err == nil {
				t.Fatalf("RegisterFeishu(engine, %q) error = nil; want 注册期错误", path)
			}
		}
	})
}

// Test_BFFRoute_GateAndView 验证所有 BFF 路由都经过 BFF 安全门且只接受已验视图。
func Test_BFFRoute_GateAndView(t *testing.T) {
	table := BFFRoutePermissions()
	t.Run("[BR-19/AC-50][BR-09/AC-53] 每条入口缺栅栏均拒绝且不产生副作用", func(t *testing.T) {
		env := newRouteTestEnv(t)
		for _, route := range table {
			params := routeTestDefaultParams()
			path := routeTestCanonicalPath(route.Path, params)
			body := []byte(nil)
			if route.Method == http.MethodPost || route.Method == http.MethodPut {
				body = []byte(`{}`)
			}
			before := env.current()
			beforeCalls := *env.ingressCalls
			response := env.do(t, routeTestRequest{
				method:  route.Method,
				path:    path,
				params:  params,
				query:   routeTestListQuery(route.Path),
				body:    body,
				token:   mutationTestOperatorTok,
				noFence: true,
			})
			response.requireBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
			if *env.ingressCalls != beforeCalls+1 {
				t.Fatalf("%s %s 未经过注册的 BFF 入口中间件", route.Method, route.Path)
			}
			routeTestRequireStateEqual(t, route.Method+" "+route.Path, env.current(), before)
		}
	})

	t.Run("[BR-19/AC-50] 缺少请求上下文同样按安全状态不可用拒绝", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method:    http.MethodGet,
			path:      BFFBasePath + "/accounts",
			params:    map[string]string{},
			query:     routeTestListQuery(BFFBasePath + "/accounts"),
			token:     mutationTestOperatorTok,
			noContext: true,
		})
		response.requireBusinessError(t, pb.ErrorCode_SECURITY_UNAVAILABLE, http.StatusServiceUnavailable)
		routeTestRequireStateEqual(t, "缺少请求上下文", env.current(), before)
	})

	t.Run("[BR-22/AC-57] 缺少已验请求视图不进入任何业务处理器", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/accounts",
			params: map[string]string{},
			query:  routeTestListQuery(BFFBasePath + "/accounts"),
			token:  mutationTestOperatorTok,
			noView: true,
		})
		response.requireFrameworkError(t, packet.ErrorCode_INTERNAL, http.StatusInternalServerError, "请求上下文无效")
		routeTestRequireStateEqual(t, "缺少已验视图", env.current(), before)
	})
}

// Test_BFFRoute_Authentication 验证每个需要会话的入口都按 Authorization Bearer 认证且错误码可区分。
func Test_BFFRoute_Authentication(t *testing.T) {
	t.Run("[BR-20/AC-53] 无 Bearer 或仅 Cookie 时所有会话入口统一拒绝且不写业务", func(t *testing.T) {
		env := newRouteTestEnv(t)
		for _, route := range BFFRoutePermissions() {
			if !route.RequiresSession {
				continue
			}
			params := routeTestDefaultParams()
			body := []byte(nil)
			if route.Method == http.MethodPost || route.Method == http.MethodPut {
				body = []byte(`{}`)
			}
			for _, spec := range []routeTestRequest{
				{
					method: route.Method,
					path:   routeTestCanonicalPath(route.Path, params),
					params: params,
					query:  routeTestListQuery(route.Path),
					body:   body,
				},
				{
					method: route.Method,
					path:   routeTestCanonicalPath(route.Path, params),
					params: params,
					query:  routeTestListQuery(route.Path),
					body:   body,
					cookie: "access_token=" + mutationTestOperatorTok,
				},
			} {
				before := env.current()
				response := env.do(t, spec)
				response.requireBusinessError(t, pb.ErrorCode_INVALID_CREDENTIAL, http.StatusUnauthorized)
				routeTestRequireStateEqual(t, route.Method+" "+route.Path, env.current(), before)
			}
		}
	})

	t.Run("[BR-09/AC-23] Access 滑动窗口过期仅返回可恢复 TOKEN_EXPIRED 且无写入或成功审计", func(t *testing.T) {
		env := newRouteTestEnv(t)
		session := routeTestSessionForAccount(t, env.current(), mutationTestID(1))
		updated := proto.Clone(session).(*pb.AdminSessionModel)
		updated.AccessExpiresAt = mutationTestNow().Add(-time.Second).UnixMicro()
		env.updateState(func(state *mutationTestState) {
			state.sessions[session.SessionId] = updated
		})
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path:   routeTestCanonicalPath(BFFBasePath+"/accounts/:account_id/bindings", routeTestDefaultParams()),
			params: routeTestDefaultParams(),
			body:   []byte(`{"binding_version":1,"add_group_ids":["` + mutationTestID(104) + `"]}`),
			token:  mutationTestOperatorTok,
		})
		response.requireBusinessError(t, pb.ErrorCode_TOKEN_EXPIRED, http.StatusUnauthorized)
		routeTestRequireStateEqual(t, "Access 过期", env.current(), before)
	})

	t.Run("[BR-07/AC-16][BR-03/AC-07] 账号人工禁用与资格不可核验分别映射", func(t *testing.T) {
		env := newRouteTestEnv(t)
		env.setAccountField(mutationTestID(1), func(account *pb.AdminAccountModel) {
			account.ManuallyDisabled = true
		})
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/me",
			params: map[string]string{},
			token:  mutationTestOperatorTok,
		})
		response.requireBusinessError(t, pb.ErrorCode_ACCOUNT_DISABLED, http.StatusUnauthorized)
		routeTestRequireStateEqual(t, "账号禁用", env.current(), before)

		stale := newRouteTestEnv(t)
		stale.setAccountField(mutationTestID(1), func(account *pb.AdminAccountModel) {
			account.LastVerifiedAt = mutationTestNow().Add(-16 * time.Minute).UnixMicro()
		})
		beforeStale := stale.current()
		staleResponse := stale.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/me",
			params: map[string]string{},
			token:  mutationTestOperatorTok,
		})
		staleResponse.requireBusinessError(t, pb.ErrorCode_QUALIFICATION_UNAVAILABLE, http.StatusServiceUnavailable)
		routeTestRequireStateEqual(t, "资格不可核验", stale.current(), beforeStale)
	})
}

// Test_BFFRoute_Permissions 验证 Method+Path 权限表在生效入口上强制，未授权不产生业务副作用。
func Test_BFFRoute_Permissions(t *testing.T) {
	t.Run("[BR-12/AC-33] 缺少路由所需权限的每个方法均 403 且不改状态", func(t *testing.T) {
		for _, route := range BFFRoutePermissions() {
			if route.Permission == "" {
				continue
			}
			route := route
			t.Run("[BR-12/AC-33] 缺权限 "+route.Method+" "+route.Path, func(t *testing.T) {
				env := newRouteTestEnv(t)
				kept := make([]Permission, 0, 7)
				for _, permission := range mutationTestAllPermissions() {
					if permission != route.Permission {
						kept = append(kept, permission)
					}
				}
				env.setGroupPermissions(mutationTestID(102), kept...)
				params := routeTestDefaultParams()
				body := []byte(nil)
				var query url.Values
				if route.Method == http.MethodPost || route.Method == http.MethodPut {
					body = []byte(`{}`)
				}
				if route.Method == http.MethodGet {
					query = routeTestListQuery(route.Path)
				}
				before := env.current()
				response := env.do(t, routeTestRequest{
					method: route.Method,
					path:   routeTestCanonicalPath(route.Path, params),
					params: params,
					query:  query,
					body:   body,
					token:  mutationTestOperatorTok,
				})
				response.requireBusinessError(t, pb.ErrorCode_FORBIDDEN, http.StatusForbidden)
				routeTestRequireStateEqual(t, route.Method+" "+route.Path, env.current(), before)
			})
		}
	})

	t.Run("[BR-12/AC-33] 同注册路径 GET 与 PUT 分别要求查看和编辑权限", func(t *testing.T) {
		env := newRouteTestEnv(t)
		env.removeGroupPermissions(mutationTestID(104))
		env.setGroupPermissions(mutationTestID(102), PermissionEditRolePermissions)
		path := routeTestCanonicalPath(BFFBasePath+"/role-groups/:group_id", map[string]string{
			"group_id": mutationTestID(104),
		})
		params := map[string]string{"group_id": mutationTestID(104)}

		getResponse := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   path,
			params: params,
			token:  mutationTestOperatorTok,
		})
		getResponse.requireBusinessError(t, pb.ErrorCode_FORBIDDEN, http.StatusForbidden)

		before := env.current()
		putResponse := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path:   path,
			params: params,
			body:   []byte(`{"name":"仅编辑权限改名"}`),
			token:  mutationTestOperatorTok,
		})
		var response pb.AdminUpdateRoleGroupRsp
		putResponse.requireSuccess(t, &response)
		after := env.current()
		if after.groups[mutationTestID(104)].Name != "仅编辑权限改名" {
			t.Fatalf("PUT 后组名 = %q; want 仅编辑权限改名", after.groups[mutationTestID(104)].Name)
		}
		if len(after.audits) != len(before.audits)+1 {
			t.Fatalf("成功编辑后审计数 = %d; want %d", len(after.audits), len(before.audits)+1)
		}
	})

	t.Run("[BR-16/AC-44] 名单维护仅超管可用，普通管理员 403 且无副作用", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id/delegates",
				map[string]string{"group_id": mutationTestID(103)},
			),
			params: map[string]string{"group_id": mutationTestID(103)},
			body:   []byte(`{"delegation_version":1,"delegate_account_ids":[]}`),
			token:  mutationTestOperatorTok,
		})
		response.requireBusinessError(t, pb.ErrorCode_FORBIDDEN, http.StatusForbidden)
		routeTestRequireStateEqual(t, "非超管维护名单", env.current(), before)
	})
}

// Test_BFFRoute_Parameters 验证路径/查询/请求体适配按冻结语义校验且拒绝时无写入。
func Test_BFFRoute_Parameters(t *testing.T) {
	t.Run("[BR-12/AC-49][BR-22/AC-57] 分页缺省、边界与非法输入均按 INVALID_REQUEST 处理", func(t *testing.T) {
		env := newRouteTestEnv(t)
		validCases := []struct {
			name     string
			query    url.Values
			wantPage int32
			wantSize int32
		}{
			{name: "缺省分页", query: nil, wantPage: 1, wantSize: 20},
			{name: "零值按缺省归一", query: url.Values{"page": {"0"}, "page_size": {"0"}}, wantPage: 1, wantSize: 20},
			{name: "最大页大小", query: url.Values{"page": {"1"}, "page_size": {"100"}}, wantPage: 1, wantSize: 100},
			{name: "越界页为空", query: url.Values{"page": {"9999"}, "page_size": {"100"}}, wantPage: 9999, wantSize: 100},
		}
		for _, testCase := range validCases {
			t.Run("[BR-12/AC-49][BR-22/AC-57] "+testCase.name, func(t *testing.T) {
				response := env.do(t, routeTestRequest{
					method: http.MethodGet,
					path:   BFFBasePath + "/accounts",
					params: map[string]string{},
					query:  testCase.query,
					token:  mutationTestOperatorTok,
				})
				var decoded pb.AdminListAccountsRsp
				response.requireSuccess(t, &decoded)
				if decoded.Page != testCase.wantPage || decoded.PageSize != testCase.wantSize {
					t.Fatalf("分页响应 = (page=%d,size=%d); want (%d,%d)",
						decoded.Page, decoded.PageSize, testCase.wantPage, testCase.wantSize)
				}
				if testCase.wantPage == 9999 && len(decoded.Items) != 0 {
					t.Fatalf("越界页 items 数 = %d; want 0", len(decoded.Items))
				}
				if decoded.Total != 7 {
					t.Fatalf("total = %d; want 7", decoded.Total)
				}
			})
		}
		invalidCases := []struct {
			name  string
			path  string
			query url.Values
		}{
			{name: "负数页码", path: BFFBasePath + "/accounts", query: url.Values{"page": {"-1"}}},
			{name: "超限页大小", path: BFFBasePath + "/accounts", query: url.Values{"page_size": {"101"}}},
			{name: "负数页大小", path: BFFBasePath + "/accounts", query: url.Values{"page_size": {"-1"}}},
			{name: "非数字页码", path: BFFBasePath + "/accounts", query: url.Values{"page": {"abc"}}},
			{name: "空字符串页码", path: BFFBasePath + "/accounts", query: url.Values{"page": {""}}},
			{name: "重复页码", path: BFFBasePath + "/accounts", query: url.Values{"page": {"1", "2"}}},
			{name: "未知查询字段", path: BFFBasePath + "/accounts", query: url.Values{"filter": {"x"}}},
			{name: "驼峰别名", path: BFFBasePath + "/accounts", query: url.Values{"pageSize": {"10"}}},
			{name: "角色组页大小越界", path: BFFBasePath + "/role-groups", query: url.Values{"page_size": {"101"}}},
			{name: "审计页页码为负", path: BFFBasePath + "/audits", query: url.Values{"page": {"-2"}}},
			{name: "非分页接口携带查询", path: BFFBasePath + "/me", query: url.Values{"foo": {"bar"}}},
		}
		for _, testCase := range invalidCases {
			t.Run("[BR-12/AC-49][BR-22/AC-57] "+testCase.name, func(t *testing.T) {
				before := env.current()
				response := env.do(t, routeTestRequest{
					method: http.MethodGet,
					path:   testCase.path,
					params: map[string]string{},
					query:  testCase.query,
					token:  mutationTestOperatorTok,
				})
				response.requireBusinessError(t, pb.ErrorCode_INVALID_REQUEST, http.StatusBadRequest)
				routeTestRequireStateEqual(t, testCase.name, env.current(), before)
			})
		}
	})

	t.Run("[BR-22/AC-57] 非法路径参数不进入业务且不写状态", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/accounts/not-a-hex-id",
			params: map[string]string{"account_id": "not-a-hex-id"},
			token:  mutationTestOperatorTok,
		})
		response.requireBusinessError(t, pb.ErrorCode_INVALID_REQUEST, http.StatusBadRequest)
		routeTestRequireStateEqual(t, "非法路径参数", env.current(), before)
	})

	t.Run("[BR-22/AC-57] 路径参数覆盖请求体中的同名伪造字段", func(t *testing.T) {
		env := newRouteTestEnv(t)
		pathAccountID := mutationTestID(3)
		forgedAccountID := mutationTestID(4)
		response := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id/enabled",
				map[string]string{"account_id": pathAccountID},
			),
			params: map[string]string{"account_id": pathAccountID},
			body: []byte(`{"account_id":"` + forgedAccountID +
				`","enabled":false}`),
			token: mutationTestOperatorTok,
		})
		var decoded pb.AdminSetAccountEnabledRsp
		response.requireSuccess(t, &decoded)
		after := env.current()
		if !after.accounts[pathAccountID].ManuallyDisabled {
			t.Fatalf("路径目标账号 %s 未被禁用", pathAccountID)
		}
		if after.accounts[forgedAccountID].ManuallyDisabled {
			t.Fatalf("请求体伪造账号 %s 被错误禁用", forgedAccountID)
		}
	})

	t.Run("[BR-22/AC-57] GET 绑定不读取请求体与 Body", func(t *testing.T) {
		env := newRouteTestEnv(t)
		view := &routeTestRequestView{
			method:     http.MethodGet,
			pathParams: map[string]string{},
			hasBody:    true,
			body:       []byte(`{"not":"used"}`),
		}
		response := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/me",
			params: map[string]string{},
			token:  mutationTestOperatorTok,
			custom: view,
		})
		var decoded pb.AdminProfileRsp
		response.requireSuccess(t, &decoded)
		if view.bodyCalls != 0 {
			t.Fatalf("GET 绑定读取了 %d 次请求体；期望 0", view.bodyCalls)
		}
	})

	t.Run("[BR-22/AC-57] 请求体类型错误由统一框架错误拒绝且不回显输入", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/role-groups",
			params: map[string]string{},
			body:   []byte(`{"name":12345,"permission_ids":["view_role_permissions"]}`),
			token:  mutationTestOperatorTok,
		})
		response.requireFrameworkError(t, packet.ErrorCode_UNKNOWN, http.StatusBadRequest, "请求参数不合法")
		if strings.Contains(string(response.body), "12345") {
			t.Fatalf("框架错误响应回显了输入内容: %s", response.body)
		}
		routeTestRequireStateEqual(t, "请求体类型错误", env.current(), before)
	})

	t.Run("[BR-22/AC-57] 未注册方法不落入同路径的其他方法处理器", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodPatch,
			path:   BFFBasePath + "/role-groups",
			params: map[string]string{},
			token:  mutationTestOperatorTok,
		})
		if response.status == http.StatusOK {
			t.Fatalf("PATCH /role-groups 不应成功: status=%d body=%s", response.status, response.body)
		}
		routeTestRequireStateEqual(t, "未注册方法", env.current(), before)
	})
}

// Test_BFFRoute_ErrorMapping 验证各业务拒绝按统一映射输出固定公开消息且无副作用。
func Test_BFFRoute_ErrorMapping(t *testing.T) {
	t.Run("[BR-17/AC-46] 版本冲突、资源不存在与参数无效保持各自错误码", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		conflict := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id/bindings",
				map[string]string{"account_id": mutationTestID(3)},
			),
			params: map[string]string{"account_id": mutationTestID(3)},
			body:   []byte(`{"binding_version":99,"add_group_ids":[],"remove_group_ids":[]}`),
			token:  mutationTestOperatorTok,
		})
		conflict.requireBusinessError(t, pb.ErrorCode_VERSION_CONFLICT, http.StatusConflict)
		routeTestRequireStateEqual(t, "版本冲突", env.current(), before)

		notFound := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id",
				map[string]string{"account_id": "ffffffffffffffffffffffffffffffff"},
			),
			params: map[string]string{"account_id": "ffffffffffffffffffffffffffffffff"},
			token:  mutationTestOperatorTok,
		})
		notFound.requireBusinessError(t, pb.ErrorCode_RESOURCE_NOT_FOUND, http.StatusNotFound)
		routeTestRequireStateEqual(t, "资源不存在", env.current(), before)

		invalid := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/accounts",
			params: map[string]string{},
			query:  url.Values{"page": {"-1"}},
			token:  mutationTestOperatorTok,
		})
		invalid.requireBusinessError(t, pb.ErrorCode_INVALID_REQUEST, http.StatusBadRequest)
		routeTestRequireStateEqual(t, "参数无效", env.current(), before)
	})

	t.Run("[BR-12/AC-33] 缺管理权限统一为 FORBIDDEN 且不泄露所需权限", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/accounts",
			params: map[string]string{},
			query:  routeTestListQuery(BFFBasePath + "/accounts"),
			token:  mutationTestLimitedToken(),
		})
		response.requireBusinessError(t, pb.ErrorCode_FORBIDDEN, http.StatusForbidden)
		if strings.Contains(string(response.body), "view_account_permissions") {
			t.Fatalf("403 响应泄露了所需权限标识: %s", response.body)
		}
		routeTestRequireStateEqual(t, "缺管理权限", env.current(), before)
	})

	t.Run("[BR-09/AC-23] TOKEN_EXPIRED 之外的安全拒绝保持可区分且不重放业务", func(t *testing.T) {
		mapping := BusinessErrorMapping()
		wantCodes := map[int32]int{
			int32(pb.ErrorCode_TOKEN_EXPIRED):              http.StatusUnauthorized,
			int32(pb.ErrorCode_INVALID_CREDENTIAL):         http.StatusUnauthorized,
			int32(pb.ErrorCode_FORBIDDEN):                  http.StatusForbidden,
			int32(pb.ErrorCode_QUALIFICATION_UNAVAILABLE):  http.StatusServiceUnavailable,
			int32(pb.ErrorCode_VERSION_CONFLICT):           http.StatusConflict,
			int32(pb.ErrorCode_REFRESH_RETRY_REJECTED):     http.StatusConflict,
			int32(pb.ErrorCode_SECURITY_UNAVAILABLE):       http.StatusServiceUnavailable,
			int32(pb.ErrorCode_INVALID_REQUEST):            http.StatusBadRequest,
			int32(pb.ErrorCode_ACCOUNT_DISABLED):           http.StatusUnauthorized,
			int32(pb.ErrorCode_LOGIN_DECLARATION_REJECTED): http.StatusUnauthorized,
			int32(pb.ErrorCode_RESOURCE_NOT_FOUND):         http.StatusNotFound,
			int32(pb.ErrorCode_INTERNAL):                   http.StatusInternalServerError,
			int32(pb.ErrorCode_REFRESH_REUSED):             http.StatusUnauthorized,
		}
		if len(mapping) != len(wantCodes) {
			t.Fatalf("BusinessErrorMapping() 条目数 = %d; want %d", len(mapping), len(wantCodes))
		}
		for code, status := range wantCodes {
			public, ok := mapping[code]
			if !ok {
				t.Fatalf("BusinessErrorMapping() 缺少错误码 %d", code)
			}
			if public.HTTPStatus != status {
				t.Fatalf("错误码 %d HTTP 状态 = %d; want %d", code, public.HTTPStatus, status)
			}
			if strings.TrimSpace(public.Msg) == "" {
				t.Fatalf("错误码 %d 公开消息为空", code)
			}
			if strings.Contains(public.Msg, "error") || strings.Contains(public.Msg, "err:") {
				t.Fatalf("错误码 %d 公开消息含内部诊断: %q", code, public.Msg)
			}
		}
		if _, exists := mapping[0]; exists {
			t.Fatal("BusinessErrorMapping() 不得包含成功码 0")
		}
		if _, exists := mapping[int32(pb.ErrorCode_UNSPECIFIED)]; exists {
			t.Fatal("BusinessErrorMapping() 不得包含 UNSPECIFIED")
		}
	})
}

// Test_BFFRoute_LoginAndRefresh 验证登录声明、单次消费与刷新轮换/重试/重用均经真实路由。
func Test_BFFRoute_LoginAndRefresh(t *testing.T) {
	loginBody := func(tenantKey, unionID, loginResultID string, authenticatedAt int64) []byte {
		body, err := json.Marshal(map[string]any{
			"tenant_key":       tenantKey,
			"union_id":         unionID,
			"login_result_id":  loginResultID,
			"authenticated_at": authenticatedAt,
		})
		if err != nil {
			t.Fatalf("序列化登录请求失败: %v", err)
		}
		return body
	}

	t.Run("[BR-01/AC-05] 声明租户、身份、认证时刻与结果 ID 无效时拒绝且不消费声明", func(t *testing.T) {
		env := newRouteTestEnv(t)
		now := mutationTestNow()
		cases := []struct {
			name string
			body []byte
		}{
			{
				name: "错误租户",
				body: loginBody("tenant-other", "on_route_login", "login-route-bad-1", now.Add(-time.Second).Unix()),
			},
			{
				name: "空 union_id",
				body: loginBody(mutationTestTenant, "", "login-route-bad-2", now.Add(-time.Second).Unix()),
			},
			{
				name: "空登录结果 ID",
				body: loginBody(mutationTestTenant, "on_route_login", "", now.Add(-time.Second).Unix()),
			},
			{
				name: "认证时刻过早",
				body: loginBody(mutationTestTenant, "on_route_login", "login-route-bad-3", now.Add(-61*time.Second).Unix()),
			},
			{
				name: "认证时刻过晚",
				body: loginBody(mutationTestTenant, "on_route_login", "login-route-bad-4", now.Add(6*time.Second).Unix()),
			},
			{
				name: "零认证时刻",
				body: loginBody(mutationTestTenant, "on_route_login", "login-route-bad-5", 0),
			},
			{
				name: "登录结果 ID 超长",
				body: loginBody(
					mutationTestTenant,
					"on_route_login",
					strings.Repeat("r", 129),
					now.Add(-time.Second).Unix(),
				),
			},
		}
		for _, testCase := range cases {
			t.Run("[BR-01/AC-05] "+testCase.name, func(t *testing.T) {
				before := env.current()
				beforeDirectory := env.directory.total()
				response := env.do(t, routeTestRequest{
					method: http.MethodPost,
					path:   BFFBasePath + "/login",
					params: map[string]string{},
					body:   testCase.body,
				})
				response.requireBusinessError(t, pb.ErrorCode_LOGIN_DECLARATION_REJECTED, http.StatusUnauthorized)
				routeTestRequireStateEqual(t, testCase.name, env.current(), before)
				if env.directory.total() != beforeDirectory {
					t.Fatalf("无效登录声明触发了 %d 次目录查询", env.directory.total()-beforeDirectory)
				}
			})
		}
	})

	t.Run("[BR-01/AC-01] 合法登录建立会话并只消费一次登录结果 ID", func(t *testing.T) {
		env := newRouteTestEnv(t)
		now := mutationTestNow()
		body := loginBody(
			mutationTestTenant,
			"on_route_login",
			"login-route-success-1",
			now.Add(-time.Second).Unix(),
		)
		beforeSessions := len(env.current().sessions)
		response := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/login",
			params: map[string]string{},
			body:   body,
		})
		var decoded pb.AdminLoginRsp
		response.requireSuccess(t, &decoded)
		if decoded.AccessToken == "" || decoded.RefreshToken == "" || decoded.SessionId == "" {
			t.Fatalf("登录响应缺少凭证或会话: %+v", &decoded)
		}
		if !isOpaqueHexID(decoded.SessionId) {
			t.Fatalf("login session_id = %q; want 32 位小写十六进制", decoded.SessionId)
		}
		wantAccessExpiry := now.Add(30 * time.Minute).Unix()
		if decoded.AccessTokenExpiresAt != wantAccessExpiry {
			t.Fatalf("access_token_expires_at = %d; want %d", decoded.AccessTokenExpiresAt, wantAccessExpiry)
		}
		if decoded.LastQualifiedActivityAt != now.Unix() {
			t.Fatalf("last_qualified_activity_at = %d; want %d", decoded.LastQualifiedActivityAt, now.Unix())
		}
		if decoded.AbsoluteExpiresAt != now.Add(7*24*time.Hour).Unix() {
			t.Fatalf("absolute_expires_at = %d; want %d",
				decoded.AbsoluteExpiresAt, now.Add(7*24*time.Hour).Unix())
		}
		after := env.current()
		if len(after.sessions) != beforeSessions+1 {
			t.Fatalf("登录后会话数 = %d; want %d", len(after.sessions), beforeSessions+1)
		}
		if _, exists := after.sessions[decoded.SessionId]; !exists {
			t.Fatalf("登录响应会话 %s 未提交到账本", decoded.SessionId)
		}
		if env.directory.total() != 1 {
			t.Fatalf("合法登录调用目录次数 = %d; want 1", env.directory.total())
		}

		beforeReplay := env.current()
		replay := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/login",
			params: map[string]string{},
			body:   body,
		})
		replay.requireBusinessError(t, pb.ErrorCode_LOGIN_DECLARATION_REJECTED, http.StatusUnauthorized)
		routeTestRequireStateEqual(t, "登录结果重放", env.current(), beforeReplay)
		if env.directory.total() != 1 {
			t.Fatalf("已消费登录结果重放仍查询目录: got %d 次; want 1", env.directory.total())
		}
	})

	t.Run("[BR-10/AC-28][BR-10/AC-29][BR-10/AC-30] 刷新无效凭证、缺失尝试 ID 与合法轮换均按契约映射", func(t *testing.T) {
		env := newRouteTestEnv(t)
		refreshBody := func(token, attempt string) []byte {
			body, err := json.Marshal(map[string]any{
				"refresh_token":      token,
				"refresh_attempt_id": attempt,
			})
			if err != nil {
				t.Fatalf("序列化刷新请求失败: %v", err)
			}
			return body
		}
		unknownToken := mutationTestToken(0x77)
		baseBefore := env.current()
		unknown := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody(unknownToken, "attempt-unknown"),
		})
		unknown.requireBusinessError(t, pb.ErrorCode_INVALID_CREDENTIAL, http.StatusUnauthorized)
		routeTestRequireStateEqual(t, "未知刷新凭证", env.current(), baseBefore)

		malformed := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody("short", "attempt-short"),
		})
		malformed.requireBusinessError(t, pb.ErrorCode_INVALID_CREDENTIAL, http.StatusUnauthorized)
		routeTestRequireStateEqual(t, "格式错误刷新凭证", env.current(), baseBefore)

		// 既有 mutation 夹具的 Refresh 摘要固定为 refresh-<access token>。
		oldRefreshToken := "refresh-" + mutationTestOperatorTok
		missingAttempt := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody(oldRefreshToken, ""),
		})
		missingAttempt.requireBusinessError(t, pb.ErrorCode_INVALID_REQUEST, http.StatusBadRequest)
		routeTestRequireStateEqual(t, "缺失刷新尝试 ID", env.current(), baseBefore)

		sessionID := routeTestSessionForAccount(t, env.current(), mutationTestID(1)).SessionId
		success := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody(oldRefreshToken, "attempt-route-1"),
		})
		var rotated pb.AdminRefreshRsp
		success.requireSuccess(t, &rotated)
		if rotated.AccessToken == "" || rotated.RefreshToken == "" || rotated.SessionId != sessionID ||
			rotated.RefreshAttemptId != "attempt-route-1" {
			t.Fatalf("刷新响应字段不完整: %+v", &rotated)
		}
		afterRotate := env.current()
		rotatedSession := afterRotate.sessions[sessionID]
		if rotatedSession == nil ||
			!bytes.Equal(rotatedSession.CurrentRefreshDigest, sessionTokenDigest(rotated.RefreshToken)) {
			t.Fatalf("刷新后会话未绑定新 Refresh 摘要")
		}
		if rotated.AbsoluteExpiresAt != time.UnixMicro(rotatedSession.AbsoluteExpiresAt).Unix() {
			t.Fatalf("absolute_expires_at = %d; want %d",
				rotated.AbsoluteExpiresAt, time.UnixMicro(rotatedSession.AbsoluteExpiresAt).Unix())
		}

		// 同一旧 Refresh + 同一尝试 ID 在窗口内取回同一结果。
		retry := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody(oldRefreshToken, "attempt-route-1"),
		})
		var replayed pb.AdminRefreshRsp
		retry.requireSuccess(t, &replayed)
		if replayed.AccessToken != rotated.AccessToken || replayed.RefreshToken != rotated.RefreshToken {
			t.Fatalf("同尝试重试返回了不同凭证: got(%q,%q) want(%q,%q)",
				replayed.AccessToken, replayed.RefreshToken, rotated.AccessToken, rotated.RefreshToken)
		}

		// 窗口内旧 Refresh 携带不同尝试 ID 只拒绝，不吊销会话。
		beforeConflict := env.current()
		conflict := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody(oldRefreshToken, "attempt-route-other"),
		})
		conflict.requireBusinessError(t, pb.ErrorCode_REFRESH_RETRY_REJECTED, http.StatusConflict)
		routeTestRequireStateEqual(t, "刷新重试冲突", env.current(), beforeConflict)

		// 窗口外旧 Refresh 重用吊销对应会话并返回 REFRESH_REUSED。
		env.clock.Advance(4 * time.Second)
		reused := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/refresh",
			params: map[string]string{},
			body:   refreshBody(oldRefreshToken, "attempt-route-reuse"),
		})
		reused.requireBusinessError(t, pb.ErrorCode_REFRESH_REUSED, http.StatusUnauthorized)
		afterReuse := env.current()
		if afterReuse.sessions[sessionID] == nil || afterReuse.sessions[sessionID].RevokedAt == 0 {
			t.Fatalf("窗口外 Refresh 重用未吊销会话 %s", sessionID)
		}
	})
}

// Test_BFFRoute_ActivityPurpose 验证已验签名 purpose 是活动记账唯一来源，并按注册路由匹配。
func Test_BFFRoute_ActivityPurpose(t *testing.T) {
	operatorID := mutationTestID(1)
	loginBody := func(t *testing.T) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"tenant_key":       mutationTestTenant,
			"union_id":         "on_route_purpose",
			"login_result_id":  "login-route-purpose-1",
			"authenticated_at": mutationTestNow().Add(-time.Second).Unix(),
		})
		if err != nil {
			t.Fatalf("序列化登录请求失败: %v", err)
		}
		return body
	}
	enabledBody := []byte(`{"enabled":false}`)
	enabledPath := routeTestCanonicalPath(
		BFFBasePath+"/accounts/:account_id/enabled",
		map[string]string{"account_id": mutationTestID(4)},
	)
	enabledParams := map[string]string{"account_id": mutationTestID(4)}
	refreshToken := "refresh-" + mutationTestOperatorTok
	refreshBody, err := json.Marshal(map[string]any{
		"refresh_token":      refreshToken,
		"refresh_attempt_id": "attempt-ac26-refresh",
	})
	if err != nil {
		t.Fatalf("序列化刷新请求失败: %v", err)
	}
	unchanged := func(t *testing.T, _ *routeTestEnv, before, after *mutationTestState) {
		t.Helper()
		routeTestRequireStateEqual(t, "拒绝不产生写入或续期", after, before)
	}
	renewed := func(t *testing.T, _ *routeTestEnv, before, after *mutationTestState) {
		t.Helper()
		routeTestRequireSessionActivity(t, before, after, operatorID, true)
	}

	type purposeCase struct {
		name       string
		prepare    func(t *testing.T, env *routeTestEnv) routeTestRequest
		wantStatus int
		wantCode   pb.ErrorCode
		check      func(t *testing.T, env *routeTestEnv, before, after *mutationTestState)
	}
	cases := []purposeCase{
		{
			name: "interactive 成功查询推进活动与 Access 窗口",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/me",
					params:  map[string]string{},
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeInteractive),
				}
			},
			wantStatus: http.StatusOK,
			check:      renewed,
		},
		{
			name: "interactive 成功写操作推进活动与 Access 窗口",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodPost,
					path:    enabledPath,
					params:  enabledParams,
					body:    enabledBody,
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeInteractive),
				}
			},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, _ *routeTestEnv, before, after *mutationTestState) {
				t.Helper()
				if !after.accounts[mutationTestID(4)].ManuallyDisabled {
					t.Fatal("interactive 写操作未在成功副作用中禁用目标账号")
				}
				routeTestRequireSessionActivity(t, before, after, operatorID, true)
			},
		},
		{
			name: "background 成功查询不推进活动与 Access 窗口",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/me",
					params:  map[string]string{},
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeBackground),
				}
			},
			wantStatus: http.StatusOK,
			check:      unchanged,
		},
		{
			name: "background 成功写操作不推进活动与 Access 窗口",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodPost,
					path:    enabledPath,
					params:  enabledParams,
					body:    enabledBody,
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeBackground),
				}
			},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, _ *routeTestEnv, before, after *mutationTestState) {
				t.Helper()
				if !after.accounts[mutationTestID(4)].ManuallyDisabled {
					t.Fatal("background 写操作未完成自身业务副作用")
				}
				routeTestRequireSessionActivity(t, before, after, operatorID, false)
			},
		},
		{
			name: "refresh 成功轮换不推进最近合格活动或绝对上限",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodPost,
					path:    BFFBasePath + "/refresh",
					params:  map[string]string{},
					body:    refreshBody,
					purpose: string(ActivityPurposeRefresh),
				}
			},
			wantStatus: http.StatusOK,
			check: func(t *testing.T, _ *routeTestEnv, before, after *mutationTestState) {
				t.Helper()
				beforeSession := routeTestSessionForAccount(t, before, operatorID)
				afterSession := routeTestSessionForAccount(t, after, operatorID)
				if afterSession.LastQualifiedActivityAt != beforeSession.LastQualifiedActivityAt {
					t.Fatalf("刷新后最近合格活动 = %d; want 保持 %d",
						afterSession.LastQualifiedActivityAt, beforeSession.LastQualifiedActivityAt)
				}
				if afterSession.AbsoluteExpiresAt != beforeSession.AbsoluteExpiresAt {
					t.Fatalf("刷新后绝对上限 = %d; want 保持 %d",
						afterSession.AbsoluteExpiresAt, beforeSession.AbsoluteExpiresAt)
				}
				if bytes.Equal(afterSession.CurrentRefreshDigest, beforeSession.CurrentRefreshDigest) {
					t.Fatal("刷新成功但当前 Refresh 摘要未轮换")
				}
			},
		},
		{
			name: "失败 interactive 拒绝不推进活动与 Access 窗口",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/accounts",
					params:  map[string]string{},
					query:   url.Values{"page": {"-1"}},
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeInteractive),
				}
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   pb.ErrorCode_INVALID_REQUEST,
			check:      unchanged,
		},
		{
			name: "未授权 interactive 拒绝不推进活动与 Access 窗口",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/accounts",
					params:  map[string]string{},
					query:   url.Values{"page": {"1"}, "page_size": {"20"}},
					token:   mutationTestLimitedToken(),
					purpose: string(ActivityPurposeInteractive),
				}
			},
			wantStatus: http.StatusForbidden,
			wantCode:   pb.ErrorCode_FORBIDDEN,
			check:      unchanged,
		},
		{
			name: "浏览器自报活跃头与 Cookie 不改变 background 拒绝续期",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/me",
					params:  map[string]string{},
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeBackground),
					headers: map[string]string{
						"X-BFF-Active":  "true",
						"X-BFF-Purpose": "interactive",
						"X-Activity":    "interactive",
						"X-Client-Mode": "manual",
					},
					cookie: "activity=interactive; purpose=interactive",
				}
			},
			wantStatus: http.StatusOK,
			check:      unchanged,
		},
		{
			name: "login 路由携带 background 用途拒绝且不建会话",
			prepare: func(t *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodPost,
					path:    BFFBasePath + "/login",
					params:  map[string]string{},
					body:    loginBody(t),
					purpose: string(ActivityPurposeBackground),
				}
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   pb.ErrorCode_INVALID_REQUEST,
			check: func(t *testing.T, env *routeTestEnv, before, after *mutationTestState) {
				t.Helper()
				routeTestRequireStateEqual(t, "login 用途失配", after, before)
				if env.directory.total() != 0 {
					t.Fatalf("用途失配的登录触发目录查询 %d 次; want 0", env.directory.total())
				}
			},
		},
		{
			name: "refresh 路由携带 interactive 用途拒绝且不轮换",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodPost,
					path:    BFFBasePath + "/refresh",
					params:  map[string]string{},
					body:    refreshBody,
					purpose: string(ActivityPurposeInteractive),
				}
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   pb.ErrorCode_INVALID_REQUEST,
			check:      unchanged,
		},
		{
			name: "非登录路由携带 login 用途拒绝且不续期",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/me",
					params:  map[string]string{},
					token:   mutationTestOperatorTok,
					purpose: string(ActivityPurposeLogin),
				}
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   pb.ErrorCode_INVALID_REQUEST,
			check:      unchanged,
		},
		{
			name: "缺少已验 purpose 拒绝且不续期",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:    http.MethodGet,
					path:      BFFBasePath + "/me",
					params:    map[string]string{},
					token:     mutationTestOperatorTok,
					noPurpose: true,
				}
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   pb.ErrorCode_INVALID_REQUEST,
			check:      unchanged,
		},
		{
			name: "未知 purpose 拒绝且不续期",
			prepare: func(_ *testing.T, _ *routeTestEnv) routeTestRequest {
				return routeTestRequest{
					method:  http.MethodGet,
					path:    BFFBasePath + "/me",
					params:  map[string]string{},
					token:   mutationTestOperatorTok,
					purpose: "admin.write",
				}
			},
			wantStatus: http.StatusBadRequest,
			wantCode:   pb.ErrorCode_INVALID_REQUEST,
			check:      unchanged,
		},
	}
	for _, testCase := range cases {
		testCase := testCase
		t.Run("[BR-09/AC-26] "+testCase.name, func(t *testing.T) {
			env := newRouteTestEnv(t)
			request := testCase.prepare(t, env)
			before := env.current()
			response := env.do(t, request)
			if testCase.wantCode != 0 {
				response.requireBusinessError(t, testCase.wantCode, testCase.wantStatus)
			} else {
				if testCase.wantStatus != http.StatusOK {
					t.Fatalf("成功用例配置状态 = %d; want 200", testCase.wantStatus)
				}
				response.requireSuccess(t, nil)
			}
			after := env.current()
			if testCase.check != nil {
				testCase.check(t, env, before, after)
			}
		})
	}
}

// routeTestRequireSessionActivity 断言账号唯一会话的活动窗口是否按 interactive 成功续期。
func routeTestRequireSessionActivity(
	t *testing.T,
	before, after *mutationTestState,
	accountID string,
	wantRenewed bool,
) {
	t.Helper()
	beforeSession := routeTestSessionForAccount(t, before, accountID)
	afterSession := routeTestSessionForAccount(t, after, accountID)
	if wantRenewed {
		wantActivity := mutationTestNow().UnixMicro()
		wantExpiry := mutationTestNow().Add(30 * time.Minute).UnixMicro()
		if afterSession.LastQualifiedActivityAt != wantActivity ||
			afterSession.AccessExpiresAt != wantExpiry {
			t.Fatalf("interactive 成功后活动 = (last=%d,access=%d); want (%d,%d)",
				afterSession.LastQualifiedActivityAt, afterSession.AccessExpiresAt,
				wantActivity, wantExpiry)
		}
		return
	}
	if afterSession.LastQualifiedActivityAt != beforeSession.LastQualifiedActivityAt ||
		afterSession.AccessExpiresAt != beforeSession.AccessExpiresAt {
		t.Fatalf("非 interactive 操作续期了活动窗口: got (last=%d,access=%d); want 保持 (%d,%d)",
			afterSession.LastQualifiedActivityAt, afterSession.AccessExpiresAt,
			beforeSession.LastQualifiedActivityAt, beforeSession.AccessExpiresAt)
	}
}

// Test_BFFRoute_Success 逐入口验证请求/响应转换、权限通过与业务副作用。
func Test_BFFRoute_Success(t *testing.T) {
	operatorID := mutationTestID(1)

	t.Run("[BR-12/AC-49][BR-09/AC-26] 本人资料与有效权限按查询用例返回并记录成功活动", func(t *testing.T) {
		env := newRouteTestEnv(t)
		profile := env.do(t, routeTestRequest{
			method:  http.MethodGet,
			path:    BFFBasePath + "/me",
			params:  map[string]string{},
			token:   mutationTestOperatorTok,
			purpose: string(ActivityPurposeInteractive),
		})
		var profileRsp pb.AdminProfileRsp
		profile.requireSuccess(t, &profileRsp)
		if profileRsp.AccountId != operatorID || profileRsp.UnionId != "union-mutation-1" ||
			profileRsp.Name != "员工-1" {
			t.Fatalf("本人资料 = %+v; want 账号 %s / union-mutation-1 / 员工-1", &profileRsp, operatorID)
		}
		afterProfile := env.current()
		session := routeTestSessionForAccount(t, afterProfile, operatorID)
		if session.LastQualifiedActivityAt != mutationTestNow().UnixMicro() {
			t.Fatalf("成功查询后活跃时间 = %d; want %d",
				session.LastQualifiedActivityAt, mutationTestNow().UnixMicro())
		}
		if session.AccessExpiresAt != mutationTestNow().Add(30*time.Minute).UnixMicro() {
			t.Fatalf("成功查询后 Access 到期 = %d; want %d",
				session.AccessExpiresAt, mutationTestNow().Add(30*time.Minute).UnixMicro())
		}

		permissions := env.do(t, routeTestRequest{
			method:  http.MethodGet,
			path:    BFFBasePath + "/me/permissions",
			params:  map[string]string{},
			token:   mutationTestOperatorTok,
			purpose: string(ActivityPurposeInteractive),
		})
		var permissionRsp pb.AdminEffectivePermissionsRsp
		permissions.requireSuccess(t, &permissionRsp)
		wantPermissions := routeTestAllPermissionStrings()
		if len(permissionRsp.Permissions) != len(wantPermissions) {
			t.Fatalf("有效权限数 = %d; want %d; got=%v",
				len(permissionRsp.Permissions), len(wantPermissions), permissionRsp.Permissions)
		}
		for index := range wantPermissions {
			if permissionRsp.Permissions[index] != wantPermissions[index] {
				t.Fatalf("有效权限[%d] = %q; want %q; got=%v",
					index, permissionRsp.Permissions[index], wantPermissions[index], permissionRsp.Permissions)
			}
		}
	})

	t.Run("[BR-12/AC-49] 账号列表、详情与绑定读模型按稳定分页和版本返回", func(t *testing.T) {
		env := newRouteTestEnv(t)
		list := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/accounts",
			params: map[string]string{},
			query:  url.Values{"page": {"1"}, "page_size": {"2"}},
			token:  mutationTestOperatorTok,
		})
		var listRsp pb.AdminListAccountsRsp
		list.requireSuccess(t, &listRsp)
		if listRsp.Total != 7 || listRsp.Page != 1 || listRsp.PageSize != 2 || len(listRsp.Items) != 2 {
			t.Fatalf("账号分页 = (total=%d,page=%d,size=%d,items=%d); want (7,1,2,2)",
				listRsp.Total, listRsp.Page, listRsp.PageSize, len(listRsp.Items))
		}
		if listRsp.Items[0].AccountId != mutationTestID(7) ||
			listRsp.Items[1].AccountId != mutationTestID(6) {
			t.Fatalf("账号分页顺序 = [%s,%s]; want [%s,%s]",
				listRsp.Items[0].AccountId, listRsp.Items[1].AccountId,
				mutationTestID(7), mutationTestID(6))
		}

		detail := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id",
				map[string]string{"account_id": mutationTestID(3)},
			),
			params: map[string]string{"account_id": mutationTestID(3)},
			token:  mutationTestOperatorTok,
		})
		var detailRsp pb.AdminGetAccountRsp
		detail.requireSuccess(t, &detailRsp)
		account := detailRsp.Account
		if account == nil || account.AccountId != mutationTestID(3) ||
			account.UnionId != "union-mutation-3" || account.Name != "员工-3" ||
			account.BindingVersion != 1 || account.ManuallyDisabled || account.SuperAdmin {
			t.Fatalf("账号详情 = %+v; 不符合账号 3 的只读视图", account)
		}
		if account.LastVerifiedAt != mutationTestNow().Add(-time.Minute).Unix() ||
			account.CreatedAt != mutationTestNow().Add(-24*time.Hour).Unix() {
			t.Fatalf("账号详情时间 = (last=%d,created=%d); want (%d,%d)",
				account.LastVerifiedAt, account.CreatedAt,
				mutationTestNow().Add(-time.Minute).Unix(), mutationTestNow().Add(-24*time.Hour).Unix())
		}

		bindings := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id/bindings",
				map[string]string{"account_id": mutationTestID(3)},
			),
			params: map[string]string{"account_id": mutationTestID(3)},
			token:  mutationTestOperatorTok,
		})
		var bindingsRsp pb.AdminGetAccountBindingsRsp
		bindings.requireSuccess(t, &bindingsRsp)
		if bindingsRsp.BindingVersion != 1 || len(bindingsRsp.GroupIds) != 1 ||
			bindingsRsp.GroupIds[0] != mutationTestID(103) {
			t.Fatalf("账号绑定 = (version=%d,groups=%v); want (1,[%s])",
				bindingsRsp.BindingVersion, bindingsRsp.GroupIds, mutationTestID(103))
		}
	})

	t.Run("[BR-12/AC-49][BR-18/AC-49] 角色组列表、详情与历史审计按只读模型返回", func(t *testing.T) {
		env := newRouteTestEnv(t)
		list := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/role-groups",
			params: map[string]string{},
			query:  url.Values{"page": {"1"}, "page_size": {"2"}},
			token:  mutationTestOperatorTok,
		})
		var listRsp pb.AdminListRoleGroupsRsp
		list.requireSuccess(t, &listRsp)
		if listRsp.Total != 9 || listRsp.Page != 1 || listRsp.PageSize != 2 || len(listRsp.Items) != 2 {
			t.Fatalf("角色组分页 = (total=%d,page=%d,size=%d,items=%d); want (9,1,2,2)",
				listRsp.Total, listRsp.Page, listRsp.PageSize, len(listRsp.Items))
		}
		if listRsp.Items[0].GroupId != mutationTestID(109) ||
			listRsp.Items[1].GroupId != mutationTestID(108) {
			t.Fatalf("角色组分页顺序 = [%s,%s]; want [%s,%s]",
				listRsp.Items[0].GroupId, listRsp.Items[1].GroupId,
				mutationTestID(109), mutationTestID(108))
		}

		detail := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id",
				map[string]string{"group_id": mutationTestID(103)},
			),
			params: map[string]string{"group_id": mutationTestID(103)},
			token:  mutationTestOperatorTok,
		})
		var detailRsp pb.AdminGetRoleGroupRsp
		detail.requireSuccess(t, &detailRsp)
		group := detailRsp.Group
		if group == nil || group.GroupId != mutationTestID(103) || group.BuiltIn || !group.Enabled ||
			group.PermissionVersion != 1 || group.DelegationVersion != 1 {
			t.Fatalf("角色组详情 = %+v; 不符合组 103 的只读视图", group)
		}
		if len(group.PermissionIds) != 1 ||
			group.PermissionIds[0] != string(PermissionViewAccountPermissions) {
			t.Fatalf("角色组权限项 = %v; want [%s]",
				group.PermissionIds, PermissionViewAccountPermissions)
		}
		wantMembers := []string{mutationTestID(3), mutationTestID(5)}
		if len(group.MemberAccountIds) != len(wantMembers) {
			t.Fatalf("角色组成员 = %v; want %v", group.MemberAccountIds, wantMembers)
		}
		for index := range wantMembers {
			if group.MemberAccountIds[index] != wantMembers[index] {
				t.Fatalf("角色组成员 = %v; want %v", group.MemberAccountIds, wantMembers)
			}
		}
		if len(group.DelegateAccountIds) != 1 ||
			group.DelegateAccountIds[0] != mutationTestID(1) {
			t.Fatalf("角色组委派名单 = %v; want [%s]",
				group.DelegateAccountIds, mutationTestID(1))
		}

		occurredAt := mutationTestNow().Add(-time.Hour)
		audit := queryTestAuditModel(1, occurredAt, mutationTestID(3), `{"before":true}`, `{"after":true}`)
		env.seedAudit(audit)
		audits := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/audits",
			params: map[string]string{},
			query:  url.Values{"page": {"1"}, "page_size": {"20"}},
			token:  mutationTestOperatorTok,
		})
		var auditsRsp pb.AdminListAuditsRsp
		audits.requireSuccess(t, &auditsRsp)
		if auditsRsp.Total != 1 || auditsRsp.Page != 1 || auditsRsp.PageSize != 20 ||
			len(auditsRsp.Items) != 1 {
			t.Fatalf("审计分页 = (total=%d,page=%d,size=%d,items=%d); want (1,1,20,1)",
				auditsRsp.Total, auditsRsp.Page, auditsRsp.PageSize, len(auditsRsp.Items))
		}
		gotAudit := auditsRsp.Items[0]
		if gotAudit.AuditId != mutationTestID(1) || gotAudit.Source != "admin_management" ||
			gotAudit.ActorId != operatorID || gotAudit.Action != "admin.role_group.deleted" ||
			gotAudit.BeforeSnapshot != `{"before":true}` || gotAudit.AfterSnapshot != `{"after":true}` ||
			gotAudit.OccurredAt != occurredAt.Unix() || gotAudit.TraceId != "trace-query-1" {
			t.Fatalf("审计条目 = %+v; 与持久化只读视图不一致", gotAudit)
		}
	})

	t.Run("[BR-13/AC-34][BR-03/AC-07] 账号绑定与启停写入提交状态和成功审计", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		bindings := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id/bindings",
				map[string]string{"account_id": mutationTestID(3)},
			),
			params: map[string]string{"account_id": mutationTestID(3)},
			body:   []byte(`{"binding_version":1,"add_group_ids":["` + mutationTestID(104) + `"],"remove_group_ids":[]}`),
			token:  mutationTestOperatorTok,
		})
		var bindingsRsp pb.AdminReplaceAccountBindingsRsp
		bindings.requireSuccess(t, &bindingsRsp)
		if bindingsRsp.BindingVersion != 2 {
			t.Fatalf("绑定替换返回版本 = %d; want 2", bindingsRsp.BindingVersion)
		}
		afterBindings := env.current()
		if afterBindings.members[mutationTestRelationKey(mutationTestID(104), mutationTestID(3))] == nil {
			t.Fatal("绑定替换未提交新增的 104/3 成员关系")
		}
		if afterBindings.accounts[mutationTestID(3)].BindingVersion != 2 {
			t.Fatalf("账号 3 绑定版本 = %d; want 2", afterBindings.accounts[mutationTestID(3)].BindingVersion)
		}
		routeTestRequireAuditAdded(t, before, afterBindings, "admin.account.bindings_replaced")

		beforeEnabled := env.current()
		enabled := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path: routeTestCanonicalPath(
				BFFBasePath+"/accounts/:account_id/enabled",
				map[string]string{"account_id": mutationTestID(4)},
			),
			params: map[string]string{"account_id": mutationTestID(4)},
			body:   []byte(`{"enabled":false}`),
			token:  mutationTestOperatorTok,
		})
		var enabledRsp pb.AdminSetAccountEnabledRsp
		enabled.requireSuccess(t, &enabledRsp)
		afterEnabled := env.current()
		if !afterEnabled.accounts[mutationTestID(4)].ManuallyDisabled {
			t.Fatal("人工启停写入未将账号 4 标记为人工禁用")
		}
		if afterEnabled.accounts[mutationTestID(4)].AccountGeneration !=
			beforeEnabled.accounts[mutationTestID(4)].AccountGeneration+1 {
			t.Fatalf("禁用账号生成代次 = %d; want %d",
				afterEnabled.accounts[mutationTestID(4)].AccountGeneration,
				beforeEnabled.accounts[mutationTestID(4)].AccountGeneration+1)
		}
		routeTestRequireAuditAdded(t, beforeEnabled, afterEnabled, "admin.account.disabled")
	})

	t.Run("[BR-14/AC-40][BR-15/AC-42][BR-16/AC-43] 角色组创建、改名、启停、复制、权限项与删除写入生效", func(t *testing.T) {
		env := newRouteTestEnv(t)
		beforeCreate := env.current()
		created := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/role-groups",
			params: map[string]string{},
			body: []byte(`{"name":"路由新组","permission_ids":["` +
				string(PermissionViewRolePermissions) + `"],"enabled":true}`),
			token: mutationTestOperatorTok,
		})
		var createdRsp pb.AdminCreateRoleGroupRsp
		created.requireSuccess(t, &createdRsp)
		if !isOpaqueHexID(createdRsp.GroupId) {
			t.Fatalf("新建角色组 ID = %q; want 32 位小写十六进制", createdRsp.GroupId)
		}
		afterCreate := env.current()
		newGroup := afterCreate.groups[createdRsp.GroupId]
		if newGroup == nil || newGroup.Name != "路由新组" || !newGroup.Enabled ||
			newGroup.PermissionVersion != 1 || newGroup.DelegationVersion != 1 {
			t.Fatalf("新建角色组 = %+v; 不符合写入结果", newGroup)
		}
		if afterCreate.permissions[mutationTestPermissionKey(
			createdRsp.GroupId,
			string(PermissionViewRolePermissions),
		)] == nil {
			t.Fatal("新建角色组未持久化权限项")
		}
		routeTestRequireAuditAdded(t, beforeCreate, afterCreate, "admin.role_group.created")

		updatePath := routeTestCanonicalPath(
			BFFBasePath+"/role-groups/:group_id",
			map[string]string{"group_id": mutationTestID(104)},
		)
		updateParams := map[string]string{"group_id": mutationTestID(104)}
		beforeUpdate := env.current()
		updated := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path:   updatePath,
			params: updateParams,
			body:   []byte(`{"name":"乙组改名"}`),
			token:  mutationTestOperatorTok,
		})
		var updatedRsp pb.AdminUpdateRoleGroupRsp
		updated.requireSuccess(t, &updatedRsp)
		afterUpdate := env.current()
		if afterUpdate.groups[mutationTestID(104)].Name != "乙组改名" {
			t.Fatalf("改名后角色组名称 = %q; want 乙组改名", afterUpdate.groups[mutationTestID(104)].Name)
		}
		routeTestRequireAuditAdded(t, beforeUpdate, afterUpdate, "admin.role_group.renamed")

		beforeDisable := env.current()
		disabled := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id/enabled",
				map[string]string{"group_id": mutationTestID(104)},
			),
			params: map[string]string{"group_id": mutationTestID(104)},
			body:   []byte(`{"enabled":false}`),
			token:  mutationTestOperatorTok,
		})
		var disabledRsp pb.AdminSetRoleGroupEnabledRsp
		disabled.requireSuccess(t, &disabledRsp)
		afterDisable := env.current()
		if afterDisable.groups[mutationTestID(104)].Enabled {
			t.Fatal("角色组停用写入未生效")
		}
		routeTestRequireAuditAdded(t, beforeDisable, afterDisable, "admin.role_group.disabled")

		beforeCopy := env.current()
		copied := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id/copy",
				map[string]string{"group_id": mutationTestID(108)},
			),
			params: map[string]string{"group_id": mutationTestID(108)},
			body:   []byte(`{"name":"路由复制组","enabled":true}`),
			token:  mutationTestOperatorTok,
		})
		var copiedRsp pb.AdminCopyRoleGroupRsp
		copied.requireSuccess(t, &copiedRsp)
		if !isOpaqueHexID(copiedRsp.GroupId) {
			t.Fatalf("复制角色组 ID = %q; want 32 位小写十六进制", copiedRsp.GroupId)
		}
		afterCopy := env.current()
		copiedGroup := afterCopy.groups[copiedRsp.GroupId]
		if copiedGroup == nil || copiedGroup.Name != "路由复制组" ||
			copiedGroup.PermissionVersion != 1 || copiedGroup.DelegationVersion != 1 {
			t.Fatalf("复制角色组 = %+v; 不符合写入结果", copiedGroup)
		}
		if afterCopy.permissions[mutationTestPermissionKey(
			copiedRsp.GroupId,
			string(PermissionViewRolePermissions),
		)] == nil {
			t.Fatal("复制角色组未复制源组权限项")
		}
		for _, delegate := range afterCopy.delegates {
			if delegate.GroupId == copiedRsp.GroupId {
				t.Fatalf("复制角色组不应沿用源组委派名单: %+v", delegate)
			}
		}
		routeTestRequireAuditAdded(t, beforeCopy, afterCopy, "admin.role_group.copied")

		beforePermissions := env.current()
		permissions := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id/permissions",
				map[string]string{"group_id": mutationTestID(104)},
			),
			params: map[string]string{"group_id": mutationTestID(104)},
			body: []byte(`{"permission_version":1,"permission_ids":["` +
				string(PermissionViewAccountPermissions) + `","` +
				string(PermissionViewRolePermissions) + `"]}`),
			token: mutationTestOperatorTok,
		})
		var permissionsRsp pb.AdminReplaceRoleGroupPermissionsRsp
		permissions.requireSuccess(t, &permissionsRsp)
		if permissionsRsp.PermissionVersion != 2 {
			t.Fatalf("权限项替换返回版本 = %d; want 2", permissionsRsp.PermissionVersion)
		}
		afterPermissions := env.current()
		if afterPermissions.groups[mutationTestID(104)].PermissionVersion != 2 {
			t.Fatalf("角色组 104 权限版本 = %d; want 2",
				afterPermissions.groups[mutationTestID(104)].PermissionVersion)
		}
		if afterPermissions.permissions[mutationTestPermissionKey(
			mutationTestID(104),
			string(PermissionViewAccountPermissions),
		)] == nil || afterPermissions.permissions[mutationTestPermissionKey(
			mutationTestID(104),
			string(PermissionViewRolePermissions),
		)] == nil {
			t.Fatal("权限项替换未持久化完整目标集合")
		}
		routeTestRequireAuditAdded(t, beforePermissions, afterPermissions, "admin.role_group.permissions_replaced")

		beforeDelete := env.current()
		deleted := env.do(t, routeTestRequest{
			method: http.MethodDelete,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id",
				map[string]string{"group_id": mutationTestID(106)},
			),
			params: map[string]string{"group_id": mutationTestID(106)},
			token:  mutationTestOperatorTok,
		})
		var deletedRsp pb.AdminDeleteRoleGroupRsp
		deleted.requireSuccess(t, &deletedRsp)
		afterDelete := env.current()
		if afterDelete.groups[mutationTestID(106)] != nil {
			t.Fatal("删除角色组后仍存在于权威状态")
		}
		routeTestRequireAuditAdded(t, beforeDelete, afterDelete, "admin.role_group.deleted")
	})

	t.Run("[BR-16/AC-43] 超管维护委派名单仅在生效时允许既有对象移除", func(t *testing.T) {
		env := newRouteTestEnv(t)
		before := env.current()
		response := env.do(t, routeTestRequest{
			method: http.MethodPut,
			path: routeTestCanonicalPath(
				BFFBasePath+"/role-groups/:group_id/delegates",
				map[string]string{"group_id": mutationTestID(103)},
			),
			params: map[string]string{"group_id": mutationTestID(103)},
			body:   []byte(`{"delegation_version":1,"delegate_account_ids":[]}`),
			token:  mutationTestSuperTok,
		})
		var decoded pb.AdminReplaceRoleGroupDelegatesRsp
		response.requireSuccess(t, &decoded)
		if decoded.DelegationVersion != 2 {
			t.Fatalf("委派名单替换返回版本 = %d; want 2", decoded.DelegationVersion)
		}
		after := env.current()
		if after.groups[mutationTestID(103)].DelegationVersion != 2 {
			t.Fatalf("角色组 103 委派版本 = %d; want 2",
				after.groups[mutationTestID(103)].DelegationVersion)
		}
		if after.delegates[mutationTestRelationKey(mutationTestID(103), mutationTestID(1))] != nil {
			t.Fatal("委派名单移除未删除 103/1 关系")
		}
		routeTestRequireAuditAdded(t, before, after, "admin.role_group.delegates_replaced")
	})

	t.Run("[BR-09/AC-27] 退出只吊销当前会话，随后该 Bearer 不再被接纳", func(t *testing.T) {
		env := newRouteTestEnv(t)
		session := routeTestSessionForAccount(t, env.current(), operatorID)
		response := env.do(t, routeTestRequest{
			method: http.MethodPost,
			path:   BFFBasePath + "/logout",
			params: map[string]string{},
			body:   []byte(`{}`),
			token:  mutationTestOperatorTok,
		})
		var decoded pb.AdminLogoutRsp
		response.requireSuccess(t, &decoded)
		after := env.current()
		if after.sessions[session.SessionId] == nil ||
			after.sessions[session.SessionId].RevokedAt == 0 {
			t.Fatalf("退出后会话 %s 未被吊销", session.SessionId)
		}
		otherSession := routeTestSessionForAccount(t, after, mutationTestSuperID)
		if otherSession.RevokedAt != 0 {
			t.Fatalf("退出操作错误吊销了其他账号会话 %s", otherSession.SessionId)
		}
		followUp := env.do(t, routeTestRequest{
			method: http.MethodGet,
			path:   BFFBasePath + "/me",
			params: map[string]string{},
			token:  mutationTestOperatorTok,
		})
		followUp.requireBusinessError(t, pb.ErrorCode_INVALID_CREDENTIAL, http.StatusUnauthorized)
	})
}

// routeTestRequireAuditAdded 断言成功写入恰好新增一条指定动作审计。
func routeTestRequireAuditAdded(
	t *testing.T,
	before, after *mutationTestState,
	action string,
) {
	t.Helper()
	if len(after.audits) != len(before.audits)+1 {
		t.Fatalf("成功写入后审计数 = %d; want %d", len(after.audits), len(before.audits)+1)
	}
	added := 0
	for key, audit := range after.audits {
		if _, existed := before.audits[key]; existed {
			continue
		}
		added++
		if audit.Action != action {
			t.Fatalf("新增审计动作 = %q; want %q", audit.Action, action)
		}
		if audit.ActorId == "" || audit.TargetId == "" || audit.TraceId == "" {
			t.Fatalf("新增审计缺少操作人/目标/链路: %+v", audit)
		}
	}
	if added != 1 {
		t.Fatalf("新增审计条目数 = %d; want 1", added)
	}
}

// Test_EventRoute_Feishu 验证飞书回调独立入口与 BFF 路由集分离。
func Test_EventRoute_Feishu(t *testing.T) {
	newEventModule := func(t *testing.T, env *eventTestEnv) *Module {
		t.Helper()
		options := routeTestModuleOptions(env.db, env.clock.Now, env.directory, nil)
		options.Options.Feishu.TenantKey = eventTestTenant
		options.Options.Feishu.AppID = eventTestAppID
		options.Secrets = FeishuSecrets{
			AppSecret:         "route-test-app-secret",
			VerificationToken: eventTestVerificationToken,
			EncryptKey:        eventTestEncryptKey,
		}
		module, err := NewModule(options)
		if err != nil {
			t.Fatalf("NewModule() error = %v", err)
		}
		return module
	}

	t.Run("[BR-21/AC-56] challenge 与可信事件走独立回调入口，响应为供应商格式", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion, pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		module := newEventModule(t, env)
		engine := gin.New()
		if err := module.RegisterFeishu(engine, eventTestPath); err != nil {
			t.Fatalf("Module.RegisterFeishu() error = %v", err)
		}
		routes := engine.Routes()
		if len(routes) != 1 || routes[0].Method != http.MethodPost || routes[0].Path != eventTestPath {
			t.Fatalf("飞书回调注册路由 = %+v; want 仅 POST %s", routes, eventTestPath)
		}

		challengeBody := eventTestEnvelope(t, eventTestPlaintext(t, eventTestChallengeEnvelope("route-challenge")))
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, challengeBody)
		if recorder.Code != http.StatusOK {
			t.Fatalf("challenge 回执状态 = %d; want 200; body = %s", recorder.Code, recorder.Body.String())
		}
		var challenge struct {
			Challenge string  `json:"challenge"`
			Code      *int    `json:"code"`
			Msg       *string `json:"msg"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &challenge); err != nil {
			t.Fatalf("解析 challenge 回执失败: %v; body = %s", err, recorder.Body.String())
		}
		if challenge.Challenge != "route-challenge" || challenge.Code != nil || challenge.Msg != nil {
			t.Fatalf("challenge 回执 = %s; want 仅原样 challenge", recorder.Body.String())
		}
		if env.directory.callCount() != 0 {
			t.Fatalf("challenge 触发目录查询 %d 次; want 0", env.directory.callCount())
		}

		eventBody := eventTestEnvelope(t, eventTestPlaintext(t, eventTestBaseEnvelope(
			"contact.user.updated_v3",
			"evt-route-1",
			eventTestUnion,
		)))
		eventRecorder := httptest.NewRecorder()
		engine.ServeHTTP(eventRecorder, eventBody)
		if eventRecorder.Code != http.StatusOK ||
			eventRecorder.Body.String() != `{"code":0,"msg":"success"}` {
			t.Fatalf("可信事件回执 = (%d,%s); want (200,{\"code\":0,\"msg\":\"success\"})",
				eventRecorder.Code, eventRecorder.Body.String())
		}
		if env.directory.callCount() == 0 {
			t.Fatal("可信事件没有触发目标员工资格复核")
		}
		events := 0
		for _, call := range env.db.callSnapshot() {
			if call == "insert-event" {
				events++
			}
		}
		if events != 1 {
			t.Fatalf("可信事件写入事件记录次数 = %d; want 1", events)
		}
	})

	t.Run("[BR-21/AC-56] 验签失败不进入业务、不改资格且回执不含内部细节", func(t *testing.T) {
		env := newEventTestEnv(t, eventTestAccount(eventTestUnion, pb.AdminQualificationState_ADMIN_QUALIFICATION_STATE_ACTIVE))
		module := newEventModule(t, env)
		engine := gin.New()
		if err := module.RegisterFeishu(engine, eventTestPath); err != nil {
			t.Fatalf("Module.RegisterFeishu() error = %v", err)
		}
		sealed := eventTestSeal(t, eventTestPlaintext(t, eventTestBaseEnvelope(
			"contact.user.updated_v3",
			"evt-route-bad",
			eventTestUnion,
		)))
		request := eventTestSignedRequest(t, sealed, strings.Repeat("0", 64))
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("验签失败回执状态 = %d; want 401; body = %s", recorder.Code, recorder.Body.String())
		}
		var payload struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
			t.Fatalf("解析验签失败回执失败: %v; body = %s", err, recorder.Body.String())
		}
		if payload.Code != http.StatusUnauthorized || payload.Msg == "" {
			t.Fatalf("验签失败回执 = %+v; want code=401 与非空公开消息", payload)
		}
		if strings.Contains(recorder.Body.String(), eventTestEncryptKey) ||
			strings.Contains(recorder.Body.String(), eventTestVerificationToken) {
			t.Fatalf("验签失败回执泄露密钥: %s", recorder.Body.String())
		}
		if env.directory.callCount() != 0 {
			t.Fatalf("验签失败触发目录查询 %d 次; want 0", env.directory.callCount())
		}
		for _, call := range env.db.callSnapshot() {
			if call == "insert-event" || call == "update-account" {
				t.Fatalf("验签失败产生业务写入: call=%s", call)
			}
		}
	})

	t.Run("[BR-20/AC-54][BR-21/AC-56] 飞书入口不暴露 BFF 方法，BFF 入口不登记回调路径", func(t *testing.T) {
		env := newEventTestEnv(t)
		module := newEventModule(t, env)
		feishuEngine := gin.New()
		if err := module.RegisterFeishu(feishuEngine, eventTestPath); err != nil {
			t.Fatalf("Module.RegisterFeishu() error = %v", err)
		}
		getRecorder := httptest.NewRecorder()
		feishuEngine.ServeHTTP(getRecorder, httptest.NewRequest(
			http.MethodGet, "https://feishu.route.test"+eventTestPath, nil,
		))
		if getRecorder.Code == http.StatusOK {
			t.Fatalf("GET %s 不应命中回调入口: status=200 body=%s", eventTestPath, getRecorder.Body.String())
		}
		loginRecorder := httptest.NewRecorder()
		feishuEngine.ServeHTTP(loginRecorder, httptest.NewRequest(
			http.MethodPost, "https://feishu.route.test"+BFFBasePath+"/login", strings.NewReader(`{}`),
		))
		if loginRecorder.Code == http.StatusOK {
			t.Fatalf("飞书入口不应暴露 BFF 登录方法: status=200 body=%s", loginRecorder.Body.String())
		}

		bff := newRouteTestEnv(t)
		before := bff.current()
		eventRecorder := httptest.NewRecorder()
		bff.engine.ServeHTTP(eventRecorder, httptest.NewRequest(
			http.MethodPost, "https://bff.route.test"+eventTestPath, strings.NewReader(`{}`),
		))
		if eventRecorder.Code != http.StatusNotFound {
			t.Fatalf("BFF 入口不应登记飞书回调路径: status=%d want 404; body=%s",
				eventRecorder.Code, eventRecorder.Body.String())
		}
		routeTestRequireStateEqual(t, "BFF 入口访问飞书路径", bff.current(), before)
	})
}

// Test_Module_Assembly 验证模块装配入口校验依赖并以 UNKNOWN 诊断拒绝非法构造。
func Test_Module_Assembly(t *testing.T) {
	t.Run("[BR-23/AC-60] 缺少依赖或非法复核/飞书配置时拒绝构造", func(t *testing.T) {
		env := newRouteTestEnv(t)
		base := env.moduleOptions
		cases := []struct {
			name   string
			change func(*ModuleOptions)
		}{
			{name: "空配置", change: func(o *ModuleOptions) { o.Options = Options{} }},
			{name: "事务入口为空", change: func(o *ModuleOptions) { o.Opener = nil }},
			{name: "目录端口为空", change: func(o *ModuleOptions) { o.Directory = nil }},
			{name: "刷新保护为空", change: func(o *ModuleOptions) { o.Protector = nil }},
			{name: "会话告警为空", change: func(o *ModuleOptions) { o.Alerts = nil }},
			{name: "复核实例为空", change: func(o *ModuleOptions) { o.Review.InstanceID = "" }},
			{name: "复核间隔为零", change: func(o *ModuleOptions) { o.Review.Interval = 0 }},
			{name: "复核租约过短", change: func(o *ModuleOptions) {
				o.Review.LeaseDuration = time.Second
			}},
			{name: "回调来源令牌为空", change: func(o *ModuleOptions) {
				o.Secrets.VerificationToken = ""
			}},
			{name: "回调密钥为空", change: func(o *ModuleOptions) { o.Secrets.EncryptKey = "" }},
		}
		for _, testCase := range cases {
			t.Run("[BR-23/AC-60] "+testCase.name, func(t *testing.T) {
				options := base
				testCase.change(&options)
				module, err := NewModule(options)
				if err == nil {
					t.Fatalf("NewModule() error = nil; want 装配期拒绝，module=%v", module)
				}
			})
		}
	})

	t.Run("[BR-23/AC-60] 合法构造显式装配服务、统一响应器和复核组件", func(t *testing.T) {
		env := newRouteTestEnv(t)
		module := env.module
		if module == nil || module.store == nil || module.qualification == nil ||
			module.sessions == nil || module.queries == nil || module.mutations == nil ||
			module.security == nil || module.events == nil || module.review == nil ||
			module.responder == nil {
			t.Fatalf("合法构造的 admin.Module 未完整装配: %+v", module)
		}
		var component lifecycle.IComponent = module
		if component == nil {
			t.Fatal("admin.Module 未实现 lifecycle.IComponent")
		}
	})
}

// Test_Module_Adapters 验证模块对框架安全门与认证使用方接口的装配适配。
func Test_Module_Adapters(t *testing.T) {
	t.Run("[BR-19/AC-50] IIngressGate 适配把非负十进制写端代次与回执交给业务安全门", func(t *testing.T) {
		env := newRouteTestEnv(t)
		receipt := middleware.NonceReceipt{
			Scope:            "gin-admin/bff/v1",
			Nonce:            "nonce-module-adapter",
			ExpiresAt:        mutationTestNow().Add(time.Hour),
			WriterGeneration: "0",
			Evidence:         []byte("synthetic-module-proof"),
		}
		value, err := env.module.Admit(context.Background(), receipt)
		if err != nil {
			t.Fatalf("Module.Admit() error = %v", err)
		}
		fence, ok := value.(*SecurityFence)
		if !ok || fence == nil {
			t.Fatalf("Module.Admit() 返回值 = %T; want *SecurityFence", value)
		}
		if fence.tenantKey != mutationTestTenant || fence.generation != 0 || fence.closedAt != 0 {
			t.Fatalf("适配签发的栅栏 = %+v; want 租户 %s 代次 0 未关闭", fence, mutationTestTenant)
		}
		bad, badErr := env.module.Admit(context.Background(), middleware.NonceReceipt{
			Scope:            "gin-admin/bff/v1",
			Nonce:            "nonce-module-bad-generation",
			ExpiresAt:        mutationTestNow().Add(time.Hour),
			WriterGeneration: "not-decimal",
			Evidence:         []byte("synthetic-module-proof"),
		})
		if badErr == nil || bad != nil {
			t.Fatalf("非法写端代次的 Admit() = (%v,%v); want (nil, 错误)", bad, badErr)
		}
		routeTestRequireErrorCode(t, badErr, pb.ErrorCode_SECURITY_UNAVAILABLE)
	})

	t.Run("[BR-09/AC-53] IAuthenticator 适配只在已入站栅栏下校验 Bearer 并保留拒绝码", func(t *testing.T) {
		env := newRouteTestEnv(t)
		if _, err := env.module.Authenticate(context.Background(), mutationTestOperatorTok); err == nil {
			t.Fatal("缺少已入站栅栏的 Authenticate() error = nil; want 拒绝")
		} else {
			routeTestRequireErrorCode(t, err, pb.ErrorCode_SECURITY_UNAVAILABLE)
		}
		ctx := withSecurityFence(context.Background(), env.fence)
		identity, err := env.module.Authenticate(ctx, mutationTestOperatorTok)
		if err != nil {
			t.Fatalf("Module.Authenticate() error = %v", err)
		}
		session := routeTestSessionForAccount(t, env.current(), mutationTestID(1))
		if identity.TenantKey != mutationTestTenant || identity.AccountID != mutationTestID(1) ||
			identity.SessionID != session.SessionId {
			t.Fatalf("身份 = %+v; want 租户 %s 账号 %s 会话 %s",
				identity, mutationTestTenant, mutationTestID(1), session.SessionId)
		}
		if _, err := env.module.Authenticate(ctx, "not-a-valid-token"); err == nil {
			t.Fatal("非法 Bearer 的 Authenticate() error = nil; want INVALID_CREDENTIAL")
		} else {
			routeTestRequireErrorCode(t, err, pb.ErrorCode_INVALID_CREDENTIAL)
		}
	})
}

// routeTestRequireErrorCode 断言错误是带指定业务码的 UError。
func routeTestRequireErrorCode(t *testing.T, err error, want pb.ErrorCode) {
	t.Helper()
	var coded *uerror.UError
	if !errors.As(err, &coded) {
		t.Fatalf("error = %v (%T); want *uerror.UError code %v", err, err, want)
	}
	if got := pb.ErrorCode(coded.GetCode()); got != want {
		t.Fatalf("error code = %v; want %v; err = %v", got, want, err)
	}
}

// Test_Module_Lifecycle 验证模块托管复核循环的启动、重复启动拒绝、取消与幂等停止。
func Test_Module_Lifecycle(t *testing.T) {
	t.Run("[BR-23/AC-61] 生命周期组件按序启动、逆序停止且复核循环随 Stop 取消", func(t *testing.T) {
		env := newReviewTestEnv(t, reviewTestNow())
		options := routeTestModuleOptions(env.fake, env.clock.Now, env.directory, nil)
		options.Options.Feishu.TenantKey = reviewTestTenant
		options.Options.Review = env.config.Options
		options.Review = ReviewRuntimeOptions{
			InstanceID:        "route-module",
			LeaseDuration:     env.config.LeaseDuration,
			DueAfter:          env.config.DueAfter,
			PersistenceBudget: env.config.PersistenceBudget,
			Interval:          30 * time.Second,
		}
		module, err := NewModule(options)
		if err != nil {
			t.Fatalf("NewModule() error = %v", err)
		}
		var component lifecycle.IComponent = module
		if err := component.Start(t.Context()); err != nil {
			t.Fatalf("Module.Start() error = %v", err)
		}
		if err := component.Start(t.Context()); err == nil {
			t.Fatal("Module 重复 Start() error = nil; want 拒绝")
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := component.Stop(stopCtx); err != nil {
			t.Fatalf("Module.Stop() error = %v", err)
		}
		// 再次停止返回首次结果且不重复释放。
		if err := component.Stop(stopCtx); err != nil {
			t.Fatalf("Module 幂等 Stop() error = %v", err)
		}
	})
}
