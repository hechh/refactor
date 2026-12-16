package middleware

// 本文件验证 design §2.4 冻结的 BFF v1 线协议生产适配器：签名规范字节、信封字段、
// base64url 无填充约束、请求解码、响应编码、原请求绑定与先验签后解密。
// 固定向量由独立脚本按契约正文计算；测试只替换时钟、限流、屏障与安全门等外部依赖。

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"platform-admin/framework/handler"
)

const (
	_bffV1TestPathLogin   = "/bff/v1/login"
	_bffV1TestPathMe      = "/bff/v1/me"
	_bffV1TestPathAccount = "/bff/v1/accounts"
	_bffV1TestNonceOne    = "nonce-0001"
	_bffV1TestNonceTwo    = "nonce-0002"
	_bffV1TestIssuedAt    = int64(1767225600)
	_bffV1TestPlaintext   = "ciphertext-demo"
	_bffV1TestRspPlain    = "response-ciphertext-demo"
)

var (
	_bffV1TestSigningSecret = bytes.Repeat([]byte{0x11}, 32)
	_bffV1TestOldSecret     = bytes.Repeat([]byte{0x12}, 32)
	_bffV1TestEncSecret     = bytes.Repeat([]byte{0x21}, 32)
	_bffV1TestClockTime     = time.Unix(_bffV1TestIssuedAt, 0).UTC()
	_bffV1TestRequestDigest = bffV1TestBytes(0, 31)
)

// bffV1TestBytes 返回从 start 到 end（含）递增的字节切片，用于固定摘要向量。
func bffV1TestBytes(start, end byte) []byte {
	out := make([]byte, 0, int(end-start)+1)
	for value := start; ; value++ {
		out = append(out, value)
		if value == end {
			return out
		}
	}
}

// bffV1TestEncryptedBody 返回固定向量中的密文封装体。
func bffV1TestEncryptedBody(ciphertext string) *EncryptedBody {
	return &EncryptedBody{
		KeyID:      _testEncA,
		Nonce:      bffV1TestBytes(0, 11),
		Ciphertext: []byte(ciphertext),
	}
}

// bffV1TestBinding 返回固定向量中的响应原请求绑定。
func bffV1TestBinding() ResponseBinding {
	var digest [sha256.Size]byte
	copy(digest[:], _bffV1TestRequestDigest)
	return ResponseBinding{
		Method:        http.MethodGet,
		Path:          _bffV1TestPathMe,
		Scope:         BFFV1Scope,
		Nonce:         _bffV1TestNonceOne,
		RequestDigest: digest,
	}
}

// bffV1TestSign 使用标准库 HMAC-SHA256 与固定合成密钥计算签名，作为独立期望值来源。
func bffV1TestSign(canonical []byte, secret []byte) string {
	return base64.RawURLEncoding.EncodeToString(hmacSHA256(secret, canonical))
}

// Test_BFFV1Canonicalize_Vectors 验证冻结的请求与响应规范字节及签名向量。
func Test_BFFV1Canonicalize_Vectors(t *testing.T) {
	canonicalizer := NewBFFV1Canonicalizer()
	t.Run("[BR-20/AC-54] 有体登录请求的规范字节与签名向量", func(t *testing.T) {
		scope := SigningScope{
			Method:       http.MethodPost,
			Path:         _bffV1TestPathLogin,
			Scope:        BFFV1Scope,
			Purpose:      "login",
			IssuedAt:     _bffV1TestClockTime,
			Nonce:        _bffV1TestNonceOne,
			SigningKeyID: _testSignA,
			Body:         bffV1TestEncryptedBody(_bffV1TestPlaintext),
		}
		got, err := canonicalizer.CanonicalRequest(scope)
		if err != nil {
			t.Fatalf("CanonicalRequest() error = %v; want nil", err)
		}
		want := "BFF1\n" +
			"POST\n" +
			"/bff/v1/login\n" +
			"\n" +
			"\n" +
			"login\n" +
			"1767225600\n" +
			"nonce-0001\n" +
			"gin-admin/bff/v1\n" +
			"sign-a\n" +
			"f501336fe8a4c7bb7542567b6e01474f358af02596ac498209445f08f16886b3\n"
		if string(got) != want {
			t.Fatalf("CanonicalRequest() = %q; want %q", got, want)
		}
		if gotSig, wantSig := bffV1TestSign(got, _bffV1TestSigningSecret), "4ir1UmRNIlYLMkM8hozj8HcscbUdwwnoyld9X-G8ick"; gotSig != wantSig {
			t.Fatalf("签名 = %q; want %q", gotSig, wantSig)
		}
	})

	t.Run("[BR-20/AC-54] 无体查询请求的 RFC 3986 排序编码、授权头与尾随换行", func(t *testing.T) {
		scope := SigningScope{
			Method:        http.MethodGet,
			Path:          _bffV1TestPathAccount,
			Query:         url.Values{"b": {"2", "1"}, "a": {"x y", "z"}},
			Authorization: "Bearer access-token-demo",
			Scope:         BFFV1Scope,
			Purpose:       "interactive",
			IssuedAt:      _bffV1TestClockTime,
			Nonce:         _bffV1TestNonceTwo,
			SigningKeyID:  _testSignOld,
		}
		got, err := canonicalizer.CanonicalRequest(scope)
		if err != nil {
			t.Fatalf("CanonicalRequest() error = %v; want nil", err)
		}
		want := "BFF1\n" +
			"GET\n" +
			"/bff/v1/accounts\n" +
			"a=x%20y&a=z&b=1&b=2\n" +
			"Bearer access-token-demo\n" +
			"interactive\n" +
			"1767225600\n" +
			"nonce-0002\n" +
			"gin-admin/bff/v1\n" +
			"sign-old\n" +
			"-\n"
		if string(got) != want {
			t.Fatalf("CanonicalRequest() = %q; want %q", got, want)
		}
		if gotSig, wantSig := bffV1TestSign(got, _bffV1TestOldSecret), "qW2GI94q7ZRvJ8-wDv0q-i9zFw-nZ8Ux9yZOCUcLiTQ"; gotSig != wantSig {
			t.Fatalf("签名 = %q; want %q", gotSig, wantSig)
		}
	})

	t.Run("[BR-20/AC-54] 查询保留字符按 RFC 3986 百分号编码且方法大写", func(t *testing.T) {
		scope := SigningScope{
			Method:       "get",
			Path:         _bffV1TestPathAccount,
			Query:        url.Values{"space": {"a b"}, "slash": {"a/b"}, "tilde": {"~_-.!"}, "plus": {"a+b"}},
			Scope:        BFFV1Scope,
			Purpose:      "background",
			IssuedAt:     _bffV1TestClockTime,
			Nonce:        _bffV1TestNonceTwo,
			SigningKeyID: _testSignA,
		}
		got, err := canonicalizer.CanonicalRequest(scope)
		if err != nil {
			t.Fatalf("CanonicalRequest() error = %v; want nil", err)
		}
		if !strings.Contains(string(got), "\nGET\n/bff/v1/accounts\nplus=a%2Bb&slash=a%2Fb&space=a%20b&tilde=~_-.%21\n") {
			t.Fatalf("查询规范行 = %q; want plus=a%%2Bb&slash=a%%2Fb&space=a%%20b&tilde=~_-.%%21", got)
		}
	})

	t.Run("[BR-20/AC-55] 响应规范字节与签名向量绑定原请求摘要", func(t *testing.T) {
		got, err := canonicalizer.CanonicalResponse(
			bffV1TestBinding(),
			_bffV1TestClockTime,
			http.StatusOK,
			bffV1TestEncryptedBody(_bffV1TestRspPlain),
		)
		if err != nil {
			t.Fatalf("CanonicalResponse() error = %v; want nil", err)
		}
		want := "BFF1-RESPONSE\n" +
			"GET\n" +
			"/bff/v1/me\n" +
			"gin-admin/bff/v1\n" +
			"nonce-0001\n" +
			"000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f\n" +
			"1767225600\n" +
			"200\n" +
			"e22b38e540f10d64d2c0099e1673ce6e7c62dbaa134ee7634140432c41145e3d\n"
		if string(got) != want {
			t.Fatalf("CanonicalResponse() = %q; want %q", got, want)
		}
		if gotSig, wantSig := bffV1TestSign(got, _bffV1TestSigningSecret), "kTDcDqwj7Mu5LOxaMv9LZPixbnp4wmlyu-5Trn-lMMo"; gotSig != wantSig {
			t.Fatalf("响应签名 = %q; want %q", gotSig, wantSig)
		}
	})

	t.Run("[BR-20/AC-55] 无响应密文时最后一行使用短横线", func(t *testing.T) {
		got, err := canonicalizer.CanonicalResponse(
			bffV1TestBinding(),
			_bffV1TestClockTime,
			http.StatusNoContent,
			nil,
		)
		if err != nil {
			t.Fatalf("CanonicalResponse() error = %v; want nil", err)
		}
		want := "BFF1-RESPONSE\n" +
			"GET\n" +
			"/bff/v1/me\n" +
			"gin-admin/bff/v1\n" +
			"nonce-0001\n" +
			"000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f\n" +
			"1767225600\n" +
			"204\n" +
			"-\n"
		if string(got) != want {
			t.Fatalf("CanonicalResponse() = %q; want %q", got, want)
		}
	})
}

// Test_BFFV1Canonicalize_RejectsMalformedScope 验证缺失或含换行的签名范围被拒。
func Test_BFFV1Canonicalize_RejectsMalformedScope(t *testing.T) {
	canonicalizer := NewBFFV1Canonicalizer()
	validRequest := func() SigningScope {
		return SigningScope{
			Method:       http.MethodPost,
			Path:         _bffV1TestPathLogin,
			Scope:        BFFV1Scope,
			Purpose:      "login",
			IssuedAt:     _bffV1TestClockTime,
			Nonce:        _bffV1TestNonceOne,
			SigningKeyID: _testSignA,
		}
	}
	validResponse := func() ResponseBinding { return bffV1TestBinding() }
	requestCases := []struct {
		name   string
		mutate func(*SigningScope)
	}{
		{name: "缺少方法", mutate: func(scope *SigningScope) { scope.Method = "" }},
		{name: "方法含空白", mutate: func(scope *SigningScope) { scope.Method = "GE T" }},
		{name: "缺少路径", mutate: func(scope *SigningScope) { scope.Path = "" }},
		{name: "路径不以斜线开头", mutate: func(scope *SigningScope) { scope.Path = "bff/v1/login" }},
		{name: "路径含换行", mutate: func(scope *SigningScope) { scope.Path = "/bff/v1/login\ninject" }},
		{name: "缺少作用域", mutate: func(scope *SigningScope) { scope.Scope = "" }},
		{name: "缺少用途", mutate: func(scope *SigningScope) { scope.Purpose = "" }},
		{name: "缺少 Nonce", mutate: func(scope *SigningScope) { scope.Nonce = "" }},
		{name: "Nonce 含换行", mutate: func(scope *SigningScope) { scope.Nonce = "nonce\ninject" }},
		{name: "缺少签名密钥标识", mutate: func(scope *SigningScope) { scope.SigningKeyID = "" }},
		{name: "签发时间为零", mutate: func(scope *SigningScope) { scope.IssuedAt = time.Time{} }},
		{name: "授权头含换行", mutate: func(scope *SigningScope) { scope.Authorization = "Bearer x\ninject" }},
		{name: "加密体缺少密钥标识", mutate: func(scope *SigningScope) { scope.Body = &EncryptedBody{Nonce: []byte{1}, Ciphertext: []byte{2}} }},
		{name: "加密体缺少 Nonce", mutate: func(scope *SigningScope) { scope.Body = &EncryptedBody{KeyID: "enc-a", Ciphertext: []byte{2}} }},
		{name: "加密体缺少密文", mutate: func(scope *SigningScope) { scope.Body = &EncryptedBody{KeyID: "enc-a", Nonce: []byte{1}} }},
	}
	for _, tc := range requestCases {
		t.Run("[BR-20/AC-54] "+tc.name, func(t *testing.T) {
			scope := validRequest()
			tc.mutate(&scope)
			if got, err := canonicalizer.CanonicalRequest(scope); err == nil {
				t.Fatalf("CanonicalRequest() = %q, err = nil; want non-nil error", got)
			}
		})
	}

	responseCases := []struct {
		name   string
		mutate func(*ResponseBinding, *time.Time, *int, **EncryptedBody)
	}{
		{name: "缺少请求方法", mutate: func(binding *ResponseBinding, _ *time.Time, _ *int, _ **EncryptedBody) { binding.Method = "" }},
		{name: "缺少请求路径", mutate: func(binding *ResponseBinding, _ *time.Time, _ *int, _ **EncryptedBody) { binding.Path = "" }},
		{name: "缺少请求作用域", mutate: func(binding *ResponseBinding, _ *time.Time, _ *int, _ **EncryptedBody) { binding.Scope = "" }},
		{name: "缺少请求 Nonce", mutate: func(binding *ResponseBinding, _ *time.Time, _ *int, _ **EncryptedBody) { binding.Nonce = "" }},
		{name: "签发时间为零", mutate: func(_ *ResponseBinding, issuedAt *time.Time, _ *int, _ **EncryptedBody) { *issuedAt = time.Time{} }},
		{name: "状态码过低", mutate: func(_ *ResponseBinding, _ *time.Time, status *int, _ **EncryptedBody) { *status = 99 }},
		{name: "状态码过高", mutate: func(_ *ResponseBinding, _ *time.Time, status *int, _ **EncryptedBody) { *status = 600 }},
		{name: "响应加密体缺少密文", mutate: func(_ *ResponseBinding, _ *time.Time, _ *int, body **EncryptedBody) {
			*body = &EncryptedBody{KeyID: "enc-a", Nonce: []byte{1}}
		}},
	}
	for _, tc := range responseCases {
		t.Run("[BR-20/AC-55] "+tc.name, func(t *testing.T) {
			binding := validResponse()
			issuedAt := _bffV1TestClockTime
			status := http.StatusOK
			var body *EncryptedBody
			tc.mutate(&binding, &issuedAt, &status, &body)
			if got, err := canonicalizer.CanonicalResponse(binding, issuedAt, status, body); err == nil {
				t.Fatalf("CanonicalResponse() = %q, err = nil; want non-nil error", got)
			}
		})
	}
}

// bffV1TestRequestWire 是测试侧独立构造的冻结请求信封 JSON。
type bffV1TestRequestWire struct {
	Scope        string       `json:"scope"`
	Purpose      string       `json:"purpose"`
	IssuedAt     int64        `json:"issued_at"`
	Nonce        string       `json:"nonce"`
	SigningKeyID string       `json:"signing_key_id"`
	Signature    string       `json:"signature"`
	Encryption   *testEncWire `json:"encryption,omitempty"`
}

// testEncWire 是测试侧独立构造的 encryption 对象。
type testEncWire struct {
	KeyID      string `json:"key_id"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
}

// bffV1TestResponseWire 是测试侧独立解析的冻结响应信封 JSON。
type bffV1TestResponseWire struct {
	Scope         string       `json:"scope"`
	IssuedAt      int64        `json:"issued_at"`
	SigningKeyID  string       `json:"signing_key_id"`
	Signature     string       `json:"signature"`
	Method        string       `json:"method"`
	Path          string       `json:"path"`
	Nonce         string       `json:"nonce"`
	RequestDigest string       `json:"request_digest"`
	Status        int          `json:"status"`
	Encryption    *testEncWire `json:"encryption"`
}

// bffV1TestHeaderInput 返回携带单个信封头的只读传输输入。
func bffV1TestHeaderInput(t *testing.T, method, path string, headerValues []string) TransportInput {
	t.Helper()
	header := make(http.Header)
	for _, value := range headerValues {
		header.Add(BFFV1EnvelopeHeader, value)
	}
	return TransportInput{Method: method, Path: path, Header: header}
}

// bffV1TestEncodeRequestHeader 按冻结字段编码请求信封 JSON。
func bffV1TestEncodeRequestHeader(t *testing.T, wire bffV1TestRequestWire) string {
	t.Helper()
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatalf("json.Marshal(request wire) error = %v", err)
	}
	return string(raw)
}

// Test_BFFV1Codec_DecodeRequest_AcceptsFrozenEnvelope 验证无体与有体请求信封的字段解码。
func Test_BFFV1Codec_DecodeRequest_AcceptsFrozenEnvelope(t *testing.T) {
	codec := NewBFFV1Codec()
	signature := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, sha256.Size))
	t.Run("[BR-20/AC-54] 解码无体 GET 请求信封", func(t *testing.T) {
		wire := bffV1TestRequestWire{
			Scope:        BFFV1Scope,
			Purpose:      "interactive",
			IssuedAt:     _bffV1TestIssuedAt,
			Nonce:        _bffV1TestNonceOne,
			SigningKeyID: _testSignA,
			Signature:    signature,
		}
		input := bffV1TestHeaderInput(t, http.MethodGet, _bffV1TestPathMe, []string{bffV1TestEncodeRequestHeader(t, wire)})
		got, err := codec.DecodeRequest(input)
		if err != nil {
			t.Fatalf("DecodeRequest() error = %v; want nil", err)
		}
		if got.Scope != BFFV1Scope || got.Purpose != "interactive" || got.SigningKeyID != _testSignA ||
			got.Nonce != _bffV1TestNonceOne || !got.IssuedAt.Equal(_bffV1TestClockTime) || got.Body != nil {
			t.Fatalf("DecodeRequest() = %+v; want fields matching frozen envelope without body", got)
		}
		if !bytes.Equal(got.Signature, bytes.Repeat([]byte{0x5a}, sha256.Size)) {
			t.Fatalf("DecodeRequest() signature = %x; want 32 bytes of 0x5a", got.Signature)
		}
	})

	t.Run("[BR-20/AC-54] 解码加密体字段并校验 base64url 无填充", func(t *testing.T) {
		nonce := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
		ciphertext := []byte("ciphertext-demo")
		wire := bffV1TestRequestWire{
			Scope:        BFFV1Scope,
			Purpose:      "login",
			IssuedAt:     _bffV1TestIssuedAt,
			Nonce:        _bffV1TestNonceOne,
			SigningKeyID: _testSignA,
			Signature:    signature,
			Encryption: &testEncWire{
				KeyID:      _testEncA,
				Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
				Ciphertext: base64.RawURLEncoding.EncodeToString(ciphertext),
			},
		}
		input := bffV1TestHeaderInput(t, http.MethodPost, _bffV1TestPathLogin, []string{bffV1TestEncodeRequestHeader(t, wire)})
		got, err := codec.DecodeRequest(input)
		if err != nil {
			t.Fatalf("DecodeRequest() error = %v; want nil", err)
		}
		if got.Body == nil || got.Body.KeyID != _testEncA ||
			!bytes.Equal(got.Body.Nonce, nonce) || !bytes.Equal(got.Body.Ciphertext, ciphertext) {
			t.Fatalf("DecodeRequest() body = %+v; want decoded nonce and ciphertext", got.Body)
		}
	})

	t.Run("[BR-20/AC-54] 信封只包含冻结字段名", func(t *testing.T) {
		raw, err := json.Marshal(bffV1TestRequestWire{
			Scope: BFFV1Scope, Purpose: "login", IssuedAt: _bffV1TestIssuedAt,
			Nonce: _bffV1TestNonceOne, SigningKeyID: _testSignA, Signature: signature,
			Encryption: &testEncWire{
				KeyID:      _testEncA,
				Nonce:      base64.RawURLEncoding.EncodeToString(make([]byte, 12)),
				Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1}),
			},
		})
		if err != nil {
			t.Fatalf("json.Marshal() error = %v", err)
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(raw, &object); err != nil {
			t.Fatalf("json.Unmarshal() error = %v", err)
		}
		for _, name := range []string{"scope", "purpose", "issued_at", "nonce", "signing_key_id", "signature", "encryption"} {
			if _, exists := object[name]; !exists {
				t.Fatalf("请求信封缺少字段 %q; got keys = %v", name, object)
			}
		}
		var encryption map[string]json.RawMessage
		if err := json.Unmarshal(object["encryption"], &encryption); err != nil {
			t.Fatalf("解析 encryption 失败: %v", err)
		}
		for _, name := range []string{"key_id", "nonce", "ciphertext"} {
			if _, exists := encryption[name]; !exists {
				t.Fatalf("encryption 缺少字段 %q; got keys = %v", name, encryption)
			}
		}
	})
}

// Test_BFFV1Codec_DecodeRequest_RejectsMalformedEnvelopes 验证畸形信封被拒且不进入后续链路。
func Test_BFFV1Codec_DecodeRequest_RejectsMalformedEnvelopes(t *testing.T) {
	codec := NewBFFV1Codec()
	signature := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, sha256.Size))
	valid := bffV1TestRequestWire{
		Scope: BFFV1Scope, Purpose: "interactive", IssuedAt: _bffV1TestIssuedAt,
		Nonce: _bffV1TestNonceOne, SigningKeyID: _testSignA, Signature: signature,
	}
	headerFor := func(wire bffV1TestRequestWire) []string { return []string{bffV1TestEncodeRequestHeader(t, wire)} }
	rawJSON := func(t *testing.T, wire bffV1TestRequestWire) string { return bffV1TestEncodeRequestHeader(t, wire) }
	bodyWire := valid
	bodyWire.Encryption = &testEncWire{
		KeyID: _testEncA, Nonce: base64.RawURLEncoding.EncodeToString(make([]byte, 12)),
		Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3}),
	}
	bodyRaw := rawJSON(t, bodyWire)

	cases := []struct {
		name    string
		method  string
		headers []string
		body    []byte
	}{
		{name: "缺少信封头", headers: nil},
		{name: "信封头为空", headers: []string{""}},
		{name: "信封头重复", headers: append(headerFor(valid), headerFor(valid)...)},
		{name: "信封不是 JSON", headers: []string{"{"}},
		{name: "信封后有多余 JSON", headers: []string{rawJSON(t, valid) + `{}`}},
		{name: "信封包含未知字段", headers: []string{strings.Replace(rawJSON(t, valid), `"scope":`, `"extra":"x","scope":`, 1)}},
		{name: "信封包含重复字段", headers: []string{strings.Replace(rawJSON(t, valid), `"nonce":`, `"nonce":"other","nonce":`, 1)}},
		{name: "Scope 大小写别名", headers: []string{strings.Replace(rawJSON(t, valid), `"scope":`, `"Scope":`, 1)}},
		{name: "Nonce 大小写别名", headers: []string{strings.Replace(rawJSON(t, valid), `"nonce":`, `"Nonce":`, 1)}},
		{name: "scope 与 Scope 逻辑重复", headers: []string{strings.Replace(rawJSON(t, valid), `"scope":`, `"Scope":"alias","scope":`, 1)}},
		{name: "signature 含 CRLF", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Signature = signature[:10] + "\r\n" + signature[10:]
			return value
		}())},
		{name: "signature 含 LF", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Signature = signature[:10] + "\n" + signature[10:]
			return value
		}())},
		{name: "缺少 scope", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.Scope = ""; return value }())},
		{name: "缺少 purpose", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.Purpose = ""; return value }())},
		{name: "缺少 nonce", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.Nonce = ""; return value }())},
		{name: "缺少 signing_key_id", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.SigningKeyID = ""; return value }())},
		{name: "缺少 signature", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.Signature = ""; return value }())},
		{name: "signature 非 base64url", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.Signature = "***"; return value }())},
		{name: "signature 带填充", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Signature = base64.URLEncoding.EncodeToString(bytes.Repeat([]byte{0x5a}, sha256.Size))
			return value
		}())},
		{name: "signature 长度不足", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Signature = base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3})
			return value
		}())},
		{name: "issued_at 为零", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.IssuedAt = 0; return value }())},
		{name: "issued_at 为负数", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.IssuedAt = -1; return value }())},
		{name: "nonce 含换行", headers: headerFor(func() bffV1TestRequestWire { value := valid; value.Nonce = "nonce\ninject"; return value }())},
		{name: "原始请求体非空", headers: headerFor(valid), body: []byte("smuggled")},
		{name: "encryption 缺少 key_id", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Encryption = &testEncWire{Nonce: base64.RawURLEncoding.EncodeToString(make([]byte, 12)), Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1})}
			return value
		}())},
		{name: "encryption nonce 非法 base64url", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Encryption = &testEncWire{KeyID: _testEncA, Nonce: "***", Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1})}
			return value
		}())},
		{name: "encryption nonce 带填充", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Encryption = &testEncWire{KeyID: _testEncA, Nonce: base64.URLEncoding.EncodeToString(make([]byte, 10)), Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1})}
			return value
		}())},
		{name: "encryption key_id 大小写别名", headers: []string{strings.Replace(bodyRaw, `"key_id":`, `"Key_ID":`, 1)}},
		{name: "encryption key_id 与 Key_ID 逻辑重复", headers: []string{strings.Replace(bodyRaw, `"key_id":"enc-a"`, `"key_id":"enc-a","Key_ID":"enc-a"`, 1)}},
		{name: "encryption nonce 大小写别名", headers: []string{strings.Replace(bodyRaw, `"key_id":"enc-a","nonce":`, `"key_id":"enc-a","Nonce":`, 1)}},
		{name: "encryption nonce 含换行", headers: headerFor(func() bffV1TestRequestWire {
			value := bodyWire
			value.Encryption = &testEncWire{
				KeyID: _testEncA, Nonce: base64.RawURLEncoding.EncodeToString(make([]byte, 12)) + "\n",
				Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1}),
			}
			return value
		}())},
		{name: "encryption ciphertext 含换行", headers: headerFor(func() bffV1TestRequestWire {
			value := bodyWire
			value.Encryption = &testEncWire{
				KeyID: _testEncA, Nonce: base64.RawURLEncoding.EncodeToString(make([]byte, 12)),
				Ciphertext: base64.RawURLEncoding.EncodeToString([]byte{1, 2, 3}) + "\r\n",
			}
			return value
		}())},
		{name: "encryption ciphertext 为空", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Encryption = &testEncWire{KeyID: _testEncA, Nonce: base64.RawURLEncoding.EncodeToString(make([]byte, 12)), Ciphertext: ""}
			return value
		}())},
		{name: "encryption 缺少 ciphertext", headers: headerFor(func() bffV1TestRequestWire {
			value := valid
			value.Encryption = &testEncWire{KeyID: _testEncA, Nonce: base64.RawURLEncoding.EncodeToString(make([]byte, 12))}
			return value
		}())},
	}
	for _, tc := range cases {
		t.Run("[BR-20/AC-54] "+tc.name, func(t *testing.T) {
			input := bffV1TestHeaderInput(t, http.MethodPost, _bffV1TestPathLogin, tc.headers)
			input.Body = tc.body
			if got, err := codec.DecodeRequest(input); err == nil {
				t.Fatalf("DecodeRequest() = %+v, err = nil; want non-nil error", got)
			}
		})
	}
}

// bffV1TestDecodeBase64URL 以冻结 base64url 字符集严格解码，不以非 Strict 解码器忽略换行。
func bffV1TestDecodeBase64URL(t *testing.T, label, value string) []byte {
	t.Helper()
	for index := 0; index < len(value); index++ {
		character := value[index]
		if (character >= 'A' && character <= 'Z') ||
			(character >= 'a' && character <= 'z') ||
			(character >= '0' && character <= '9') ||
			character == '-' || character == '_' {
			continue
		}
		t.Fatalf("%s 含非法 base64url 字符 %q at %d; value=%q; want [A-Za-z0-9_-] 无填充", label, character, index, value)
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil {
		t.Fatalf("%s 严格 base64url 解码 error = %v; value=%q; want nil", label, err, value)
	}
	return decoded
}

// Test_BFFV1Codec_StrictBase64URL 验证 base64url 字符集、无填充与严格尾随位检查。
func Test_BFFV1Codec_StrictBase64URL(t *testing.T) {
	for _, valid := range []struct {
		name  string
		value string
		bytes []byte
	}{
		{name: "四个字符三字节", value: "AQID", bytes: []byte{1, 2, 3}},
		{name: "无填充两字节", value: "AQI", bytes: []byte{1, 2}},
	} {
		t.Run("[BR-20/AC-54] 合法 "+valid.name, func(t *testing.T) {
			got, err := decodeBFFV1Base64URL("field", valid.value)
			if err != nil || !bytes.Equal(got, valid.bytes) {
				t.Fatalf("decodeBFFV1Base64URL(%q) = (%v, %v); want (%v, nil)", valid.value, got, err, valid.bytes)
			}
		})
	}
	invalid := []struct {
		name  string
		value string
	}{
		{name: "末尾 CR", value: "AQID\r"},
		{name: "末尾 LF", value: "AQID\n"},
		{name: "中间 LF", value: "AQ\nID"},
		{name: "中间 CRLF", value: "AQ\r\nID"},
		{name: "空格", value: "AQ ID"},
		{name: "制表符", value: "AQ\tID"},
		{name: "标准 base64 加号", value: "AQ+ID"},
		{name: "标准 base64 斜线", value: "AQ/ID"},
		{name: "带填充", value: "AQID="},
		{name: "非规范尾随位", value: "AQJ"},
		{name: "空字符串", value: ""},
		{name: "非法字符", value: "***"},
	}
	for _, tc := range invalid {
		t.Run("[BR-20/AC-54] 拒绝 "+tc.name, func(t *testing.T) {
			got, err := decodeBFFV1Base64URL("field", tc.value)
			if err == nil {
				t.Fatalf("decodeBFFV1Base64URL(%q) = %v, err=nil; want non-nil error", tc.value, got)
			}
		})
	}
}

// Test_BFFV1Codec_EncodeResponse_RoundTripAndRejectsInvalid 验证响应信封编码与错误处理。
func Test_BFFV1Codec_EncodeResponse_RoundTripAndRejectsInvalid(t *testing.T) {
	codec := NewBFFV1Codec()
	signature := bytes.Repeat([]byte{0x6b}, sha256.Size)
	valid := func() ProtectedResponse {
		return ProtectedResponse{
			Binding:      bffV1TestBinding(),
			IssuedAt:     _bffV1TestClockTime,
			Status:       http.StatusOK,
			Body:         bffV1TestEncryptedBody(_bffV1TestRspPlain),
			SigningKeyID: _testSignA,
			Signature:    signature,
		}
	}
	t.Run("[BR-20/AC-55] 编码字段、base64url 无填充与原请求绑定摘要", func(t *testing.T) {
		encoded, err := codec.EncodeResponse(valid())
		if err != nil {
			t.Fatalf("EncodeResponse() error = %v; want nil", err)
		}
		if encoded.ContentType != "application/json; charset=utf-8" {
			t.Fatalf("ContentType = %q; want %q", encoded.ContentType, "application/json; charset=utf-8")
		}
		var wire bffV1TestResponseWire
		if err := json.Unmarshal(encoded.Body, &wire); err != nil {
			t.Fatalf("响应信封 JSON 解码失败: %v; body = %s", err, encoded.Body)
		}
		if wire.Scope != BFFV1Scope || wire.SigningKeyID != _testSignA || wire.Method != http.MethodGet ||
			wire.Path != _bffV1TestPathMe || wire.Nonce != _bffV1TestNonceOne ||
			wire.Status != http.StatusOK || wire.IssuedAt != _bffV1TestIssuedAt {
			t.Fatalf("响应信封 = %+v; want frozen binding fields", wire)
		}
		if wire.RequestDigest != hex.EncodeToString(_bffV1TestRequestDigest) {
			t.Fatalf("request_digest = %q; want %q", wire.RequestDigest, hex.EncodeToString(_bffV1TestRequestDigest))
		}
		if wire.Signature != base64.RawURLEncoding.EncodeToString(signature) {
			t.Fatalf("signature = %q; want raw base64url %q", wire.Signature, base64.RawURLEncoding.EncodeToString(signature))
		}
		if wire.Encryption == nil || wire.Encryption.KeyID != _testEncA ||
			wire.Encryption.Nonce != base64.RawURLEncoding.EncodeToString(bffV1TestBytes(0, 11)) ||
			wire.Encryption.Ciphertext != base64.RawURLEncoding.EncodeToString([]byte(_bffV1TestRspPlain)) {
			t.Fatalf("encryption = %+v; want base64url encoded key/nonce/ciphertext", wire.Encryption)
		}
	})

	invalidCases := []struct {
		name   string
		mutate func(*ProtectedResponse)
	}{
		{name: "缺少请求方法", mutate: func(r *ProtectedResponse) { r.Binding.Method = "" }},
		{name: "缺少请求路径", mutate: func(r *ProtectedResponse) { r.Binding.Path = "" }},
		{name: "缺少请求作用域", mutate: func(r *ProtectedResponse) { r.Binding.Scope = "" }},
		{name: "缺少请求 Nonce", mutate: func(r *ProtectedResponse) { r.Binding.Nonce = "" }},
		{name: "签发时间为零", mutate: func(r *ProtectedResponse) { r.IssuedAt = time.Time{} }},
		{name: "状态码过低", mutate: func(r *ProtectedResponse) { r.Status = 99 }},
		{name: "状态码过高", mutate: func(r *ProtectedResponse) { r.Status = 600 }},
		{name: "缺少签名密钥标识", mutate: func(r *ProtectedResponse) { r.SigningKeyID = "" }},
		{name: "签名长度不足", mutate: func(r *ProtectedResponse) { r.Signature = []byte{1, 2, 3} }},
		{name: "缺少加密体", mutate: func(r *ProtectedResponse) { r.Body = nil }},
		{name: "加密体缺少密钥标识", mutate: func(r *ProtectedResponse) { r.Body.KeyID = "" }},
		{name: "加密体缺少 Nonce", mutate: func(r *ProtectedResponse) { r.Body.Nonce = nil }},
		{name: "加密体缺少密文", mutate: func(r *ProtectedResponse) { r.Body.Ciphertext = nil }},
	}
	for _, tc := range invalidCases {
		t.Run("[BR-20/AC-55] "+tc.name, func(t *testing.T) {
			response := valid()
			tc.mutate(&response)
			if got, err := codec.EncodeResponse(response); err == nil {
				t.Fatalf("EncodeResponse() = %+v, err = nil; want non-nil error", got)
			}
		})
	}
}

// bffV1TestPipelineEnv 是使用生产 BFF v1 适配器与既有测试替身构建的最小管线夹具。
type bffV1TestPipelineEnv struct {
	clock *testClock
	pipe  *Pipeline
}

// newBFFV1TestPipelineEnv 用合成密钥与受控时钟构建最小 BFF 管线。
func newBFFV1TestPipelineEnv(t *testing.T) *bffV1TestPipelineEnv {
	t.Helper()
	clock := &testClock{now: _bffV1TestClockTime}
	signKeys, err := NewSigningKeyRing(_testSignA, []KeyMaterial{{ID: _testSignA, Secret: append([]byte(nil), _bffV1TestSigningSecret...)}})
	if err != nil {
		t.Fatalf("NewSigningKeyRing() error = %v", err)
	}
	encKeys, err := NewEncryptionKeyRing(_testEncA, []KeyMaterial{{ID: _testEncA, Secret: append([]byte(nil), _bffV1TestEncSecret...)}})
	if err != nil {
		t.Fatalf("NewEncryptionKeyRing() error = %v", err)
	}
	responder, err := handler.NewErrorResponder(nil)
	if err != nil {
		t.Fatalf("handler.NewErrorResponder() error = %v", err)
	}
	options := PipelineOptions{
		Clock:            clock,
		Responder:        responder,
		Logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		RateLimiter:      &fakeLimiter{allowed: true},
		MaxRequestBytes:  1 << 20,
		MaxResponseBytes: 1 << 20,
		Protection: ProtectionOptions{
			Scope:          BFFV1Scope,
			RequestWindow:  30 * time.Second,
			NonceRetention: 2 * time.Minute,
			SigningKeys:    signKeys,
			EncryptionKeys: encKeys,
			Canonicalizer:  NewBFFV1Canonicalizer(),
			Codec:          NewBFFV1Codec(),
			NonceBarrier:   &fakeNonceBarrier{clock: clock, entries: make(map[string]time.Time)},
			IngressGate:    &fakeIngressGate{fence: "bff-v1-fence"},
			Authenticator:  &fakeAuthenticator{tokens: map[string]Identity{}},
		},
	}
	pipeline, err := BuildPipeline(options)
	if err != nil {
		t.Fatalf("BuildPipeline() error = %v", err)
	}
	return &bffV1TestPipelineEnv{clock: clock, pipe: pipeline}
}

// bffV1TestSignedRequest 用生产规范化器签名并编码为真实信封头，再经生产编解码器解码。
func bffV1TestSignedRequest(
	t *testing.T,
	method, path string,
	query url.Values,
	authorization, purpose string,
	nonce, plaintext string,
	withBody bool,
) (TransportInput, RequestEnvelope, []byte) {
	t.Helper()
	scope := SigningScope{
		Method: method, Path: path, Query: query, Authorization: authorization,
		Purpose: purpose, IssuedAt: _bffV1TestClockTime, Nonce: nonce, Scope: BFFV1Scope, SigningKeyID: _testSignA,
	}
	if withBody {
		body, err := sealAESGCM(_testEncA, _bffV1TestEncSecret, []byte(plaintext))
		if err != nil {
			t.Fatalf("sealAESGCM() error = %v", err)
		}
		scope.Body = body
	}
	canonical, err := NewBFFV1Canonicalizer().CanonicalRequest(scope)
	if err != nil {
		t.Fatalf("CanonicalRequest() error = %v", err)
	}
	wire := bffV1TestRequestWire{
		Scope:        scope.Scope,
		Purpose:      scope.Purpose,
		IssuedAt:     scope.IssuedAt.Unix(),
		Nonce:        scope.Nonce,
		SigningKeyID: scope.SigningKeyID,
		Signature:    base64.RawURLEncoding.EncodeToString(hmacSHA256(_bffV1TestSigningSecret, canonical)),
	}
	if scope.Body != nil {
		wire.Encryption = &testEncWire{
			KeyID:      scope.Body.KeyID,
			Nonce:      base64.RawURLEncoding.EncodeToString(scope.Body.Nonce),
			Ciphertext: base64.RawURLEncoding.EncodeToString(scope.Body.Ciphertext),
		}
	}
	header := make(http.Header)
	header.Set(BFFV1EnvelopeHeader, bffV1TestEncodeRequestHeader(t, wire))
	if authorization != "" {
		header.Set("Authorization", authorization)
	}
	input := TransportInput{Method: method, Path: path, Query: query, Header: header}
	envelope, err := NewBFFV1Codec().DecodeRequest(input)
	if err != nil {
		t.Fatalf("DecodeRequest() error = %v", err)
	}
	return input, envelope, canonical
}

// bffV1TestProtectedFromWire 把测试侧解析的响应信封还原为受保护响应语义结构。
func bffV1TestProtectedFromWire(t *testing.T, wire bffV1TestResponseWire) ProtectedResponse {
	t.Helper()
	signature := bffV1TestDecodeBase64URL(t, "response.signature", wire.Signature)
	digest, err := hex.DecodeString(wire.RequestDigest)
	if err != nil || len(digest) != sha256.Size {
		t.Fatalf("响应 request_digest 无效: %q, err = %v", wire.RequestDigest, err)
	}
	var requestDigest [sha256.Size]byte
	copy(requestDigest[:], digest)
	if wire.Encryption == nil {
		t.Fatalf("响应信封缺少 encryption")
	}
	nonce := bffV1TestDecodeBase64URL(t, "response.encryption.nonce", wire.Encryption.Nonce)
	ciphertext := bffV1TestDecodeBase64URL(t, "response.encryption.ciphertext", wire.Encryption.Ciphertext)
	return ProtectedResponse{
		Binding: ResponseBinding{
			Method:        wire.Method,
			Path:          wire.Path,
			Scope:         wire.Scope,
			Nonce:         wire.Nonce,
			RequestDigest: requestDigest,
		},
		IssuedAt:     time.Unix(wire.IssuedAt, 0).UTC(),
		Status:       wire.Status,
		Body:         &EncryptedBody{KeyID: wire.Encryption.KeyID, Nonce: nonce, Ciphertext: ciphertext},
		SigningKeyID: wire.SigningKeyID,
		Signature:    signature,
	}
}

// Test_BFFV1Pipeline_RequestResponseBindingAndDecryptOrder 用生产适配器验证管线端到端边界。
func Test_BFFV1Pipeline_RequestResponseBindingAndDecryptOrder(t *testing.T) {
	env := newBFFV1TestPipelineEnv(t)
	input, envelope, canonical := bffV1TestSignedRequest(
		t, http.MethodPost, _bffV1TestPathLogin, nil, "", "login",
		"nonce-pipeline-1", `{"tenant_key":"tenant-demo"}`, true,
	)
	verified, err := env.pipe.VerifyRequest(input, envelope)
	if err != nil {
		t.Fatalf("VerifyRequest() error = %v; want nil", err)
	}
	if verified.Digest != sha256.Sum256(canonical) {
		t.Fatalf("VerifiedRequest.Digest = %x; want %x", verified.Digest, sha256.Sum256(canonical))
	}

	tampered := input
	tampered.Query = url.Values{"inject": {"1"}}
	if _, err := env.pipe.VerifyRequest(tampered, envelope); err == nil {
		t.Fatalf("VerifyRequest(tampered query) error = nil; want signature rejection")
	}

	env.clock.set(_bffV1TestClockTime.Add(30*time.Second + time.Second))
	if _, err := env.pipe.VerifyRequest(input, envelope); err == nil {
		t.Fatalf("VerifyRequest(expired) error = nil; want time window rejection")
	}
	env.clock.set(_bffV1TestClockTime)

	verified, err = env.pipe.VerifyRequest(input, envelope)
	if err != nil {
		t.Fatalf("VerifyRequest() after clock reset error = %v", err)
	}
	if _, err := env.pipe.ClaimNonce(context.Background(), verified); err != nil {
		t.Fatalf("ClaimNonce() error = %v; want nil", err)
	}
	if _, err := env.pipe.ClaimNonce(context.Background(), verified); err == nil {
		t.Fatalf("ClaimNonce() replay error = nil; want nonce rejection")
	}

	binding := ResponseBinding{
		Method:        verified.Scope.Method,
		Path:          verified.Scope.Path,
		Scope:         verified.Scope.Scope,
		Nonce:         verified.Scope.Nonce,
		RequestDigest: verified.Digest,
	}
	plaintext := []byte(`{"access_token":"synthetic-demo-token"}`)
	protected, err := env.pipe.ProtectResponse(binding, http.StatusOK, plaintext)
	if err != nil {
		t.Fatalf("ProtectResponse() error = %v", err)
	}
	status, gotPlaintext, err := env.pipe.VerifyResponse(binding, protected)
	if err != nil || status != http.StatusOK || !bytes.Equal(gotPlaintext, plaintext) {
		t.Fatalf("VerifyResponse() = (%d, %s, %v); want (200, %s, nil)", status, gotPlaintext, err, plaintext)
	}
	if protected.SigningKeyID != _testSignA {
		t.Fatalf("SigningKeyID = %q; want active key %q", protected.SigningKeyID, _testSignA)
	}
	wrongBinding := binding
	wrongBinding.Nonce = "another-request-nonce"
	if _, _, err := env.pipe.VerifyResponse(wrongBinding, protected); err == nil {
		t.Fatalf("VerifyResponse(wrong original binding) error = nil; want rejection")
	}

	encoded, err := NewBFFV1Codec().EncodeResponse(protected)
	if err != nil {
		t.Fatalf("EncodeResponse() error = %v", err)
	}
	var wire bffV1TestResponseWire
	if err := json.Unmarshal(encoded.Body, &wire); err != nil {
		t.Fatalf("json.Unmarshal(response envelope) error = %v", err)
	}
	reconstructed := bffV1TestProtectedFromWire(t, wire)
	if status, gotPlaintext, err := env.pipe.VerifyResponse(binding, reconstructed); err != nil ||
		status != http.StatusOK || !bytes.Equal(gotPlaintext, plaintext) {
		t.Fatalf("VerifyResponse(encoded envelope) = (%d, %s, %v); want (200, %s, nil)", status, gotPlaintext, err, plaintext)
	}

	rawCiphertext := bffV1TestDecodeBase64URL(t, "response.encryption.ciphertext", wire.Encryption.Ciphertext)
	rawCiphertext[len(rawCiphertext)-1] ^= 0xff
	tamperedWire := wire
	tamperedWire.Encryption = &testEncWire{
		KeyID:      wire.Encryption.KeyID,
		Nonce:      wire.Encryption.Nonce,
		Ciphertext: base64.RawURLEncoding.EncodeToString(rawCiphertext),
	}
	tamperedResponse := bffV1TestProtectedFromWire(t, tamperedWire)
	if _, _, err := env.pipe.VerifyResponse(binding, tamperedResponse); err == nil ||
		!strings.Contains(err.Error(), "签名不匹配") {
		t.Fatalf("VerifyResponse(tampered ciphertext without re-sign) error = %v; want signature mismatch before decrypt", err)
	}

	shortBody := &EncryptedBody{
		KeyID:      _testEncA,
		Nonce:      bffV1TestBytes(0, 11),
		Ciphertext: []byte{1, 2, 3},
	}
	shortCanonical, err := NewBFFV1Canonicalizer().CanonicalResponse(binding, protected.IssuedAt, protected.Status, shortBody)
	if err != nil {
		t.Fatalf("CanonicalResponse(short body) error = %v", err)
	}
	signedShort := ProtectedResponse{
		Binding:      binding,
		IssuedAt:     protected.IssuedAt,
		Status:       protected.Status,
		Body:         shortBody,
		SigningKeyID: _testSignA,
		Signature:    hmacSHA256(_bffV1TestSigningSecret, shortCanonical),
	}
	if _, _, err := env.pipe.VerifyResponse(binding, signedShort); err == nil ||
		strings.Contains(err.Error(), "签名不匹配") {
		t.Fatalf("VerifyResponse(valid signature, malformed ciphertext) error = %v; want decrypt rejection after signature accepted", err)
	}

	env.clock.set(_bffV1TestClockTime.Add(31 * time.Second))
	if _, _, err := env.pipe.VerifyResponse(binding, protected); err == nil ||
		!strings.Contains(err.Error(), "有效时间窗") {
		t.Fatalf("VerifyResponse(expired) error = %v; want time window rejection", err)
	}
}
