package middleware

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"platform-admin/framework/packet"
	"platform-admin/pkg/uerror"
)

const (
	// _MIN_SIGNING_KEY_BYTES 是 HMAC-SHA256 签名密钥的最小长度（256 位）。
	_MIN_SIGNING_KEY_BYTES = sha256.Size
	// _AES_256_KEY_BYTES 是 AES-256 要求的密钥长度。
	_AES_256_KEY_BYTES = 32
	// _BFF_PURPOSE_LOGIN 等是 Q-09 冻结的允许交互用途，不使用未知取值回落。
	_BFF_PURPOSE_LOGIN       = "login"
	_BFF_PURPOSE_REFRESH     = "refresh"
	_BFF_PURPOSE_BACKGROUND  = "background"
	_BFF_PURPOSE_INTERACTIVE = "interactive"
)

// IClock 提供由组合根注入的当前时间，使时间窗与 Nonce 到期不依赖进程真实时钟。
type IClock interface {
	// Now 返回当前时间。
	Now() time.Time
}

// KeyMaterial 是一枚由组合根注入的对称密钥。
type KeyMaterial struct {
	ID     string // 密钥标识；用于轮换时按标识选择，必须非空且在同一密钥环内唯一。
	Secret []byte // 密钥材料；签名密钥至少 32 字节，加密密钥必须恰好 32 字节（AES-256）。
}

// KeyRing 是带当前活跃密钥的只读密钥环；封装只用活跃密钥，验签与解密可按密钥标识使用任一已注入密钥。
type KeyRing struct {
	activeID string
	keys     map[string][]byte
}

// NewSigningKeyRing 校验并复制注入的 HMAC-SHA256 签名密钥环。
func NewSigningKeyRing(activeID string, materials []KeyMaterial) (*KeyRing, error) {
	return newKeyRing(activeID, materials, _MIN_SIGNING_KEY_BYTES, 0)
}

// NewEncryptionKeyRing 校验并复制注入的 AES-256-GCM 加密密钥环。
func NewEncryptionKeyRing(activeID string, materials []KeyMaterial) (*KeyRing, error) {
	return newKeyRing(activeID, materials, 0, _AES_256_KEY_BYTES)
}

// newKeyRing 复制密钥材料并验证密钥标识、唯一性、长度与活跃密钥存在。
func newKeyRing(activeID string, materials []KeyMaterial, minLen int, exactLen int) (*KeyRing, error) {
	if strings.TrimSpace(activeID) == "" {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 活跃密钥标识不能为空")
	}
	if len(materials) == 0 {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 至少需要一枚密钥")
	}
	keys := make(map[string][]byte, len(materials))
	for _, material := range materials {
		if strings.TrimSpace(material.ID) == "" {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 密钥标识不能为空")
		}
		if _, exists := keys[material.ID]; exists {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 密钥标识重复")
		}
		if exactLen > 0 && len(material.Secret) != exactLen {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 密钥长度必须为 32 字节")
		}
		if minLen > 0 && len(material.Secret) < minLen {
			return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 签名密钥长度不足 32 字节")
		}
		keys[material.ID] = append([]byte(nil), material.Secret...)
	}
	if _, exists := keys[activeID]; !exists {
		return nil, uerror.New(packet.ErrorCode_UNKNOWN, "创建密钥环失败: 活跃密钥不在密钥环中")
	}
	return &KeyRing{activeID: activeID, keys: keys}, nil
}

// active 返回当前活跃密钥标识与密钥材料的副本。
func (k *KeyRing) active() (string, []byte, error) {
	if k == nil {
		return "", nil, fmt.Errorf("密钥环为空")
	}
	secret, exists := k.keys[k.activeID]
	if !exists {
		return "", nil, fmt.Errorf("活跃密钥不在密钥环中")
	}
	return k.activeID, append([]byte(nil), secret...), nil
}

// get 按键标识返回已注入密钥；未知标识返回 false，不回落为活跃密钥。
func (k *KeyRing) get(keyID string) ([]byte, bool) {
	if k == nil || keyID == "" {
		return nil, false
	}
	secret, exists := k.keys[keyID]
	if !exists {
		return nil, false
	}
	return append([]byte(nil), secret...), true
}

// EncryptedBody 是一次 AES-256-GCM 封装的语义结果；字段编码与线格式由传输适配器负责。
type EncryptedBody struct {
	KeyID      string // 加密密钥标识；用于平滑轮换时选择已注入密钥。
	Nonce      []byte // AES-GCM 随机 nonce；长度必须等于标准库 GCM 的 NonceSize。
	Ciphertext []byte // AES-256-GCM 密文（含认证标签）。
}

// RequestEnvelope 是 BFF 传输适配器解包、尚未验证的候选请求；本包不定义它的线格式。
type RequestEnvelope struct {
	SigningKeyID string         // 签名密钥标识；必须已在签名密钥环中注入。
	Signature    []byte         // 待验证的 HMAC-SHA256 签名值。
	IssuedAt     time.Time      // 请求签发时间；用注入时钟检查时间窗。
	Nonce        string         // 请求防重放随机值；与作用域一起占用。
	Scope        string         // 对端与协议版本作用域；必须等于组合根注入的作用域。
	Purpose      string         // 签名覆盖的交互用途声明。
	Body         *EncryptedBody // 受保护请求体；GET 或无体请求必须为 nil。
}

// TransportInput 是传输适配器可见、已按上限读取的请求要素；Body 为原始报文，GET 时固定为 nil。
type TransportInput struct {
	Method     string            // 已收到的 HTTP 方法。
	Path       string            // 请求 URL 路径。
	PathParams map[string]string // 路由匹配后的路径参数。
	Query      url.Values        // 已解析的查询参数。
	Header     http.Header       // 请求头；授权头由签名覆盖。
	Body       []byte            // 已按上限读取的原始请求报文；GET 恒为 nil。
}

// SigningScope 是验签与绑定共用的语义请求范围；具体规范化与字段编码由注入的规范化器按锁定协议实现。
type SigningScope struct {
	Method        string            // 已验 HTTP 方法。
	Path          string            // 已验请求路径。
	PathParams    map[string]string // 已验路径参数。
	Query         url.Values        // 已验查询参数。
	Authorization string            // 请求授权头原值；纳入签名覆盖。
	Purpose       string            // 交互用途声明。
	IssuedAt      time.Time         // 请求签发时间。
	Nonce         string            // 防重放随机值。
	Scope         string            // 对端与协议版本作用域。
	SigningKeyID  string            // 签名密钥标识。
	Body          *EncryptedBody    // 已封装请求体；无体时为 nil。
}

// ResponseBinding 标识响应对应的原请求；只有与同一原请求绑定且签名有效的响应才被接纳。
type ResponseBinding struct {
	Method        string            // 原请求的 HTTP 方法。
	Path          string            // 原请求的路径。
	Scope         string            // 原请求的对端与协议版本作用域。
	Nonce         string            // 原请求的防重放 Nonce。
	RequestDigest [sha256.Size]byte // 原请求签名规范字节的摘要。
}

// ProtectedResponse 是已完成限长、AES-256-GCM 加密并按原请求绑定签名的响应语义结果。
type ProtectedResponse struct {
	Binding      ResponseBinding // 响应所绑定的原请求标识。
	IssuedAt     time.Time       // 响应签发时间；用于时间窗校验。
	Status       int             // 原业务或框架响应的 HTTP 状态码。
	Body         *EncryptedBody  // 已封装的响应体。
	SigningKeyID string          // 响应签名使用的密钥标识。
	Signature    []byte          // 响应 HMAC-SHA256 签名值。
}

// EncodedResponse 是传输适配器把受保护响应编码后的字节与可选内容类型；线格式由适配器负责。
type EncodedResponse struct {
	ContentType string // 编码后响应的内容类型；由线格式适配器决定。
	Body        []byte // 编码后的响应字节。
}

// VerifiedRequest 是 VerifyRequest 的成功结果，包含已验证的签名范围及其摘要。
type VerifiedRequest struct {
	Scope  SigningScope      // 已验证的完整签名范围。
	Digest [sha256.Size]byte // 规范签名字节的 SHA-256 摘要，用于响应绑定。
}

// NonceClaim 是一次已验签请求的防重放占用请求；作用域包含对端与协议版本。
type NonceClaim struct {
	Scope     string    // 对端与协议版本作用域。
	Nonce     string    // 已验签请求的防重放随机值。
	ExpiresAt time.Time // 本次占用应同时设置的到期时间。
}

// NonceReceipt 是屏障在成功占用后返回的写端代次证据；只有完整的回执才能交给 IIngressGate。
type NonceReceipt struct {
	Scope            string    // 已占用 Nonce 的作用域。
	Nonce            string    // 已占用的 Nonce。
	ExpiresAt        time.Time // 信号屏障确认的到期时间。
	WriterGeneration string    // 已验证的当前可写端代次证明。
	Evidence         []byte    // 屏障返回的不透明写端代次证据。
}

// INonceBarrier 以单次条件写原子完成 Nonce 占用与到期设置，并证明已验证的写端代次。
// 实现必须拒绝已占用的、过期的或无法证明当前可写代次的请求；任何错误或未知状态均视为未占用。
type INonceBarrier interface {
	// Claim 原子占用 Nonce 并返回写端代次证据。
	Claim(ctx context.Context, claim NonceClaim) (NonceReceipt, error)
}

// ISignatureCanonicalizer 按 Q-09 冻结的协议把请求或响应语义范围编码为待签名字节。
// 本包不定义签名字段、字段编码或样例；实现由组合根注入。
type ISignatureCanonicalizer interface {
	// CanonicalRequest 返回请求签名覆盖的规范字节。
	CanonicalRequest(scope SigningScope) ([]byte, error)
	// CanonicalResponse 返回响应签名覆盖的规范字节。
	CanonicalResponse(binding ResponseBinding, issuedAt time.Time, status int, body *EncryptedBody) ([]byte, error)
}

// ITransportCodec 是 BFF 专有线格式与语义结构之间的编解码边界。
// 字段、编码与样例受 Q-09 约束；本包不实现或冻结线格式。
type ITransportCodec interface {
	// DecodeRequest 从已限长读取的传输要素解出未验证的候选请求。
	DecodeRequest(input TransportInput) (RequestEnvelope, error)
	// EncodeResponse 把受保护响应编码为响应字节。
	EncodeResponse(response ProtectedResponse) (EncodedResponse, error)
}

// ProtectionOptions 汇总 BFF 传输保护由组合根注入的参数、密钥、屏障与适配器。
// 本包不提供任何生产默认值；时间窗、保留期、作用域与密钥均由调用方在冻结后注入。
type ProtectionOptions struct {
	Scope          string                  // 对端与协议版本作用域；必须由组合根按冻结协议注入。
	RequestWindow  time.Duration           // 请求与响应的有效时间窗，必须大于 0。
	NonceRetention time.Duration           // Nonce 保留期，必须至少覆盖两倍请求时间窗。
	SigningKeys    *KeyRing                // HMAC-SHA256 签名密钥环。
	EncryptionKeys *KeyRing                // AES-256-GCM 加密密钥环。
	Canonicalizer  ISignatureCanonicalizer // 请求与响应签名规范化器。
	Codec          ITransportCodec         // BFF 专有线格式编解码器。
	NonceBarrier   INonceBarrier           // 原子 Nonce 占用兼写端代次证明。
	IngressGate    IIngressGate            // 业务安全门匹配接口。
	Authenticator  IAuthenticator          // Bearer 访问凭证验证接口。
}

// VerifyRequest 用注入时钟、签名密钥、规范化和作用域验证请求签名与时间窗。
// 它只返回已验证范围与摘要，不占用 Nonce、不改写上下文，也不调用业务。
func (p *Pipeline) VerifyRequest(input TransportInput, envelope RequestEnvelope) (VerifiedRequest, error) {
	if !isBFFMethod(input.Method) {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: HTTP 方法不受支持")
	}
	if input.Method == http.MethodGet && envelope.Body != nil {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: GET 请求不得携带请求体")
	}
	if envelope.Scope == "" || envelope.Scope != p.protection.Scope {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 作用域不匹配")
	}
	if strings.TrimSpace(envelope.Purpose) == "" || envelope.Nonce == "" {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 交互用途或 Nonce 缺失")
	}
	if !isAllowedBFFPurpose(envelope.Purpose) {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 交互用途不受支持")
	}
	if envelope.IssuedAt.IsZero() {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 签发时间缺失")
	}
	now := p.clock.Now()
	if now.Sub(envelope.IssuedAt) > p.protection.RequestWindow ||
		envelope.IssuedAt.Sub(now) > p.protection.RequestWindow {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 请求超出有效时间窗")
	}
	signingKey, exists := p.protection.SigningKeys.get(envelope.SigningKeyID)
	if !exists {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 签名密钥未注入")
	}
	scope := buildSigningScope(input, envelope)
	canonical, err := p.protection.Canonicalizer.CanonicalRequest(scope)
	if err != nil {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 规范化签名范围: %w", err)
	}
	if len(canonical) == 0 {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 签名规范为空")
	}
	if subtle.ConstantTimeCompare(hmacSHA256(signingKey, canonical), envelope.Signature) != 1 {
		return VerifiedRequest{}, fmt.Errorf("验证 BFF 请求失败: 签名不匹配")
	}
	return VerifiedRequest{Scope: scope, Digest: sha256.Sum256(canonical)}, nil
}

// isAllowedBFFPurpose 仅接受 Q-09 冻结的四个交互用途值，拒绝未知、大小写变体与带空白的取值。
func isAllowedBFFPurpose(purpose string) bool {
	switch purpose {
	case _BFF_PURPOSE_LOGIN, _BFF_PURPOSE_REFRESH, _BFF_PURPOSE_BACKGROUND, _BFF_PURPOSE_INTERACTIVE:
		return true
	default:
		return false
	}
}

// buildSigningScope 从实际传输要素与候选请求构造签名范围，并深拷贝可变字段避免别名。
func buildSigningScope(input TransportInput, envelope RequestEnvelope) SigningScope {
	return SigningScope{
		Method:        input.Method,
		Path:          input.Path,
		PathParams:    cloneStringMap(input.PathParams),
		Query:         cloneQuery(input.Query),
		Authorization: input.Header.Get("Authorization"),
		Purpose:       envelope.Purpose,
		IssuedAt:      envelope.IssuedAt,
		Nonce:         envelope.Nonce,
		Scope:         envelope.Scope,
		SigningKeyID:  envelope.SigningKeyID,
		Body:          cloneEncryptedBody(envelope.Body),
	}
}

// ClaimNonce 通过注入屏障原子占用已验签请求的 Nonce，并校验回执确实绑定当前写端代次。
// 屏障错误、缺失写端代次或证据不完整都返回错误，调用方不得继续调用安全门或业务。
func (p *Pipeline) ClaimNonce(ctx context.Context, verified VerifiedRequest) (NonceReceipt, error) {
	if ctx == nil {
		return NonceReceipt{}, fmt.Errorf("占用 Nonce 失败: 上下文为空")
	}
	scope := verified.Scope
	if scope.Scope == "" || scope.Scope != p.protection.Scope || scope.Nonce == "" {
		return NonceReceipt{}, fmt.Errorf("占用 Nonce 失败: 作用域或 Nonce 缺失")
	}
	now := p.clock.Now()
	claim := NonceClaim{
		Scope:     scope.Scope,
		Nonce:     scope.Nonce,
		ExpiresAt: now.Add(p.protection.NonceRetention),
	}
	receipt, err := p.protection.NonceBarrier.Claim(ctx, claim)
	if err != nil {
		return NonceReceipt{}, fmt.Errorf("占用 Nonce 失败: %w", err)
	}
	if receipt.Scope != claim.Scope || receipt.Nonce != claim.Nonce {
		return NonceReceipt{}, fmt.Errorf("占用 Nonce 失败: 回执作用域与 Nonce 不匹配")
	}
	if receipt.WriterGeneration == "" || len(receipt.Evidence) == 0 {
		return NonceReceipt{}, fmt.Errorf("占用 Nonce 失败: 回执未绑定已验证的写端代次")
	}
	if receipt.ExpiresAt.Before(claim.ExpiresAt) || !receipt.ExpiresAt.After(p.clock.Now()) {
		return NonceReceipt{}, fmt.Errorf("占用 Nonce 失败: 回执有效期不足或已过期")
	}
	receipt.Evidence = append([]byte(nil), receipt.Evidence...)
	return receipt, nil
}

// ProtectResponse 限制明文上限，使用活跃加密密钥封装，并用活跃签名密钥生成绑定原请求的签名。
func (p *Pipeline) ProtectResponse(binding ResponseBinding, status int, plaintext []byte) (ProtectedResponse, error) {
	return p.protectResponse(binding, status, plaintext, p.maxResponseBytes)
}

// protectResponse 以显式明文上限执行封装，供公开入口与框架错误信封的防御性上限共用。
func (p *Pipeline) protectResponse(
	binding ResponseBinding,
	status int,
	plaintext []byte,
	maxPlaintext int,
) (ProtectedResponse, error) {
	if status < 100 || status > 599 {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: HTTP 状态码不合法")
	}
	if len(plaintext) > maxPlaintext {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: 响应超过上限")
	}
	encKeyID, encKey, err := p.protection.EncryptionKeys.active()
	if err != nil {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: %w", err)
	}
	body, err := sealAESGCM(encKeyID, encKey, plaintext)
	if err != nil {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: %w", err)
	}
	issuedAt := p.clock.Now()
	canonical, err := p.protection.Canonicalizer.CanonicalResponse(binding, issuedAt, status, body)
	if err != nil {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: 规范化响应签名范围: %w", err)
	}
	if len(canonical) == 0 {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: 响应签名规范为空")
	}
	signKeyID, signKey, err := p.protection.SigningKeys.active()
	if err != nil {
		return ProtectedResponse{}, fmt.Errorf("保护响应失败: %w", err)
	}
	return ProtectedResponse{
		Binding:      binding,
		IssuedAt:     issuedAt,
		Status:       status,
		Body:         body,
		SigningKeyID: signKeyID,
		Signature:    hmacSHA256(signKey, canonical),
	}, nil
}

// VerifyResponse 先校验响应与原请求的绑定、时间窗和签名，再解密并限制明文大小。
// 绑定或签名不匹配时调用方不得使用响应内容。
func (p *Pipeline) VerifyResponse(original ResponseBinding, response ProtectedResponse) (int, []byte, error) {
	if response.Binding != original {
		return 0, nil, fmt.Errorf("验证响应失败: 与当前原请求不匹配")
	}
	if response.Body == nil {
		return 0, nil, fmt.Errorf("验证响应失败: 响应体缺失")
	}
	if response.Status < 100 || response.Status > 599 {
		return 0, nil, fmt.Errorf("验证响应失败: HTTP 状态码不合法")
	}
	now := p.clock.Now()
	if now.Sub(response.IssuedAt) > p.protection.RequestWindow ||
		response.IssuedAt.Sub(now) > p.protection.RequestWindow {
		return 0, nil, fmt.Errorf("验证响应失败: 响应超出有效时间窗")
	}
	signingKey, exists := p.protection.SigningKeys.get(response.SigningKeyID)
	if !exists {
		return 0, nil, fmt.Errorf("验证响应失败: 签名密钥未注入")
	}
	canonical, err := p.protection.Canonicalizer.CanonicalResponse(
		response.Binding,
		response.IssuedAt,
		response.Status,
		response.Body,
	)
	if err != nil {
		return 0, nil, fmt.Errorf("验证响应失败: 规范化响应签名范围: %w", err)
	}
	if len(canonical) == 0 ||
		subtle.ConstantTimeCompare(hmacSHA256(signingKey, canonical), response.Signature) != 1 {
		return 0, nil, fmt.Errorf("验证响应失败: 签名不匹配")
	}
	// 与保护出口保持一致：允许业务响应上限，以及固定框架错误信封的防御性结构上限。
	plaintext, err := p.decryptBody(response.Body, p.failureEnvelopeLimit())
	if err != nil {
		return 0, nil, fmt.Errorf("验证响应失败: %w", err)
	}
	return response.Status, plaintext, nil
}

// decryptBody 按密钥标识与 GCM nonce 解密已封装的响应体或请求体，并在解密后再次限制明文大小。
func (p *Pipeline) decryptBody(body *EncryptedBody, maxPlaintext int) ([]byte, error) {
	if body == nil {
		return nil, fmt.Errorf("加密体缺失")
	}
	key, exists := p.protection.EncryptionKeys.get(body.KeyID)
	if !exists {
		return nil, fmt.Errorf("加密密钥未注入")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM 失败: %w", err)
	}
	if len(body.Nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("AES-GCM nonce 长度不合法")
	}
	if len(body.Ciphertext) < gcm.Overhead() ||
		len(body.Ciphertext) > maxPlaintext+gcm.Overhead() {
		return nil, fmt.Errorf("密文超过上限或长度不合法")
	}
	plaintext, err := gcm.Open(nil, body.Nonce, body.Ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("解密失败: %w", err)
	}
	if len(plaintext) > maxPlaintext {
		return nil, fmt.Errorf("明文超过上限")
	}
	return plaintext, nil
}

// sealAESGCM 用给定 AES-256 密钥和每次随机生成的 nonce 封装明文。
func sealAESGCM(keyID string, key []byte, plaintext []byte) (*EncryptedBody, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("初始化 AES 失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("初始化 GCM 失败: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成 GCM nonce 失败: %w", err)
	}
	return &EncryptedBody{
		KeyID:      keyID,
		Nonce:      nonce,
		Ciphertext: gcm.Seal(nil, nonce, plaintext, nil),
	}, nil
}

// hmacSHA256 用 HMAC-SHA256 计算规范字节的签名值。
func hmacSHA256(key []byte, canonical []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(canonical)
	return mac.Sum(nil)
}

// cloneEncryptedBody 深拷贝加密体，避免已验证范围与调用方可变输入共享切片。
func cloneEncryptedBody(body *EncryptedBody) *EncryptedBody {
	if body == nil {
		return nil
	}
	return &EncryptedBody{
		KeyID:      body.KeyID,
		Nonce:      append([]byte(nil), body.Nonce...),
		Ciphertext: append([]byte(nil), body.Ciphertext...),
	}
}

// cloneStringMap 深拷贝字符串映射；空映射保持 nil 以便规范化结果稳定。
func cloneStringMap(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	cloned := make(map[string]string, len(values))
	for key, value := range values {
		cloned[key] = value
	}
	return cloned
}

// cloneQuery 深拷贝查询值；空查询保持 nil 以便规范化结果稳定。
func cloneQuery(values url.Values) url.Values {
	if len(values) == 0 {
		return nil
	}
	cloned := make(url.Values, len(values))
	for key, entries := range values {
		cloned[key] = append([]string(nil), entries...)
	}
	return cloned
}
