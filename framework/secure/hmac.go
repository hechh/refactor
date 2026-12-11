package secure

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
)

// Proof 保存签名验证后的时间和 nonce，由存储进行原子准入。
type Proof struct {
	TimestampMillis int64
	Nonce           string
}

// VerifySignature 绑定原始请求字节；本步骤不修改会话或占用 nonce。
func VerifySignature(c *gin.Context, key []byte, bearer string, limit int64) (Proof, error) {
	if len(key) != 32 {
		return Proof{}, ErrSessionInvalid
	}
	r := c.Request
	if !validTarget(r) {
		return Proof{}, ErrInvalidTarget
	}
	for _, name := range []string{"Content-Encoding", "X-HTTP-Method-Override", "X-Method-Override", "X-HTTP-Method", "X-Original-URL", "X-Rewrite-URL"} {
		if len(r.Header.Values(name)) != 0 {
			return Proof{}, ErrInvalidTarget
		}
	}
	body, err := handler.BodyBytes(c, limit)
	if err != nil {
		return Proof{}, ErrInvalidTarget
	}
	content := ""
	values := r.Header.Values("Content-Type")
	if len(values) > 1 || len(values) == 1 && values[0] != "application/json" {
		return Proof{}, ErrInvalidTarget
	}
	if len(body) != 0 {
		if len(values) != 1 || r.Method == http.MethodGet || r.Method == http.MethodDelete {
			return Proof{}, ErrInvalidTarget
		}
		content = values[0]
	}
	sig, ok := singleHeader(r, "X-Signature")
	signed, err := hex.DecodeString(sig)
	if !ok || err != nil || len(signed) != sha256.Size || hex.EncodeToString(signed) != sig {
		return Proof{}, ErrSignatureInvalid
	}
	rawTime, ok := singleHeader(r, "X-Timestamp")
	timestamp, err := strconv.ParseInt(rawTime, 10, 64)
	if !ok || err != nil || timestamp < 0 || strconv.FormatInt(timestamp, 10) != rawTime {
		return Proof{}, ErrTimestamp
	}
	nonce, ok := singleHeader(r, "X-Nonce")
	decoded, err := hex.DecodeString(nonce)
	if !ok || err != nil || len(decoded) != 16 || hex.EncodeToString(decoded) != nonce {
		return Proof{}, ErrNonce
	}
	bodyHash, bearerHash := sha256.Sum256(body), sha256.Sum256([]byte(bearer))
	canonical := strings.Join([]string{"GM-HMAC-V1", r.Method, r.RequestURI, content, hex.EncodeToString(bodyHash[:]),
		hex.EncodeToString(bearerHash[:]), rawTime, nonce}, "\n")
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(canonical))
	if !hmac.Equal(mac.Sum(nil), signed) {
		return Proof{}, ErrSignatureInvalid
	}
	return Proof{TimestampMillis: timestamp, Nonce: nonce}, nil
}

func singleHeader(r *http.Request, name string) (string, bool) {
	values := r.Header.Values(name)
	if len(values) != 1 || values[0] == "" {
		return "", false
	}
	return values[0], true
}

// validTarget 排除路由层可能二次解释的路径，保留查询串逐字节参与签名。
func validTarget(r *http.Request) bool {
	target := r.RequestURI
	if r.URL == nil || !strings.HasPrefix(target, "/") || strings.ContainsAny(target, "#\\\r\n\t ") ||
		r.URL.IsAbs() || r.URL.Host != "" || target != r.URL.RequestURI() {
		return false
	}
	rawPath, _, _ := strings.Cut(target, "?")
	if strings.Contains(rawPath, "//") {
		return false
	}
	for segment := range strings.SplitSeq(rawPath, "/") {
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\\x00\r\n%") {
			return false
		}
	}
	return true
}
