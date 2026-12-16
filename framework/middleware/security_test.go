package middleware

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"platform-admin/framework/handler"
)

const (
	_testScope          = "bff/admin-v1"
	_testSignA          = "sign-a"
	_testSignOld        = "sign-old"
	_testSignB          = "sign-b"
	_testEncA           = "enc-a"
	_testEncOld         = "enc-old"
	_testEncB           = "enc-b"
	_testPurpose        = "interactive"
	_testNonce          = "nonce-1"
	_testBearer         = "bff-access-token-1"
	_testEnvelopeHeader = "X-Test-Bff-Envelope"
)

// testSecret 返回用于测试的固定长度合成密钥材料。
func testSecret(fill byte) []byte {
	return bytes.Repeat([]byte{fill}, 32)
}

// testClock 是受控时钟；测试按需推进时间，不依赖真实时钟。
type testClock struct {
	mu  sync.Mutex
	now time.Time
}

var _ IClock = (*testClock)(nil)

// Now 返回当前受控时间。
func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// advance 推进受控时间。
func (c *testClock) advance(duration time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(duration)
}

// set 设定受控时间。
func (c *testClock) set(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = now
}

// testCanonicalizer 是测试专用的确定性规范化器，只用于替代 Q-09 尚未冻结的协议实现。
type testCanonicalizer struct {
	mu            sync.Mutex
	requestCalls  int
	responseCalls int
	fail          error
	empty         bool
}

var _ ISignatureCanonicalizer = (*testCanonicalizer)(nil)

// CanonicalRequest 把签名范围序列化为确定性 JSON。
func (c *testCanonicalizer) CanonicalRequest(scope SigningScope) ([]byte, error) {
	c.mu.Lock()
	c.requestCalls++
	fail := c.fail
	empty := c.empty
	c.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	if empty {
		return []byte{}, nil
	}
	return json.Marshal(scope)
}

// CanonicalResponse 把响应绑定与加密体序列化为确定性 JSON。
func (c *testCanonicalizer) CanonicalResponse(
	binding ResponseBinding,
	issuedAt time.Time,
	status int,
	body *EncryptedBody,
) ([]byte, error) {
	c.mu.Lock()
	c.responseCalls++
	fail := c.fail
	empty := c.empty
	c.mu.Unlock()
	if fail != nil {
		return nil, fail
	}
	if empty {
		return []byte{}, nil
	}
	return json.Marshal(struct {
		Binding  ResponseBinding
		IssuedAt time.Time
		Status   int
		Body     *EncryptedBody
	}{Binding: binding, IssuedAt: issuedAt, Status: status, Body: body})
}

// requestCount 返回请求规范化调用次数。
func (c *testCanonicalizer) requestCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.requestCalls
}

// fakeNonceBarrier 是带原子占用的内存屏障替身，可注入错误与回执篡改。
type fakeNonceBarrier struct {
	mu             sync.Mutex
	clock          *testClock
	entries        map[string]time.Time
	claims         []NonceClaim
	claimErr       error
	beforeClaim    func(NonceClaim)
	receiptMutator func(*NonceReceipt)
}

var _ INonceBarrier = (*fakeNonceBarrier)(nil)

// Claim 原子检查是否存在未过期占用，再写入新占用并返回默认写端代次回执。
func (b *fakeNonceBarrier) Claim(ctx context.Context, claim NonceClaim) (NonceReceipt, error) {
	if b.beforeClaim != nil {
		b.beforeClaim(claim)
	}
	if ctx == nil || ctx.Err() != nil {
		return NonceReceipt{}, fmt.Errorf("占用上下文已结束")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.claims = append(b.claims, claim)
	if b.claimErr != nil {
		return NonceReceipt{}, b.claimErr
	}
	key := claim.Scope + "\x00" + claim.Nonce
	if expiry, exists := b.entries[key]; exists && expiry.After(b.clock.Now()) {
		return NonceReceipt{}, fmt.Errorf("Nonce 已被占用")
	}
	b.entries[key] = claim.ExpiresAt
	receipt := NonceReceipt{
		Scope:            claim.Scope,
		Nonce:            claim.Nonce,
		ExpiresAt:        claim.ExpiresAt,
		WriterGeneration: "writer-generation-7",
		Evidence:         []byte("write-fence-evidence"),
	}
	if b.receiptMutator != nil {
		b.receiptMutator(&receipt)
	}
	return receipt, nil
}

// claimCount 返回屏障收到的占用尝试次数。
func (b *fakeNonceBarrier) claimCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.claims)
}

// lastClaim 返回最后一次占用请求。
func (b *fakeNonceBarrier) lastClaim() (NonceClaim, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.claims) == 0 {
		return NonceClaim{}, false
	}
	return b.claims[len(b.claims)-1], true
}

// eventLog 记录安全门与认证接口的调用顺序。
type eventLog struct {
	mu     sync.Mutex
	events []string
}

// add 追加一个事件。
func (e *eventLog) add(event string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, event)
}

// snapshot 返回事件副本。
func (e *eventLog) snapshot() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.events...)
}

// fakeIngressGate 记录安全门调用并返回可配置的不透明栅栏。
type fakeIngressGate struct {
	mu            sync.Mutex
	calls         []NonceReceipt
	fence         any
	err           error
	nilFence      bool
	typedNilFence bool
	events        *eventLog
}

var _ IIngressGate = (*fakeIngressGate)(nil)

// Admit 记录凭据并按配置返回栅栏或错误。
func (g *fakeIngressGate) Admit(ctx context.Context, receipt NonceReceipt) (any, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, receipt)
	if g.events != nil {
		g.events.add("gate")
	}
	if g.err != nil {
		return nil, g.err
	}
	if g.nilFence {
		return nil, nil
	}
	if g.typedNilFence {
		var fence *struct{}
		return fence, nil
	}
	return g.fence, nil
}

// callCount 返回安全门调用次数。
func (g *fakeIngressGate) callCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.calls)
}

// lastReceipt 返回最后一次收到的防重放凭据。
func (g *fakeIngressGate) lastReceipt() (NonceReceipt, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.calls) == 0 {
		return NonceReceipt{}, false
	}
	return g.calls[len(g.calls)-1], true
}

// fakeAuthenticator 用令牌映射返回身份并记录调用。
type fakeAuthenticator struct {
	mu     sync.Mutex
	tokens map[string]Identity
	calls  []string
	err    error
	events *eventLog
}

var _ IAuthenticator = (*fakeAuthenticator)(nil)

// Authenticate 按映射返回最小身份；未命中或注入错误时返回错误。
func (a *fakeAuthenticator) Authenticate(ctx context.Context, bearer string) (Identity, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, bearer)
	if a.events != nil {
		a.events.add("auth")
	}
	if a.err != nil {
		return Identity{}, a.err
	}
	identity, exists := a.tokens[bearer]
	if !exists {
		return Identity{}, fmt.Errorf("未知访问凭证")
	}
	return identity, nil
}

// callCount 返回认证调用次数。
func (a *fakeAuthenticator) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

// fakeLimiter 是可配置的限流器替身。
type fakeLimiter struct {
	mu      sync.Mutex
	allowed bool
	err     error
	keys    []string
}

var _ IRateLimiter = (*fakeLimiter)(nil)

// Allow 记录限流键并返回配置的允许结果或错误。
func (l *fakeLimiter) Allow(ctx context.Context, key string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.keys = append(l.keys, key)
	return l.allowed, l.err
}

// lockedBuffer 是并发安全的日志缓冲。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write 写入日志字节。
func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String 返回当前日志文本副本。
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testWireMetadata 是测试编解码器使用的元数据形态，不代表生产线格式。
type testWireMetadata struct {
	SigningKeyID string    `json:"signing_key_id"`
	Signature    []byte    `json:"signature"`
	IssuedAt     time.Time `json:"issued_at"`
	Nonce        string    `json:"nonce"`
	Scope        string    `json:"scope"`
	Purpose      string    `json:"purpose"`
	BodyKeyID    string    `json:"body_key_id"`
	BodyNonce    []byte    `json:"body_nonce"`
}

// testCodec 是测试专用编解码器；元数据放在测试请求头中，密文放在原始请求体。
type testCodec struct {
	mu          sync.Mutex
	decodeCalls int
	encodeCalls int
	decodeErr   error
	encodeErr   error
	last        ProtectedResponse
	hasLast     bool
}

var _ ITransportCodec = (*testCodec)(nil)

// DecodeRequest 从测试头解码候选元数据，并用实际请求体构造封装请求体。
func (c *testCodec) DecodeRequest(input TransportInput) (RequestEnvelope, error) {
	c.mu.Lock()
	c.decodeCalls++
	decodeErr := c.decodeErr
	c.mu.Unlock()
	if decodeErr != nil {
		return RequestEnvelope{}, decodeErr
	}
	encoded := input.Header.Get(_testEnvelopeHeader)
	if encoded == "" {
		return RequestEnvelope{}, fmt.Errorf("缺少测试信封头")
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return RequestEnvelope{}, fmt.Errorf("解码测试信封头失败: %w", err)
	}
	var meta testWireMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return RequestEnvelope{}, fmt.Errorf("解析测试信封头失败: %w", err)
	}
	var body *EncryptedBody
	if input.Method != http.MethodGet && len(input.Body) > 0 {
		body = &EncryptedBody{
			KeyID:      meta.BodyKeyID,
			Nonce:      append([]byte(nil), meta.BodyNonce...),
			Ciphertext: append([]byte(nil), input.Body...),
		}
	}
	return RequestEnvelope{
		SigningKeyID: meta.SigningKeyID,
		Signature:    meta.Signature,
		IssuedAt:     meta.IssuedAt,
		Nonce:        meta.Nonce,
		Scope:        meta.Scope,
		Purpose:      meta.Purpose,
		Body:         body,
	}, nil
}

// EncodeResponse 把受保护响应序列化为测试 JSON 并记录最后一次结果。
func (c *testCodec) EncodeResponse(response ProtectedResponse) (EncodedResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.encodeCalls++
	if c.encodeErr != nil {
		return EncodedResponse{}, c.encodeErr
	}
	raw, err := json.Marshal(response)
	if err != nil {
		return EncodedResponse{}, err
	}
	c.last = response
	c.hasLast = true
	return EncodedResponse{ContentType: "application/json; charset=utf-8", Body: raw}, nil
}

// decodeCount 返回解码调用次数。
func (c *testCodec) decodeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.decodeCalls
}

// encodeCount 返回编码调用次数。
func (c *testCodec) encodeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.encodeCalls
}

// lastProtected 返回最后一次编码的受保护响应。
func (c *testCodec) lastProtected() (ProtectedResponse, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.hasLast
}

// testRequestSpec 描述一条将要被测试编解码器与规范化器保护的请求。
type testRequestSpec struct {
	Method          string
	Path            string
	PathParams      map[string]string
	Query           url.Values
	Authorization   string
	Cookie          string
	Purpose         string
	Nonce           string
	IssuedAt        time.Time
	SigningKeyID    string
	EncryptionKeyID string
	Plaintext       []byte
	CorruptSealed   bool
}

// testFixture 汇集一次测试使用的受控时钟、替身、密钥与日志。
type testFixture struct {
	clock         *testClock
	canonicalizer *testCanonicalizer
	codec         *testCodec
	barrier       *fakeNonceBarrier
	gate          *fakeIngressGate
	auth          *fakeAuthenticator
	limiter       *fakeLimiter
	events        *eventLog
	responder     *handler.ErrorResponder
	logBuf        *lockedBuffer
	options       PipelineOptions
	signMaterials []KeyMaterial
	encMaterials  []KeyMaterial
}

// newTestFixture 构造带合成密钥、受控时钟与全部依赖替身的测试夹具。
func newTestFixture(tb testing.TB) *testFixture {
	tb.Helper()
	clock := &testClock{now: time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)}
	signMaterials := []KeyMaterial{
		{ID: _testSignA, Secret: testSecret(0x11)},
		{ID: _testSignOld, Secret: testSecret(0x12)},
		{ID: _testSignB, Secret: testSecret(0x13)},
	}
	encMaterials := []KeyMaterial{
		{ID: _testEncA, Secret: testSecret(0x21)},
		{ID: _testEncOld, Secret: testSecret(0x22)},
		{ID: _testEncB, Secret: testSecret(0x23)},
	}
	signKeys, err := NewSigningKeyRing(_testSignA, signMaterials)
	if err != nil {
		tb.Fatalf("创建签名密钥环失败: got err=%v, want err=nil", err)
	}
	encKeys, err := NewEncryptionKeyRing(_testEncA, encMaterials)
	if err != nil {
		tb.Fatalf("创建加密密钥环失败: got err=%v, want err=nil", err)
	}
	responder, err := handler.NewErrorResponder(nil)
	if err != nil {
		tb.Fatalf("创建响应器失败: got err=%v, want err=nil", err)
	}
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	events := &eventLog{}
	limiter := &fakeLimiter{allowed: true}
	canonicalizer := &testCanonicalizer{}
	codec := &testCodec{}
	barrier := &fakeNonceBarrier{clock: clock, entries: make(map[string]time.Time)}
	gate := &fakeIngressGate{fence: "fence-token-1", events: events}
	auth := &fakeAuthenticator{
		tokens: map[string]Identity{
			_testBearer: {TenantKey: "tenant-1", AccountID: "account-1", SessionID: "session-1"},
		},
		events: events,
	}
	options := PipelineOptions{
		Clock:            clock,
		Responder:        responder,
		Logger:           logger,
		RateLimiter:      limiter,
		MaxRequestBytes:  4096,
		MaxResponseBytes: 4096,
		Protection: ProtectionOptions{
			Scope:          _testScope,
			RequestWindow:  30 * time.Second,
			NonceRetention: 2 * time.Minute,
			SigningKeys:    signKeys,
			EncryptionKeys: encKeys,
			Canonicalizer:  canonicalizer,
			Codec:          codec,
			NonceBarrier:   barrier,
			IngressGate:    gate,
			Authenticator:  auth,
		},
	}
	return &testFixture{
		clock:         clock,
		canonicalizer: canonicalizer,
		codec:         codec,
		barrier:       barrier,
		gate:          gate,
		auth:          auth,
		limiter:       limiter,
		events:        events,
		responder:     responder,
		logBuf:        logBuf,
		options:       options,
		signMaterials: signMaterials,
		encMaterials:  encMaterials,
	}
}

// buildTestPipeline 用夹具选项构建管线，失败时终止当前测试。
func buildTestPipeline(tb testing.TB, options PipelineOptions) *Pipeline {
	tb.Helper()
	pipeline, err := BuildPipeline(options)
	if err != nil {
		tb.Fatalf("构建中间件管线失败: got err=%v, want err=nil", err)
	}
	return pipeline
}

// pipeline 用夹具默认选项构建管线。
func (f *testFixture) pipeline(tb testing.TB) *Pipeline {
	tb.Helper()
	return buildTestPipeline(tb, f.options)
}

// normalizeSpec 补齐测试请求的默认字段；只用于测试夹具，不代表生产默认值。
func (f *testFixture) normalizeSpec(spec testRequestSpec) testRequestSpec {
	if spec.Method == "" {
		spec.Method = http.MethodPost
	}
	if spec.Path == "" {
		spec.Path = "/v1/test"
	}
	if spec.Purpose == "" {
		spec.Purpose = _testPurpose
	}
	if spec.Nonce == "" {
		spec.Nonce = _testNonce
	}
	if spec.IssuedAt.IsZero() {
		spec.IssuedAt = f.clock.Now()
	}
	if spec.SigningKeyID == "" {
		spec.SigningKeyID = _testSignA
	}
	if spec.EncryptionKeyID == "" {
		spec.EncryptionKeyID = _testEncA
	}
	return spec
}

// parts 构造与真实传输等价的输入、候选信封和期望的响应绑定。
func (f *testFixture) parts(tb testing.TB, spec testRequestSpec) (TransportInput, RequestEnvelope, ResponseBinding) {
	tb.Helper()
	spec = f.normalizeSpec(spec)
	var body *EncryptedBody
	if spec.Method != http.MethodGet && spec.Plaintext != nil {
		encKey, exists := f.options.Protection.EncryptionKeys.get(spec.EncryptionKeyID)
		if !exists {
			tb.Fatalf("测试请求引用了未注入的加密密钥: got keyID=%q, want 已注入", spec.EncryptionKeyID)
		}
		sealed, err := sealAESGCM(spec.EncryptionKeyID, encKey, spec.Plaintext)
		if err != nil {
			tb.Fatalf("测试请求加密失败: got err=%v, want err=nil", err)
		}
		if spec.CorruptSealed && len(sealed.Ciphertext) > 0 {
			sealed.Ciphertext[len(sealed.Ciphertext)-1] ^= 0xFF
		}
		body = sealed
	}
	header := make(http.Header)
	if spec.Authorization != "" {
		header.Set("Authorization", spec.Authorization)
	}
	if spec.Cookie != "" {
		header.Set("Cookie", spec.Cookie)
	}
	input := TransportInput{
		Method:     spec.Method,
		Path:       spec.Path,
		PathParams: cloneStringMap(spec.PathParams),
		Query:      cloneQuery(spec.Query),
		Header:     header,
	}
	if body != nil {
		input.Body = append([]byte(nil), body.Ciphertext...)
	}
	scope := SigningScope{
		Method:        input.Method,
		Path:          input.Path,
		PathParams:    cloneStringMap(input.PathParams),
		Query:         cloneQuery(input.Query),
		Authorization: header.Get("Authorization"),
		Purpose:       spec.Purpose,
		IssuedAt:      spec.IssuedAt,
		Nonce:         spec.Nonce,
		Scope:         f.options.Protection.Scope,
		SigningKeyID:  spec.SigningKeyID,
		Body:          cloneEncryptedBody(body),
	}
	canonical, err := f.canonicalizer.CanonicalRequest(scope)
	if err != nil {
		tb.Fatalf("测试请求规范化失败: got err=%v, want err=nil", err)
	}
	signKey, exists := f.options.Protection.SigningKeys.get(spec.SigningKeyID)
	if !exists {
		tb.Fatalf("测试请求引用了未注入的签名密钥: got keyID=%q, want 已注入", spec.SigningKeyID)
	}
	envelope := RequestEnvelope{
		SigningKeyID: spec.SigningKeyID,
		Signature:    hmacSHA256(signKey, canonical),
		IssuedAt:     spec.IssuedAt,
		Nonce:        spec.Nonce,
		Scope:        f.options.Protection.Scope,
		Purpose:      spec.Purpose,
		Body:         body,
	}
	binding := ResponseBinding{
		Method:        scope.Method,
		Path:          scope.Path,
		Scope:         scope.Scope,
		Nonce:         scope.Nonce,
		RequestDigest: sha256.Sum256(canonical),
	}
	return input, envelope, binding
}

// httpRequest 把测试请求规格构造为带测试信封头的 HTTP 请求。
func (f *testFixture) httpRequest(tb testing.TB, spec testRequestSpec) (*http.Request, ResponseBinding) {
	tb.Helper()
	spec = f.normalizeSpec(spec)
	input, envelope, binding := f.parts(tb, spec)
	target := spec.Path
	if encoded := spec.Query.Encode(); encoded != "" {
		target += "?" + encoded
	}
	var reader io.Reader
	if input.Body != nil {
		reader = bytes.NewReader(input.Body)
	}
	request := httptest.NewRequest(input.Method, target, reader)
	if authorization := input.Header.Get("Authorization"); authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	if cookie := input.Header.Get("Cookie"); cookie != "" {
		request.Header.Set("Cookie", cookie)
	}
	meta := testWireMetadata{
		SigningKeyID: envelope.SigningKeyID,
		Signature:    envelope.Signature,
		IssuedAt:     envelope.IssuedAt,
		Nonce:        envelope.Nonce,
		Scope:        envelope.Scope,
		Purpose:      envelope.Purpose,
	}
	if envelope.Body != nil {
		meta.BodyKeyID = envelope.Body.KeyID
		meta.BodyNonce = envelope.Body.Nonce
	}
	writeTestMetadata(tb, request, meta)
	return request, binding
}

// writeTestMetadata 把候选元数据写入测试请求头。
func writeTestMetadata(tb testing.TB, request *http.Request, meta testWireMetadata) {
	tb.Helper()
	raw, err := json.Marshal(meta)
	if err != nil {
		tb.Fatalf("编码测试元数据失败: got err=%v, want err=nil", err)
	}
	request.Header.Set(_testEnvelopeHeader, base64.RawURLEncoding.EncodeToString(raw))
}

// readTestMetadata 从测试请求头解出候选元数据。
func readTestMetadata(tb testing.TB, request *http.Request) testWireMetadata {
	tb.Helper()
	encoded := request.Header.Get(_testEnvelopeHeader)
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		tb.Fatalf("解码测试元数据失败: got err=%v, want err=nil", err)
	}
	var meta testWireMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		tb.Fatalf("解析测试元数据失败: got err=%v, want err=nil", err)
	}
	return meta
}

// decodeProtectedResponse 从响应体解出受保护响应的测试 JSON 形态。
func decodeProtectedResponse(tb testing.TB, body []byte) ProtectedResponse {
	tb.Helper()
	var response ProtectedResponse
	if err := json.Unmarshal(body, &response); err != nil {
		tb.Fatalf("解码受保护响应失败: got err=%v, want err=nil", err)
	}
	return response
}

// verifyTestResponse 用原请求绑定验证响应，并断言外层状态与受保护状态一致。
func verifyTestResponse(
	tb testing.TB,
	pipeline *Pipeline,
	recorder *httptest.ResponseRecorder,
	binding ResponseBinding,
) (int, []byte) {
	tb.Helper()
	response := decodeProtectedResponse(tb, recorder.Body.Bytes())
	status, plaintext, err := pipeline.VerifyResponse(binding, response)
	if err != nil {
		tb.Fatalf("验证受保护响应失败: got err=%v, want err=nil", err)
	}
	if recorder.Code != status {
		tb.Fatalf("外层状态码 = %d, want %d", recorder.Code, status)
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		tb.Fatalf("受保护响应 Content-Type: got=%q, want application/json; charset=utf-8", contentType)
	}
	return status, plaintext
}

// assertFrameworkEnvelope 断言明文响应是统一响应器写出的框架错误信封。
func assertFrameworkEnvelope(tb testing.TB, body []byte, wantCode float64, wantMsg string) {
	tb.Helper()
	var payload map[string]any
	if err := json.Unmarshal(body, &payload); err != nil {
		tb.Fatalf("响应不是 JSON 框架信封: got err=%v body=%q, want JSON object", err, body)
	}
	if payload["code"] != wantCode {
		tb.Fatalf("code = %#v, want %#v", payload["code"], wantCode)
	}
	if payload["msg"] != wantMsg {
		tb.Fatalf("msg = %#v, want %#v", payload["msg"], wantMsg)
	}
	if _, isProtected := payload["Binding"]; isProtected {
		tb.Fatalf("不可信上下文下不应产生受保护响应: got body=%s, want 不含 Binding", body)
	}
}

// resignResponse 在测试中按当前规范化器重新计算响应签名，用于构造签名有效但内容被篡改的响应。
func (f *testFixture) resignResponse(tb testing.TB, response *ProtectedResponse) {
	tb.Helper()
	canonical, err := f.canonicalizer.CanonicalResponse(
		response.Binding,
		response.IssuedAt,
		response.Status,
		response.Body,
	)
	if err != nil {
		tb.Fatalf("规范化响应失败: got err=%v, want err=nil", err)
	}
	key, exists := f.options.Protection.SigningKeys.get(response.SigningKeyID)
	if !exists {
		tb.Fatalf("测试签名密钥未注入: got keyID=%q, want 已注入", response.SigningKeyID)
	}
	response.Signature = hmacSHA256(key, canonical)
}

// rotatedPipeline 用同一批合成密钥材料但不同的活跃密钥构造轮换后的管线。
func rotatedPipeline(tb testing.TB, f *testFixture, activeSignID string, activeEncID string) *Pipeline {
	tb.Helper()
	options := f.options
	signKeys, err := NewSigningKeyRing(activeSignID, f.signMaterials)
	if err != nil {
		tb.Fatalf("创建轮换签名密钥环失败: got err=%v, want err=nil", err)
	}
	encKeys, err := NewEncryptionKeyRing(activeEncID, f.encMaterials)
	if err != nil {
		tb.Fatalf("创建轮换加密密钥环失败: got err=%v, want err=nil", err)
	}
	options.Protection.SigningKeys = signKeys
	options.Protection.EncryptionKeys = encKeys
	return buildTestPipeline(tb, options)
}

// Test_VerifyRequest_AcceptsValidRequestAndCoversAllFields 校验合法请求的签名范围覆盖全部要素且旧签名密钥可验证。
func Test_VerifyRequest_AcceptsValidRequestAndCoversAllFields(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	spec := testRequestSpec{
		Method:        http.MethodPost,
		Path:          "/v1/accounts/42",
		PathParams:    map[string]string{"id": "42"},
		Query:         url.Values{"page": {"2"}, "size": {"10"}},
		Authorization: "Bearer " + _testBearer,
		Nonce:         "nonce-cover-1",
		Plaintext:     []byte(`{"name":"alice"}`),
	}
	input, envelope, binding := f.parts(t, spec)
	verified, err := pipeline.VerifyRequest(input, envelope)
	if err != nil {
		t.Fatalf("合法请求验签失败: got err=%v, want err=nil", err)
	}
	scope := verified.Scope
	if scope.Method != spec.Method || scope.Path != spec.Path {
		t.Fatalf("已验方法与路径 = %q %q, want %q %q", scope.Method, scope.Path, spec.Method, spec.Path)
	}
	if scope.PathParams["id"] != "42" || scope.Query.Get("page") != "2" || scope.Query.Get("size") != "10" {
		t.Fatalf("已验路径参数或查询不匹配: got params=%+v query=%+v, want id=42 page=2 size=10", scope.PathParams, scope.Query)
	}
	if scope.Authorization != "Bearer "+_testBearer || scope.Purpose != _testPurpose ||
		scope.Nonce != spec.Nonce || scope.Scope != _testScope {
		t.Fatalf("已验签名范围缺少必要字段: got scope=%+v, want Authorization/Purpose/Nonce/Scope 匹配且 Body 完整", scope)
	}
	if scope.Body == nil || scope.Body.KeyID != _testEncA || len(scope.Body.Ciphertext) == 0 {
		t.Fatalf("已验请求体封装缺失: got body=%+v, want KeyID=enc-a 且 Ciphertext 非空", scope.Body)
	}
	canonical, err := f.canonicalizer.CanonicalRequest(scope)
	if err != nil {
		t.Fatalf("规范化已验范围失败: got err=%v, want err=nil", err)
	}
	if verified.Digest != sha256.Sum256(canonical) {
		t.Fatalf("请求摘要与规范字节摘要不一致: got digest=%x, want digest=%x",
			verified.Digest, sha256.Sum256(canonical))
	}
	if binding.RequestDigest != verified.Digest {
		t.Fatalf("期望绑定摘要 = %x, want %x", binding.RequestDigest, verified.Digest)
	}

	t.Run("[BR-20/AC-54] 旧签名密钥在轮换重叠期仍可验证", func(t *testing.T) {
		oldSpec := spec
		oldSpec.SigningKeyID = _testSignOld
		oldSpec.Nonce = "nonce-old-key"
		oldInput, oldEnvelope, _ := f.parts(t, oldSpec)
		if _, err := pipeline.VerifyRequest(oldInput, oldEnvelope); err != nil {
			t.Fatalf("旧签名密钥被拒绝: input signingKeyID=%q nonce=%q, got err=%v, want err=nil",
				oldSpec.SigningKeyID, oldSpec.Nonce, err)
		}
	})
}

// Test_VerifyRequest_RejectsTamperingTimeWindowAndInvalidScope 覆盖范围篡改、时间窗边界、作用域与规范化失败拒绝。
func Test_VerifyRequest_RejectsTamperingTimeWindowAndInvalidScope(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)

	baseSpec := testRequestSpec{
		Method:        http.MethodPost,
		Path:          "/v1/accounts/42",
		PathParams:    map[string]string{"id": "42"},
		Query:         url.Values{"page": {"2"}},
		Authorization: "Bearer " + _testBearer,
		Nonce:         "nonce-tamper",
		Plaintext:     []byte(`{"name":"alice"}`),
	}

	t.Run("[BR-20/AC-54] 被篡改的请求覆盖字段全部拒绝", func(t *testing.T) {
		tests := []struct {
			name     string
			mutate   func(*TransportInput, *RequestEnvelope)
			wantText string
		}{
			{
				name: "方法被改",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.Method = http.MethodPut
				},
				wantText: "签名不匹配",
			},
			{
				name: "路径被改",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.Path = "/v1/accounts/43"
				},
				wantText: "签名不匹配",
			},
			{
				name: "路径参数被改",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.PathParams = map[string]string{"id": "43"}
				},
				wantText: "签名不匹配",
			},
			{
				name: "查询被改",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.Query = url.Values{"page": {"3"}}
				},
				wantText: "签名不匹配",
			},
			{
				name: "授权被改",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.Header.Set("Authorization", "Bearer other-token")
				},
				wantText: "签名不匹配",
			},
			{
				name: "交互用途被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Purpose = "background"
				},
				wantText: "签名不匹配",
			},
			{
				name: "签发时间被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.IssuedAt = envelope.IssuedAt.Add(time.Nanosecond)
				},
				wantText: "签名不匹配",
			},
			{
				name: "Nonce 被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Nonce = "nonce-other"
				},
				wantText: "签名不匹配",
			},
			{
				name: "作用域被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Scope = "bff/other"
				},
				wantText: "作用域不匹配",
			},
			{
				name: "签名密钥标识被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.SigningKeyID = "missing-key"
				},
				wantText: "签名密钥未注入",
			},
			{
				name: "请求体密钥标识被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Body.KeyID = "enc-other"
				},
				wantText: "签名不匹配",
			},
			{
				name: "请求体 nonce 被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Body.Nonce = append([]byte(nil), envelope.Body.Nonce...)
					envelope.Body.Nonce[0] ^= 0xFF
				},
				wantText: "签名不匹配",
			},
			{
				name: "请求体密文被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Body.Ciphertext = append([]byte(nil), envelope.Body.Ciphertext...)
					envelope.Body.Ciphertext[0] ^= 0xFF
				},
				wantText: "签名不匹配",
			},
			{
				name: "签名被改",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Signature = append([]byte(nil), envelope.Signature...)
					envelope.Signature[0] ^= 0xFF
				},
				wantText: "签名不匹配",
			},
			{
				name: "签名被截断",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Signature = envelope.Signature[:8]
				},
				wantText: "签名不匹配",
			},
			{
				name: "交互用途缺失",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Purpose = " "
				},
				wantText: "交互用途或 Nonce 缺失",
			},
			{
				name: "Nonce 缺失",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.Nonce = ""
				},
				wantText: "交互用途或 Nonce 缺失",
			},
			{
				name: "签发时间缺失",
				mutate: func(_ *TransportInput, envelope *RequestEnvelope) {
					envelope.IssuedAt = time.Time{}
				},
				wantText: "签发时间缺失",
			},
			{
				name: "GET 携带请求体",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.Method = http.MethodGet
				},
				wantText: "GET 请求不得携带请求体",
			},
			{
				name: "不支持的方法",
				mutate: func(input *TransportInput, _ *RequestEnvelope) {
					input.Method = http.MethodTrace
				},
				wantText: "HTTP 方法不受支持",
			},
		}
		for _, testCase := range tests {
			t.Run("[BR-20/AC-54] "+testCase.name, func(t *testing.T) {
				input, envelope, _ := f.parts(t, baseSpec)
				testCase.mutate(&input, &envelope)
				verified, err := pipeline.VerifyRequest(input, envelope)
				if err == nil {
					t.Fatalf("篡改后验签未失败: input method=%q path=%q nonce=%q, got err=nil verified=%+v, want error containing %q",
						input.Method, input.Path, envelope.Nonce, verified, testCase.wantText)
				}
				if !strings.Contains(err.Error(), testCase.wantText) {
					t.Fatalf("篡改后验签错误不匹配: input method=%q path=%q nonce=%q, got err=%q, want error containing %q",
						input.Method, input.Path, envelope.Nonce, err.Error(), testCase.wantText)
				}
			})
		}
	})

	t.Run("[BR-20/AC-54] 时间窗边界与过期拒绝", func(t *testing.T) {
		now := f.clock.Now()
		window := f.options.Protection.RequestWindow
		tests := []struct {
			name     string
			now      time.Time
			issuedAt time.Time
			wantOK   bool
		}{
			{name: "恰在窗口过去边界", now: now.Add(window), issuedAt: now, wantOK: true},
			{name: "超过过去边界一纳秒", now: now.Add(window + time.Nanosecond), issuedAt: now, wantOK: false},
			{name: "恰在窗口未来边界", now: now, issuedAt: now.Add(window), wantOK: true},
			{name: "超过未来边界一纳秒", now: now, issuedAt: now.Add(window + time.Nanosecond), wantOK: false},
		}
		for _, testCase := range tests {
			t.Run("[BR-20/AC-54] "+testCase.name, func(t *testing.T) {
				f.clock.set(testCase.now)
				spec := baseSpec
				spec.Nonce = "nonce-window-" + testCase.name
				spec.IssuedAt = testCase.issuedAt
				input, envelope, _ := f.parts(t, spec)
				_, err := pipeline.VerifyRequest(input, envelope)
				if testCase.wantOK && err != nil {
					t.Fatalf("边界内请求被拒绝: got err=%v, want err=nil", err)
				}
				if !testCase.wantOK && (err == nil || !strings.Contains(err.Error(), "时间窗")) {
					t.Fatalf("越窗请求应被拒绝并指出时间窗: got err=%v, want error containing 时间窗", err)
				}
			})
		}
		f.clock.set(now)
	})

	t.Run("[BR-20/AC-54] 规范化器失败或返回空规范时拒绝", func(t *testing.T) {
		input, envelope, _ := f.parts(t, baseSpec)
		f.canonicalizer.fail = errors.New("canonical failed")
		if _, err := pipeline.VerifyRequest(input, envelope); err == nil ||
			!strings.Contains(err.Error(), "规范化签名范围") {
			t.Fatalf("规范化失败应报错: got err=%v, want error containing 规范化签名范围", err)
		}
		f.canonicalizer.fail = nil
		f.canonicalizer.empty = true
		if _, err := pipeline.VerifyRequest(input, envelope); err == nil ||
			!strings.Contains(err.Error(), "签名规范为空") {
			t.Fatalf("空规范应被拒绝: got err=%v, want error containing 签名规范为空", err)
		}
		f.canonicalizer.empty = false
	})
}

// Test_VerifyRequest_PurposeAllowlist 验证已验 purpose 仅接受 Q-09 冻结的四种取值。
func Test_VerifyRequest_PurposeAllowlist(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	base := testRequestSpec{
		Method:    http.MethodPost,
		Path:      "/v1/accounts/42",
		Nonce:     "nonce-purpose-allowlist",
		Plaintext: []byte(`{}`),
	}

	t.Run("[BR-20/AC-54] login/refresh/background/interactive 四种用途均按签名范围返回", func(t *testing.T) {
		for _, purpose := range []string{"login", "refresh", "background", "interactive"} {
			spec := base
			spec.Purpose = purpose
			spec.Nonce = "nonce-purpose-ok-" + purpose
			input, envelope, _ := f.parts(t, spec)
			verified, err := pipeline.VerifyRequest(input, envelope)
			if err != nil {
				t.Fatalf("允许用途 %q 验签失败: got err=%v, want err=nil", purpose, err)
			}
			if verified.Scope.Purpose != purpose {
				t.Fatalf("已验用途 = %q; want %q", verified.Scope.Purpose, purpose)
			}
		}
	})

	t.Run("[BR-20/AC-54] 未知、大小写变体与带空白用途即使签名正确也在业务前拒绝", func(t *testing.T) {
		invalidPurposes := []string{
			"admin.write",
			"Interactive",
			"LOGIN",
			"interactive ",
			" interactive",
			"interactive\n",
			"refresh\t",
		}
		for index, purpose := range invalidPurposes {
			spec := base
			spec.Purpose = purpose
			spec.Nonce = fmt.Sprintf("nonce-purpose-bad-%d", index)
			input, envelope, _ := f.parts(t, spec)
			verified, err := pipeline.VerifyRequest(input, envelope)
			if err == nil {
				t.Fatalf("非法用途 %q 验签未拒绝: got verified=%+v, want error", purpose, verified)
			}
			if !strings.Contains(err.Error(), "交互用途不受支持") {
				t.Fatalf("非法用途 %q 错误 = %q; want 包含 交互用途不受支持", purpose, err.Error())
			}
			if verified.Scope.Purpose != "" {
				t.Fatalf("非法用途 %q 返回了部分已验证范围: got %+v, want 零值", purpose, verified.Scope)
			}
		}
	})
}

// Test_ClaimNonce_AtomicallyBindsScopeWriterGenerationAndReceipt 覆盖 Nonce 回执、写端代次、拒绝路径与并发唯一成功。
func Test_ClaimNonce_AtomicallyBindsScopeWriterGenerationAndReceipt(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	spec := testRequestSpec{Nonce: "nonce-claim-1", Plaintext: []byte(`{"name":"alice"}`)}
	input, envelope, _ := f.parts(t, spec)
	verified, err := pipeline.VerifyRequest(input, envelope)
	if err != nil {
		t.Fatalf("准备已验请求失败: got err=%v, want err=nil", err)
	}
	start := f.clock.Now()
	receipt, err := pipeline.ClaimNonce(context.Background(), verified)
	if err != nil {
		t.Fatalf("合法 Nonce 占用失败: got err=%v, want err=nil", err)
	}
	if receipt.Scope != _testScope || receipt.Nonce != spec.Nonce {
		t.Fatalf("回执作用域或 Nonce: got scope=%q nonce=%q, "+
			"want scope=bff/admin-v1 nonce=nonce-claim-1", receipt.Scope, receipt.Nonce)
	}
	if receipt.WriterGeneration != "writer-generation-7" || string(receipt.Evidence) != "write-fence-evidence" {
		t.Fatalf("回执未携带写端代次证据: got receipt=%+v, want WriterGeneration 非空 Evidence 非空", receipt)
	}
	if !receipt.ExpiresAt.Equal(start.Add(f.options.Protection.NonceRetention)) {
		t.Fatalf("回执到期时间 = %v, want %v", receipt.ExpiresAt, start.Add(f.options.Protection.NonceRetention))
	}
	claim, ok := f.barrier.lastClaim()
	if !ok || claim.Scope != _testScope || claim.Nonce != spec.Nonce || !claim.ExpiresAt.Equal(receipt.ExpiresAt) {
		t.Fatalf("屏障收到的占用请求不匹配: got claim=%+v, want scope/nonce/expiresAt 与回执一致", claim)
	}

	t.Run("[BR-20/AC-54] 重复提交同一 Nonce 被拒绝", func(t *testing.T) {
		if _, err := pipeline.ClaimNonce(context.Background(), verified); err == nil ||
			!strings.Contains(err.Error(), "占用 Nonce 失败") {
			t.Fatalf("重复 Nonce 应被拒绝: got err=%v, want error containing 占用 Nonce 失败", err)
		}
	})

	t.Run("[BR-19/AC-50] 屏障错误不产生回执", func(t *testing.T) {
		f.barrier.claimErr = errors.New("redis security state unknown")
		defer func() { f.barrier.claimErr = nil }()
		other := spec
		other.Nonce = "nonce-claim-error"
		otherInput, otherEnvelope, _ := f.parts(t, other)
		otherVerified, verifyErr := pipeline.VerifyRequest(otherInput, otherEnvelope)
		if verifyErr != nil {
			t.Fatalf("准备已验请求失败: got err=%v, want err=nil", verifyErr)
		}
		receipt, err := pipeline.ClaimNonce(context.Background(), otherVerified)
		if err == nil || !strings.Contains(err.Error(), "redis security state unknown") {
			t.Fatalf("屏障错误应被拒绝并保留原因: got err=%v, want error containing redis security state unknown", err)
		}
		if receipt.WriterGeneration != "" || receipt.Evidence != nil {
			t.Fatalf("屏障错误不应返回可用回执: got receipt=%+v, want WriterGeneration 空且 Evidence nil", receipt)
		}
	})

	t.Run("[BR-19/AC-50] 不完整或错误回执被拒绝", func(t *testing.T) {
		receiptCases := []struct {
			name     string
			mutate   func(*NonceReceipt, *testClock)
			wantText string
		}{
			{
				name:     "作用域不一致",
				mutate:   func(receipt *NonceReceipt, _ *testClock) { receipt.Scope = "bff/other" },
				wantText: "作用域与 Nonce 不匹配",
			},
			{
				name:     "Nonce 不一致",
				mutate:   func(receipt *NonceReceipt, _ *testClock) { receipt.Nonce = "nonce-other" },
				wantText: "作用域与 Nonce 不匹配",
			},
			{
				name:     "缺少写端代次",
				mutate:   func(receipt *NonceReceipt, _ *testClock) { receipt.WriterGeneration = "" },
				wantText: "写端代次",
			},
			{
				name:     "缺少证据",
				mutate:   func(receipt *NonceReceipt, _ *testClock) { receipt.Evidence = nil },
				wantText: "写端代次",
			},
			{
				name:     "到期时间被缩短",
				mutate:   func(receipt *NonceReceipt, _ *testClock) { receipt.ExpiresAt = receipt.ExpiresAt.Add(-time.Second) },
				wantText: "有效期不足或已过期",
			},
			{
				name:     "回执已过期",
				mutate:   func(receipt *NonceReceipt, clock *testClock) { receipt.ExpiresAt = clock.Now() },
				wantText: "有效期不足或已过期",
			},
		}
		for _, testCase := range receiptCases {
			t.Run("[BR-19/AC-50] "+testCase.name, func(t *testing.T) {
				local := newTestFixture(t)
				local.clock.set(f.clock.Now())
				localPipeline := local.pipeline(t)
				local.barrier.receiptMutator = func(receipt *NonceReceipt) {
					testCase.mutate(receipt, local.clock)
				}
				spec := testRequestSpec{Nonce: "nonce-receipt-" + testCase.name, Plaintext: []byte(`{}`)}
				in, env, _ := local.parts(t, spec)
				verifiedLocal, verifyErr := localPipeline.VerifyRequest(in, env)
				if verifyErr != nil {
					t.Fatalf("准备已验请求失败: got err=%v, want err=nil", verifyErr)
				}
				if _, err := localPipeline.ClaimNonce(context.Background(), verifiedLocal); err == nil ||
					!strings.Contains(err.Error(), testCase.wantText) {
					t.Fatalf("回执异常应被拒绝并指出: input wantText=%q, got err=%v, want error containing wantText", testCase.wantText, err)
				}
			})
		}
	})

	t.Run("[BR-20/AC-54] 已验证范围作用域不匹配时拒绝占用", func(t *testing.T) {
		mutated := verified
		mutated.Scope.Scope = "bff/other"
		if _, err := pipeline.ClaimNonce(context.Background(), mutated); err == nil {
			t.Fatalf("作用域不匹配的已验证范围不应占用 Nonce: input scope=%q nonce=%q, got err=nil, want err!=nil",
				mutated.Scope.Scope, mutated.Scope.Nonce)
		}
	})

	t.Run("[BR-19/AC-50] 同 Nonce 并发竞用仅一个成功", func(t *testing.T) {
		local := newTestFixture(t)
		localPipeline := local.pipeline(t)
		in, env, _ := local.parts(t, testRequestSpec{Nonce: "nonce-race", Plaintext: []byte(`{}`)})
		verifiedLocal, verifyErr := localPipeline.VerifyRequest(in, env)
		if verifyErr != nil {
			t.Fatalf("准备已验请求失败: got err=%v, want err=nil", verifyErr)
		}
		const contenders = 8
		var arrived sync.WaitGroup
		arrived.Add(contenders)
		release := make(chan struct{})
		local.barrier.beforeClaim = func(NonceClaim) {
			arrived.Done()
			<-release
		}
		results := make(chan error, contenders)
		for index := 0; index < contenders; index++ {
			go func() {
				_, err := localPipeline.ClaimNonce(context.Background(), verifiedLocal)
				results <- err
			}()
		}
		go func() {
			arrived.Wait()
			close(release)
		}()
		successes := 0
		failures := 0
		for index := 0; index < contenders; index++ {
			if err := <-results; err == nil {
				successes++
			} else {
				failures++
			}
		}
		if successes != 1 || failures != contenders-1 {
			t.Fatalf("并发占用成功 %d 次、失败 %d 次, want 1/%d", successes, failures, contenders-1)
		}
	})

	t.Run("[BR-20/AC-54] 不同作用域的同 Nonce 不互相占用且时钟驱动到期", func(t *testing.T) {
		first := newTestFixture(t)
		first.clock.set(time.Date(2026, time.January, 3, 0, 0, 0, 0, time.UTC))
		second := newTestFixture(t)
		second.clock = first.clock
		second.options.Clock = first.clock
		second.options.Protection.NonceBarrier = first.barrier
		second.options.Protection.Scope = "bff/admin-v2"
		firstPipeline := first.pipeline(t)
		secondPipeline := buildTestPipeline(t, second.options)

		firstIn, firstEnv, _ := first.parts(t, testRequestSpec{Nonce: "nonce-shared", Plaintext: []byte(`{}`)})
		firstVerified, err := firstPipeline.VerifyRequest(firstIn, firstEnv)
		if err != nil {
			t.Fatalf("准备第一作用域请求失败: got err=%v, want err=nil", err)
		}
		secondIn, secondEnv, _ := second.parts(t, testRequestSpec{Nonce: "nonce-shared", Plaintext: []byte(`{}`)})
		secondVerified, err := secondPipeline.VerifyRequest(secondIn, secondEnv)
		if err != nil {
			t.Fatalf("准备第二作用域请求失败: got err=%v, want err=nil", err)
		}
		if _, err := firstPipeline.ClaimNonce(context.Background(), firstVerified); err != nil {
			t.Fatalf("第一作用域占用失败: got err=%v, want err=nil", err)
		}
		if _, err := secondPipeline.ClaimNonce(context.Background(), secondVerified); err != nil {
			t.Fatalf("不同作用域同 Nonce 不应冲突: got err=%v, want err=nil", err)
		}
		claim, _ := first.barrier.lastClaim()
		wantExpiry := first.clock.Now().Add(first.options.Protection.NonceRetention)
		if !claim.ExpiresAt.Equal(wantExpiry) {
			t.Fatalf("注入时钟驱动的到期时间 = %v, want %v", claim.ExpiresAt, wantExpiry)
		}
	})
}

// Test_ProtectResponse_RoundTripsOriginalRequestBinding 校验响应封装、原请求绑定与不同原请求拒绝。
func Test_ProtectResponse_RoundTripsOriginalRequestBinding(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	_, _, binding := f.parts(t, testRequestSpec{
		Path:          "/v1/accounts/42",
		PathParams:    map[string]string{"id": "42"},
		Query:         url.Values{"page": {"1"}},
		Nonce:         "nonce-response-1",
		Plaintext:     []byte(`{"name":"alice"}`),
		Authorization: "Bearer " + _testBearer,
	})
	plaintext := []byte(`{"code":0,"data":"alice"}`)
	response, err := pipeline.ProtectResponse(binding, http.StatusOK, plaintext)
	if err != nil {
		t.Fatalf("保护响应失败: got err=%v, want err=nil", err)
	}
	if response.Body == nil || response.Body.KeyID != _testEncA || response.Body.Nonce == nil {
		t.Fatalf("响应加密体不完整: got body=%+v, want KeyID=enc-a 且 Nonce 非空", response.Body)
	}
	if response.SigningKeyID != _testSignA || len(response.Signature) == 0 {
		t.Fatalf("响应签名信息不完整: got response=%+v, want SigningKeyID=sign-a 且 Signature 非空", response)
	}
	if !response.IssuedAt.Equal(f.clock.Now()) || response.Status != http.StatusOK {
		t.Fatalf("响应元数据: got issuedAt=%v status=%d, want issuedAt=now status=200", response.IssuedAt, response.Status)
	}
	if bytes.Contains(response.Body.Ciphertext, []byte("alice")) {
		t.Fatalf("响应密文泄露明文: input plaintext=%q, got ciphertext=%q, want 不含该明文",
			"alice", response.Body.Ciphertext)
	}
	status, decoded, err := pipeline.VerifyResponse(binding, response)
	if err != nil {
		t.Fatalf("合法响应验证失败: got err=%v, want err=nil", err)
	}
	if status != http.StatusOK || !bytes.Equal(decoded, plaintext) {
		t.Fatalf("已解响应 = %d %q, want 200 %q", status, decoded, plaintext)
	}

	t.Run("[BR-20/AC-55] 只有原请求绑定可接纳响应", func(t *testing.T) {
		mutations := []struct {
			name   string
			mutate func(*ResponseBinding)
		}{
			{name: "方法不同", mutate: func(binding *ResponseBinding) { binding.Method = http.MethodPut }},
			{name: "路径不同", mutate: func(binding *ResponseBinding) { binding.Path = "/v1/other" }},
			{name: "作用域不同", mutate: func(binding *ResponseBinding) { binding.Scope = "bff/other" }},
			{name: "Nonce 不同", mutate: func(binding *ResponseBinding) { binding.Nonce = "nonce-other" }},
			{name: "请求摘要不同", mutate: func(binding *ResponseBinding) { binding.RequestDigest[0] ^= 0xFF }},
		}
		for _, testCase := range mutations {
			t.Run("[BR-20/AC-55] "+testCase.name, func(t *testing.T) {
				other := binding
				testCase.mutate(&other)
				if _, _, err := pipeline.VerifyResponse(other, response); err == nil ||
					!strings.Contains(err.Error(), "不匹配") {
					t.Fatalf("不同原请求不应接受该响应: got err=%v, want error containing 不匹配", err)
				}
			})
		}
	})
}

// Test_ProtectResponse_RejectsTamperedExpiredAndMalformedResponses 覆盖响应签名、密文、元数据与时间窗拒绝。
func Test_ProtectResponse_RejectsTamperedExpiredAndMalformedResponses(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	_, _, binding := f.parts(t, testRequestSpec{
		Nonce:     "nonce-response-tamper",
		Plaintext: []byte(`{"name":"alice"}`),
	})
	response, err := pipeline.ProtectResponse(binding, http.StatusOK, []byte(`{"data":"ok"}`))
	if err != nil {
		t.Fatalf("准备受保护响应失败: got err=%v, want err=nil", err)
	}

	t.Run("[BR-20/AC-55] 响应签名与字段被篡改时拒绝", func(t *testing.T) {
		tests := []struct {
			name     string
			mutate   func(*ProtectedResponse)
			wantText string
		}{
			{
				name: "签名被改",
				mutate: func(response *ProtectedResponse) {
					response.Signature = append([]byte(nil), response.Signature...)
					response.Signature[0] ^= 0xFF
				},
				wantText: "签名不匹配",
			},
			{
				name: "密文被改",
				mutate: func(response *ProtectedResponse) {
					response.Body = cloneEncryptedBody(response.Body)
					response.Body.Ciphertext[0] ^= 0xFF
				},
				wantText: "签名不匹配",
			},
			{
				name: "nonce 被改",
				mutate: func(response *ProtectedResponse) {
					response.Body = cloneEncryptedBody(response.Body)
					response.Body.Nonce[0] ^= 0xFF
				},
				wantText: "签名不匹配",
			},
			{
				name: "加密密钥标识被改",
				mutate: func(response *ProtectedResponse) {
					response.Body = cloneEncryptedBody(response.Body)
					response.Body.KeyID = _testEncOld
				},
				wantText: "签名不匹配",
			},
			{
				name: "状态被改",
				mutate: func(response *ProtectedResponse) {
					response.Status = http.StatusCreated
				},
				wantText: "签名不匹配",
			},
			{
				name: "签发时间被改",
				mutate: func(response *ProtectedResponse) {
					response.IssuedAt = response.IssuedAt.Add(time.Nanosecond)
				},
				wantText: "签名不匹配",
			},
			{
				name: "签名密钥标识未知",
				mutate: func(response *ProtectedResponse) {
					response.SigningKeyID = "missing-key"
				},
				wantText: "签名密钥未注入",
			},
			{
				name: "响应体缺失",
				mutate: func(response *ProtectedResponse) {
					response.Body = nil
				},
				wantText: "响应体缺失",
			},
			{
				name: "状态码非法",
				mutate: func(response *ProtectedResponse) {
					response.Status = 99
				},
				wantText: "HTTP 状态码不合法",
			},
		}
		for _, testCase := range tests {
			t.Run("[BR-20/AC-55] "+testCase.name, func(t *testing.T) {
				mutated := response
				if response.Body != nil {
					mutated.Body = cloneEncryptedBody(response.Body)
				}
				testCase.mutate(&mutated)
				if _, _, err := pipeline.VerifyResponse(binding, mutated); err == nil ||
					!strings.Contains(err.Error(), testCase.wantText) {
					t.Fatalf("篡改响应应被拒绝并指出: input wantText=%q, got err=%v, want error containing wantText", testCase.wantText, err)
				}
			})
		}
	})

	t.Run("[BR-20/AC-55] 签名有效但密文损坏时解密失败", func(t *testing.T) {
		mutated := response
		mutated.Body = cloneEncryptedBody(response.Body)
		mutated.Body.Ciphertext[0] ^= 0xFF
		// 用原签名密钥重新签名，确保拒绝来自解密阶段而不是签名阶段。
		canonical, err := f.canonicalizer.CanonicalResponse(
			mutated.Binding, mutated.IssuedAt, mutated.Status, mutated.Body,
		)
		if err != nil {
			t.Fatalf("规范化响应失败: got err=%v, want err=nil", err)
		}
		key, _ := f.options.Protection.SigningKeys.get(mutated.SigningKeyID)
		mutated.Signature = hmacSHA256(key, canonical)
		if _, _, err := pipeline.VerifyResponse(binding, mutated); err == nil ||
			!strings.Contains(err.Error(), "解密失败") {
			t.Fatalf("损坏密文应解密失败: got err=%v, want error containing 解密失败", err)
		}
	})

	t.Run("[BR-20/AC-55] 用错误密钥签名时拒绝", func(t *testing.T) {
		mutated := response
		canonical, err := f.canonicalizer.CanonicalResponse(
			mutated.Binding, mutated.IssuedAt, mutated.Status, mutated.Body,
		)
		if err != nil {
			t.Fatalf("规范化响应失败: got err=%v, want err=nil", err)
		}
		mutated.Signature = hmacSHA256(testSecret(0x7F), canonical)
		if _, _, err := pipeline.VerifyResponse(binding, mutated); err == nil ||
			!strings.Contains(err.Error(), "签名不匹配") {
			t.Fatalf("错误密钥签名应被拒绝: got err=%v, want error containing 签名不匹配", err)
		}
	})

	t.Run("[BR-20/AC-55] 超出响应时间窗时拒绝", func(t *testing.T) {
		now := f.clock.Now()
		window := f.options.Protection.RequestWindow
		f.clock.set(now.Add(window))
		if _, _, err := pipeline.VerifyResponse(binding, response); err != nil {
			t.Fatalf("恰在边界上的响应应可验证: got err=%v, want err=nil", err)
		}
		f.clock.set(now.Add(window + time.Nanosecond))
		if _, _, err := pipeline.VerifyResponse(binding, response); err == nil ||
			!strings.Contains(err.Error(), "时间窗") {
			t.Fatalf("越窗响应应被拒绝: got err=%v, want error containing 时间窗", err)
		}
		f.clock.set(now)
	})
}

// Test_ProtectResponse_EnforcesLimitAndSupportsIndependentKeyRotation 覆盖响应明文上限边界与独立密钥轮换。
func Test_ProtectResponse_EnforcesLimitAndSupportsIndependentKeyRotation(t *testing.T) {
	t.Run("[BR-22/AC-58] 响应明文上限精确边界", func(t *testing.T) {
		f := newTestFixture(t)
		f.options.MaxResponseBytes = 16
		pipeline := buildTestPipeline(t, f.options)
		_, _, binding := f.parts(t, testRequestSpec{Nonce: "nonce-response-limit", Plaintext: []byte(`{}`)})

		atLimit := bytes.Repeat([]byte("a"), 16)
		response, err := pipeline.ProtectResponse(binding, http.StatusOK, atLimit)
		if err != nil {
			t.Fatalf("恰好达到上限的响应应受保护: got err=%v, want err=nil", err)
		}
		if _, _, err := pipeline.VerifyResponse(binding, response); err != nil {
			t.Fatalf("上限内响应应可验证: got err=%v, want err=nil", err)
		}
		if _, err := pipeline.ProtectResponse(binding, http.StatusOK, append(atLimit, 'b')); err == nil ||
			!strings.Contains(err.Error(), "超过上限") {
			t.Fatalf("超过上限的响应应被拒绝: got err=%v, want error containing 超过上限", err)
		}
	})

	t.Run("[BR-20/AC-54] 独立的签名与加密密钥轮换均保留旧密钥校验", func(t *testing.T) {
		f := newTestFixture(t)
		base := f.pipeline(t)
		_, _, binding := f.parts(t, testRequestSpec{
			Nonce:     "nonce-rotation-response",
			Plaintext: []byte(`{"name":"alice"}`),
		})
		oldResponse, err := base.ProtectResponse(binding, http.StatusOK, []byte(`older`))
		if err != nil {
			t.Fatalf("旧活跃密钥保护失败: got err=%v, want err=nil", err)
		}
		if oldResponse.SigningKeyID != _testSignA || oldResponse.Body.KeyID != _testEncA {
			t.Fatalf("响应用密钥 = %q/%q, want %q/%q", oldResponse.SigningKeyID, oldResponse.Body.KeyID, _testSignA, _testEncA)
		}
		rotated := rotatedPipeline(t, f, _testSignB, _testEncB)
		if _, _, err := rotated.VerifyResponse(binding, oldResponse); err != nil {
			t.Fatalf("轮换后旧密钥响应应可验证: got err=%v, want err=nil", err)
		}
		newResponse, err := rotated.ProtectResponse(binding, http.StatusOK, []byte(`newer`))
		if err != nil {
			t.Fatalf("轮换后保护失败: got err=%v, want err=nil", err)
		}
		if newResponse.SigningKeyID != _testSignB || newResponse.Body.KeyID != _testEncB {
			t.Fatalf("轮换后响应用密钥 = %q/%q, want %q/%q", newResponse.SigningKeyID, newResponse.Body.KeyID, _testSignB, _testEncB)
		}
		if _, _, err := base.VerifyResponse(binding, newResponse); err != nil {
			t.Fatalf("旧管线仍保留新密钥时应可验证: got err=%v, want err=nil", err)
		}
		onlyEncryptionRotated := rotatedPipeline(t, f, _testSignA, _testEncB)
		mixed, err := onlyEncryptionRotated.ProtectResponse(binding, http.StatusCreated, []byte(`mixed`))
		if err != nil {
			t.Fatalf("仅加密密钥轮换后保护失败: got err=%v, want err=nil", err)
		}
		if mixed.SigningKeyID != _testSignA || mixed.Body.KeyID != _testEncB {
			t.Fatalf("独立轮换后响应用密钥 = %q/%q, want %q/%q", mixed.SigningKeyID, mixed.Body.KeyID, _testSignA, _testEncB)
		}
		if _, _, err := rotated.VerifyResponse(binding, mixed); err != nil {
			t.Fatalf("独立轮换后响应不可验证: got err=%v, want err=nil", err)
		}
	})

	t.Run("[BR-20/AC-54] 请求可用轮换重叠期的旧密钥通过验证", func(t *testing.T) {
		f := newTestFixture(t)
		rotated := rotatedPipeline(t, f, _testSignB, _testEncB)
		spec := testRequestSpec{
			Nonce:           "nonce-rotation-request",
			SigningKeyID:    _testSignOld,
			EncryptionKeyID: _testEncOld,
			Plaintext:       []byte(`{"name":"alice"}`),
		}
		input, envelope, _ := f.parts(t, spec)
		if _, err := rotated.VerifyRequest(input, envelope); err != nil {
			t.Fatalf("轮换重叠期旧签名密钥请求应可验证: got err=%v, want err=nil", err)
		}
	})
}

// Test_ProtectResponse_ResponseFromTamperedRequestIsRejectedByBinding 校验另一原请求不可接纳该响应。
func Test_ProtectResponse_ResponseFromTamperedRequestIsRejectedByBinding(t *testing.T) {
	f := newTestFixture(t)
	pipeline := f.pipeline(t)
	partsA := testRequestSpec{Nonce: "nonce-binding-a", Plaintext: []byte(`{"name":"alice"}`)}
	partsB := testRequestSpec{Nonce: "nonce-binding-b", Plaintext: []byte(`{"name":"alice"}`)}
	_, _, bindingA := f.parts(t, partsA)
	_, _, bindingB := f.parts(t, partsB)
	response, err := pipeline.ProtectResponse(bindingA, http.StatusOK, []byte(`{"data":"ok"}`))
	if err != nil {
		t.Fatalf("保护响应失败: got err=%v, want err=nil", err)
	}
	if _, _, err := pipeline.VerifyResponse(bindingB, response); err == nil {
		t.Fatalf("B 原请求不应接纳 A 响应: input bindingB=%+v, got err=nil, want err!=nil", bindingB)
	}
}

// Benchmark_ProtectResponse 记录有界响应保护通道的进程内内存基线。
func Benchmark_ProtectResponse(b *testing.B) {
	b.Helper()
	f := newTestFixture(b)
	pipeline := buildTestPipeline(b, f.options)
	_, _, binding := f.parts(b, testRequestSpec{
		Nonce:     "nonce-benchmark",
		Plaintext: []byte(`{"name":"alice"}`),
	})
	plaintext := bytes.Repeat([]byte("a"), 1024)
	if _, err := pipeline.ProtectResponse(binding, http.StatusOK, plaintext); err != nil {
		b.Fatalf("预热保护失败: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	var last ProtectedResponse
	for index := 0; index < b.N; index++ {
		response, err := pipeline.ProtectResponse(binding, http.StatusOK, plaintext)
		if err != nil {
			b.Fatalf("保护响应失败: %v", err)
		}
		last = response
	}
	b.StopTimer()
	if last.Body == nil || len(last.Signature) == 0 {
		b.Fatalf("基准未保留有效受保护响应")
	}
}
