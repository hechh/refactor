package middleware

// 本文件实现 design §2.4 冻结的 BFF v1 线协议生产适配器：
// ISignatureCanonicalizer 只按规范字节编码请求与响应签名范围；
// ITransportCodec 只编解码 BFF 专有的 JSON 信封，不导入业务生成码、不裁决业务规则，也不持有密钥。

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// BFFV1Scope 是 design §2.4 固定的 BFF v1 对端与协议版本作用域。
	BFFV1Scope = "gin-admin/bff/v1"
	// BFFV1EnvelopeHeader 是 BFF v1 请求签名信封所在的唯一 HTTP 请求头。
	BFFV1EnvelopeHeader = "X-BFF-Envelope"

	_BFFV1_REQUEST_PREFIX   = "BFF1"
	_BFFV1_RESPONSE_PREFIX  = "BFF1-RESPONSE"
	_BFFV1_NO_BODY_DIGEST   = "-"
	_BFFV1_STATUS_MIN       = 100
	_BFFV1_STATUS_MAX       = 599
	_BFFV1_RESPONSE_CONTENT = "application/json; charset=utf-8"
)

// BFFV1Canonicalizer 是 design §2.4 冻结规范字节的无状态生产实现。
type BFFV1Canonicalizer struct{}

// NewBFFV1Canonicalizer 返回 BFF v1 签名规范化器；它不持有密钥或业务状态。
func NewBFFV1Canonicalizer() *BFFV1Canonicalizer {
	return &BFFV1Canonicalizer{}
}

var _ ISignatureCanonicalizer = (*BFFV1Canonicalizer)(nil)

// BFFV1Codec 是 BFF v1 请求/响应 JSON 信封的无状态生产编解码器。
type BFFV1Codec struct{}

// NewBFFV1Codec 返回 BFF v1 传输编解码器；密文、签名和时间的密码学验证由注入的管线完成。
func NewBFFV1Codec() *BFFV1Codec {
	return &BFFV1Codec{}
}

var _ ITransportCodec = (*BFFV1Codec)(nil)

// bffV1EncryptionWire 是请求与响应信封共用的 encryption 对象 JSON 形态。
type bffV1EncryptionWire struct {
	KeyID      string `json:"key_id"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// bffV1RequestEnvelope 是 BFF v1 请求签名信封的冻结字段；请求头携带其 JSON。
type bffV1RequestEnvelope struct {
	Scope        string               `json:"scope"`
	Purpose      string               `json:"purpose"`
	IssuedAt     int64                `json:"issued_at"`
	Nonce        string               `json:"nonce"`
	SigningKeyID string               `json:"signing_key_id"`
	Signature    string               `json:"signature"`
	Encryption   *bffV1EncryptionWire `json:"encryption,omitempty"`
}

// bffV1ResponseEnvelope 是 BFF v1 响应签名信封的冻结字段与原请求绑定摘要。
type bffV1ResponseEnvelope struct {
	Scope         string               `json:"scope"`
	IssuedAt      int64                `json:"issued_at"`
	SigningKeyID  string               `json:"signing_key_id"`
	Signature     string               `json:"signature"`
	Method        string               `json:"method"`
	Path          string               `json:"path"`
	Nonce         string               `json:"nonce"`
	RequestDigest string               `json:"request_digest"`
	Status        int                  `json:"status"`
	Encryption    *bffV1EncryptionWire `json:"encryption"`
}

// 冻结字段名只接受精确小写 snake_case；encoding/json 的字段匹配不区分大小写，不能依赖它拒绝别名。
var (
	_bffV1RequestEnvelopeFields = map[string]struct{}{
		"scope": {}, "purpose": {}, "issued_at": {}, "nonce": {},
		"signing_key_id": {}, "signature": {}, "encryption": {},
	}
	_bffV1EncryptionFields = map[string]struct{}{
		"key_id": {}, "nonce": {}, "ciphertext": {},
	}
)

// CanonicalRequest 按规范行顺序编码请求签名范围，末尾保留换行。
func (BFFV1Canonicalizer) CanonicalRequest(scope SigningScope) ([]byte, error) {
	method := strings.ToUpper(scope.Method)
	if err := validateBFFV1Method(method); err != nil {
		return nil, err
	}
	if err := validateBFFV1Path(scope.Path); err != nil {
		return nil, err
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "purpose", value: scope.Purpose},
		{name: "nonce", value: scope.Nonce},
		{name: "scope", value: scope.Scope},
		{name: "signing_key_id", value: scope.SigningKeyID},
	} {
		if err := validateBFFV1RequiredLine(field.name, field.value); err != nil {
			return nil, err
		}
	}
	if strings.ContainsAny(scope.Authorization, "\r\n") {
		return nil, fmt.Errorf("规范化 BFF v1 请求失败: authorization 不能包含换行")
	}
	if scope.IssuedAt.IsZero() {
		return nil, fmt.Errorf("规范化 BFF v1 请求失败: issued_at 不能为零值")
	}
	if err := validateBFFV1EncryptedBody(scope.Body); err != nil {
		return nil, err
	}
	lines := []string{
		_BFFV1_REQUEST_PREFIX,
		method,
		scope.Path,
		canonicalBFFV1Query(scope.Query),
		scope.Authorization,
		scope.Purpose,
		strconv.FormatInt(scope.IssuedAt.Unix(), 10),
		scope.Nonce,
		scope.Scope,
		scope.SigningKeyID,
		bffV1BodyDigest(scope.Body),
	}
	return encodeBFFV1Lines(lines), nil
}

// CanonicalResponse 按规范行顺序编码响应签名范围，包含原请求绑定摘要与密文摘要。
func (BFFV1Canonicalizer) CanonicalResponse(
	binding ResponseBinding,
	issuedAt time.Time,
	status int,
	body *EncryptedBody,
) ([]byte, error) {
	method := strings.ToUpper(binding.Method)
	if err := validateBFFV1Method(method); err != nil {
		return nil, err
	}
	if err := validateBFFV1Path(binding.Path); err != nil {
		return nil, err
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "scope", value: binding.Scope},
		{name: "nonce", value: binding.Nonce},
	} {
		if err := validateBFFV1RequiredLine(field.name, field.value); err != nil {
			return nil, err
		}
	}
	if status < _BFFV1_STATUS_MIN || status > _BFFV1_STATUS_MAX {
		return nil, fmt.Errorf("规范化 BFF v1 响应失败: HTTP 状态码 %d 不在 100-599 内", status)
	}
	if issuedAt.IsZero() {
		return nil, fmt.Errorf("规范化 BFF v1 响应失败: issued_at 不能为零值")
	}
	if err := validateBFFV1EncryptedBody(body); err != nil {
		return nil, err
	}
	lines := []string{
		_BFFV1_RESPONSE_PREFIX,
		method,
		binding.Path,
		binding.Scope,
		binding.Nonce,
		hex.EncodeToString(binding.RequestDigest[:]),
		strconv.FormatInt(issuedAt.Unix(), 10),
		strconv.Itoa(status),
		bffV1BodyDigest(body),
	}
	return encodeBFFV1Lines(lines), nil
}

// DecodeRequest 从唯一请求信封头解出未经密码学验证的候选请求语义。
// 它严格拒绝未知字段、重复字段、带填充或非 base64url 的字节字段、含换行的行字段与非空原始请求体。
func (BFFV1Codec) DecodeRequest(input TransportInput) (RequestEnvelope, error) {
	values := input.Header.Values(BFFV1EnvelopeHeader)
	if len(values) != 1 {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: 必须恰有一个 %s 头", BFFV1EnvelopeHeader)
	}
	if len(input.Body) != 0 {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: 原始请求体必须为空，密文只置于信封 encryption 对象")
	}
	raw := []byte(strings.TrimSpace(values[0]))
	if len(raw) == 0 {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: 信封为空")
	}
	if err := validateBFFV1RequestEnvelopeFieldsJSON(raw); err != nil {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: 信封 JSON 无效: %w", err)
	}
	var wire bffV1RequestEnvelope
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: 解析信封失败: %w", err)
	}
	if err := validateBFFV1RequestEnvelopeFields(wire.Scope, wire.Purpose, wire.Nonce, wire.SigningKeyID, wire.IssuedAt); err != nil {
		return RequestEnvelope{}, err
	}
	if strings.TrimSpace(wire.Purpose) == "" {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: purpose 不能为空")
	}
	if !isAllowedBFFPurpose(wire.Purpose) {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: purpose 不受支持")
	}
	signature, err := decodeBFFV1Base64URL("signature", wire.Signature)
	if err != nil {
		return RequestEnvelope{}, err
	}
	if len(signature) != sha256.Size {
		return RequestEnvelope{}, fmt.Errorf("解码 BFF v1 请求失败: signature 长度必须为 %d 字节", sha256.Size)
	}
	var body *EncryptedBody
	if wire.Encryption != nil {
		body, err = decodeBFFV1Encryption(wire.Encryption)
		if err != nil {
			return RequestEnvelope{}, err
		}
	}
	return RequestEnvelope{
		SigningKeyID: wire.SigningKeyID,
		Signature:    signature,
		IssuedAt:     time.Unix(wire.IssuedAt, 0).UTC(),
		Nonce:        wire.Nonce,
		Scope:        wire.Scope,
		Purpose:      wire.Purpose,
		Body:         body,
	}, nil
}

// EncodeResponse 把受保护响应编码为带原请求绑定摘要、base64url 密文字节和签名的 JSON 信封。
func (BFFV1Codec) EncodeResponse(response ProtectedResponse) (EncodedResponse, error) {
	if err := validateBFFV1ProtectedResponse(response); err != nil {
		return EncodedResponse{}, err
	}
	wire := bffV1ResponseEnvelope{
		Scope:         response.Binding.Scope,
		IssuedAt:      response.IssuedAt.Unix(),
		SigningKeyID:  response.SigningKeyID,
		Signature:     base64.RawURLEncoding.EncodeToString(response.Signature),
		Method:        response.Binding.Method,
		Path:          response.Binding.Path,
		Nonce:         response.Binding.Nonce,
		RequestDigest: hex.EncodeToString(response.Binding.RequestDigest[:]),
		Status:        response.Status,
		Encryption: &bffV1EncryptionWire{
			KeyID:      response.Body.KeyID,
			Nonce:      base64.RawURLEncoding.EncodeToString(response.Body.Nonce),
			Ciphertext: base64.RawURLEncoding.EncodeToString(response.Body.Ciphertext),
		},
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return EncodedResponse{}, fmt.Errorf("编码 BFF v1 响应失败: %w", err)
	}
	return EncodedResponse{ContentType: _BFFV1_RESPONSE_CONTENT, Body: raw}, nil
}

// validateBFFV1ProtectedResponse 校验待编码响应语义字段的结构完整性，不重复密码学验证。
func validateBFFV1ProtectedResponse(response ProtectedResponse) error {
	method := strings.ToUpper(response.Binding.Method)
	if err := validateBFFV1Method(method); err != nil {
		return err
	}
	if err := validateBFFV1Path(response.Binding.Path); err != nil {
		return err
	}
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "scope", value: response.Binding.Scope},
		{name: "nonce", value: response.Binding.Nonce},
		{name: "signing_key_id", value: response.SigningKeyID},
	} {
		if err := validateBFFV1RequiredLine(field.name, field.value); err != nil {
			return err
		}
	}
	if response.IssuedAt.IsZero() {
		return fmt.Errorf("编码 BFF v1 响应失败: issued_at 不能为零值")
	}
	if response.Status < _BFFV1_STATUS_MIN || response.Status > _BFFV1_STATUS_MAX {
		return fmt.Errorf("编码 BFF v1 响应失败: HTTP 状态码 %d 不在 100-599 内", response.Status)
	}
	if len(response.Signature) != sha256.Size {
		return fmt.Errorf("编码 BFF v1 响应失败: signature 长度必须为 %d 字节", sha256.Size)
	}
	if response.Body == nil {
		return fmt.Errorf("编码 BFF v1 响应失败: 缺少加密体")
	}
	return validateBFFV1EncryptedBody(response.Body)
}

// validateBFFV1RequestEnvelopeFields 校验请求信封共同的行字段与签发时间。
func validateBFFV1RequestEnvelopeFields(
	scope, purpose, nonce, signingKeyID string,
	issuedAt int64,
) error {
	for _, field := range []struct {
		name  string
		value string
	}{
		{name: "scope", value: scope},
		{name: "purpose", value: purpose},
		{name: "nonce", value: nonce},
		{name: "signing_key_id", value: signingKeyID},
	} {
		if err := validateBFFV1RequiredLine(field.name, field.value); err != nil {
			return fmt.Errorf("解码 BFF v1 请求失败: %w", err)
		}
	}
	if issuedAt <= 0 {
		return fmt.Errorf("解码 BFF v1 请求失败: issued_at 必须为正的 UTC Unix 秒")
	}
	return nil
}

// decodeBFFV1Encryption 解码 encryption 对象中的 base64url 字节；要求无填充且非空。
func decodeBFFV1Encryption(wire *bffV1EncryptionWire) (*EncryptedBody, error) {
	if err := validateBFFV1RequiredLine("key_id", wire.KeyID); err != nil {
		return nil, fmt.Errorf("解码 BFF v1 请求失败: %w", err)
	}
	nonce, err := decodeBFFV1Base64URL("encryption.nonce", wire.Nonce)
	if err != nil {
		return nil, err
	}
	if len(nonce) == 0 {
		return nil, fmt.Errorf("解码 BFF v1 请求失败: encryption.nonce 不能为空")
	}
	ciphertext, err := decodeBFFV1Base64URL("encryption.ciphertext", wire.Ciphertext)
	if err != nil {
		return nil, err
	}
	if len(ciphertext) == 0 {
		return nil, fmt.Errorf("解码 BFF v1 请求失败: encryption.ciphertext 不能为空")
	}
	return &EncryptedBody{KeyID: wire.KeyID, Nonce: nonce, Ciphertext: ciphertext}, nil
}

// decodeBFFV1Base64URL 只接受无填充的 base64url 标准编码。
func decodeBFFV1Base64URL(name, value string) ([]byte, error) {
	if value == "" {
		return nil, fmt.Errorf("解码 BFF v1 请求失败: %s 不能为空", name)
	}
	for index := 0; index < len(value); index++ {
		character := value[index]
		switch {
		case character >= 'A' && character <= 'Z':
			continue
		case character >= 'a' && character <= 'z':
			continue
		case character >= '0' && character <= '9':
			continue
		case character == '-' || character == '_':
			continue
		case character == '=':
			return nil, fmt.Errorf("解码 BFF v1 请求失败: %s 必须是无填充 base64url", name)
		default:
			return nil, fmt.Errorf(
				"解码 BFF v1 请求失败: %s 在位置 %d 含非法 base64url 字符 %q", name, index, character,
			)
		}
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("解码 BFF v1 请求失败: %s 不是合法 base64url: %w", name, err)
	}
	return decoded, nil
}

// validateBFFV1RequestEnvelopeFieldsJSON 在结构体绑定前检查冻结字段的精确拼写。
// 它先拒绝重复键与尾随值，再按 map 键名逐项校验顶层与 encryption 对象，因此
// Scope/Nonce/Key_ID 等大小写别名以及与规范字段并存的逻辑重复键都会在解码前被拒绝。
func validateBFFV1RequestEnvelopeFieldsJSON(raw []byte) error {
	if err := validateBFFV1StrictJSON(raw); err != nil {
		return err
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		return fmt.Errorf("顶层必须是 JSON 对象: %w", err)
	}
	if object == nil {
		return fmt.Errorf("顶层必须是 JSON 对象")
	}
	for key, rawValue := range object {
		if _, allowed := _bffV1RequestEnvelopeFields[key]; !allowed {
			return fmt.Errorf("未知请求信封字段 %q（只接受冻结 snake_case 精确拼写）", key)
		}
		if key != "encryption" {
			continue
		}
		var nested map[string]json.RawMessage
		if err := json.Unmarshal(rawValue, &nested); err != nil || nested == nil {
			return fmt.Errorf("encryption 必须是 JSON 对象")
		}
		for nestedKey := range nested {
			if _, allowed := _bffV1EncryptionFields[nestedKey]; !allowed {
				return fmt.Errorf(
					"未知 encryption 字段 %q（只接受 key_id/nonce/ciphertext 精确拼写）", nestedKey,
				)
			}
		}
	}
	return nil
}

// validateBFFV1Method 要求 HTTP 方法非空且不含空白或换行。
func validateBFFV1Method(method string) error {
	if method == "" || strings.ContainsAny(method, " \t\r\n") {
		return fmt.Errorf("BFF v1 签名范围失败: HTTP 方法无效")
	}
	return nil
}

// validateBFFV1Path 要求路径以 / 开头且不含换行，使规范行无歧义。
func validateBFFV1Path(path string) error {
	if path == "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\r\n") {
		return fmt.Errorf("BFF v1 签名范围失败: 请求路径无效")
	}
	return nil
}

// validateBFFV1RequiredLine 要求必填行字段非空且不含换行。
func validateBFFV1RequiredLine(name, value string) error {
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("%s 不能为空且不能包含换行", name)
	}
	return nil
}

// validateBFFV1EncryptedBody 校验非空加密体的必需字段；nil 表示无体。
func validateBFFV1EncryptedBody(body *EncryptedBody) error {
	if body == nil {
		return nil
	}
	if strings.TrimSpace(body.KeyID) == "" {
		return fmt.Errorf("BFF v1 签名范围失败: 加密体缺少 key_id")
	}
	if len(body.Nonce) == 0 {
		return fmt.Errorf("BFF v1 签名范围失败: 加密体缺少 nonce")
	}
	if len(body.Ciphertext) == 0 {
		return fmt.Errorf("BFF v1 签名范围失败: 加密体缺少密文")
	}
	return nil
}

// bffV1BodyDigest 返回 nil 体的 "-" 或密文字节的小写十六进制 SHA-256。
func bffV1BodyDigest(body *EncryptedBody) string {
	if body == nil {
		return _BFFV1_NO_BODY_DIGEST
	}
	digest := sha256.Sum256(body.Ciphertext)
	return hex.EncodeToString(digest[:])
}

// encodeBFFV1Lines 把规范行以换行连接并在末尾保留一个换行。
func encodeBFFV1Lines(lines []string) []byte {
	var builder strings.Builder
	for _, line := range lines {
		builder.WriteString(line)
		builder.WriteByte('\n')
	}
	return []byte(builder.String())
}

// canonicalBFFV1Query 按 RFC 3986 百分号编码查询名与值，并按编码后的名再按值排序。
func canonicalBFFV1Query(values url.Values) string {
	if len(values) == 0 {
		return ""
	}
	type pair struct {
		name  string
		value string
	}
	pairs := make([]pair, 0, len(values))
	for name, entries := range values {
		encodedName := bffV1PercentEncode(name)
		if len(entries) == 0 {
			pairs = append(pairs, pair{name: encodedName})
			continue
		}
		for _, entry := range entries {
			pairs = append(pairs, pair{name: encodedName, value: bffV1PercentEncode(entry)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].name != pairs[j].name {
			return pairs[i].name < pairs[j].name
		}
		return pairs[i].value < pairs[j].value
	})
	var builder strings.Builder
	for index, entry := range pairs {
		if index > 0 {
			builder.WriteByte('&')
		}
		builder.WriteString(entry.name)
		builder.WriteByte('=')
		builder.WriteString(entry.value)
	}
	return builder.String()
}

// bffV1PercentEncode 按 RFC 3986 unreserved 集合保留字符，其余 UTF-8 字节编码为大写 %XX。
func bffV1PercentEncode(value string) string {
	const upperHex = "0123456789ABCDEF"
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		character := value[index]
		if (character >= 'A' && character <= 'Z') ||
			(character >= 'a' && character <= 'z') ||
			(character >= '0' && character <= '9') ||
			character == '-' || character == '.' || character == '_' || character == '~' {
			builder.WriteByte(character)
			continue
		}
		builder.WriteByte('%')
		builder.WriteByte(upperHex[character>>4])
		builder.WriteByte(upperHex[character&0x0f])
	}
	return builder.String()
}

// validateBFFV1StrictJSON 拒绝重复对象键、尾随内容与非空数组/对象外的多个顶层值。
func validateBFFV1StrictJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := walkBFFV1JSONValue(decoder); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("包含多个顶层 JSON 值")
		}
		return err
	}
	return nil
}

// walkBFFV1JSONValue 递归扫描一个 JSON 值，在对象层拒绝重复键。
func walkBFFV1JSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delimiter, isDelimiter := token.(json.Delim)
	if !isDelimiter {
		return nil
	}
	switch delimiter {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, keyErr := decoder.Token()
			if keyErr != nil {
				return keyErr
			}
			key, keyOK := keyToken.(string)
			if !keyOK {
				return fmt.Errorf("对象字段名不是字符串")
			}
			if _, duplicate := seen[key]; duplicate {
				return fmt.Errorf("包含重复字段 %q", key)
			}
			seen[key] = struct{}{}
			if valueErr := walkBFFV1JSONValue(decoder); valueErr != nil {
				return valueErr
			}
		}
		closing, closeErr := decoder.Token()
		if closeErr != nil {
			return closeErr
		}
		if closing != json.Delim('}') {
			return fmt.Errorf("对象未正确闭合")
		}
		return nil
	case '[':
		for decoder.More() {
			if valueErr := walkBFFV1JSONValue(decoder); valueErr != nil {
				return valueErr
			}
		}
		closing, closeErr := decoder.Token()
		if closeErr != nil {
			return closeErr
		}
		if closing != json.Delim(']') {
			return fmt.Errorf("数组未正确闭合")
		}
		return nil
	default:
		return fmt.Errorf("意外的 JSON 分隔符 %q", delimiter)
	}
}
