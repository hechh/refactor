package secure

import "github.com/gin-gonic/gin"

const (
	_IDENTITY_KEY = "platform-admin/secure/identity"
	_ADMITTED_KEY = "platform-admin/secure/admitted"
)

// Identity 只将已认证主体和会话标识交给业务层。
type Identity struct{ Subject, SessionID string }

// IdentityOf 读取当前请求的已认证身份。
func IdentityOf(c *gin.Context) (Identity, bool) {
	raw, _ := c.Get(_IDENTITY_KEY)
	id, ok := raw.(Identity)
	return id, ok && id.Subject != "" && id.SessionID != ""
}

// SessionAdmitted 表示请求已通过会话档位。
func SessionAdmitted(c *gin.Context) bool { _, ok := IdentityOf(c); return ok }

// Admitted 表示请求已通过包含原子 nonce 占用在内的完整校验。
func Admitted(c *gin.Context) bool { return c.GetBool(_ADMITTED_KEY) && SessionAdmitted(c) }
