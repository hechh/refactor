package secure

import (
	"context"
	"time"

	"platform-admin/pkg/uerror"
)

var (
	ErrAccessRequired  = uerror.New(uerror.INTERNAL_FAILURE_CODE, "access token required")
	ErrAccessInvalid   = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid access token")
	ErrAccessExpired   = uerror.New(uerror.INTERNAL_FAILURE_CODE, "expired access token")
	ErrSessionRequired = uerror.New(uerror.INTERNAL_FAILURE_CODE, "session cookie required")
	ErrSessionInvalid  = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid session")
	// ErrSessionTerminated 仅标记已确认终止、可安全清理涉事 Cookie 的会话。
	ErrSessionTerminated = uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "会话已终止：%w", ErrSessionInvalid)
	ErrSessionExpired    = uerror.New(uerror.INTERNAL_FAILURE_CODE, "expired session")
	ErrStoreUnavailable  = uerror.New(uerror.INTERNAL_FAILURE_CODE, "security state unavailable")
	ErrSignatureInvalid  = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid signature")
	ErrInvalidTarget     = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid signed request target or representation")
	ErrTimestamp         = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid timestamp")
	ErrNonce             = uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid nonce")
	ErrRequestExpired    = uerror.New(uerror.INTERNAL_FAILURE_CODE, "request timestamp outside window")
	ErrReplay            = uerror.New(uerror.INTERNAL_FAILURE_CODE, "nonce already admitted")
	ErrOrigin            = uerror.New(uerror.INTERNAL_FAILURE_CODE, "origin rejected")
	ErrCSRFHeader        = uerror.New(uerror.INTERNAL_FAILURE_CODE, "custom request header required")
)

// Claims 记录已校验的令牌身份和实际有效截止时间。
type Claims struct {
	Subject, SessionID    string
	ExpiresAt, ValidUntil time.Time
}

// ITokenVerifier 校验请求携带的 access token。
type ITokenVerifier interface {
	Verify(raw string) (Claims, error)
}

// Session 是存储返回的一次性安全快照，密钥不进入业务请求上下文。
type Session struct {
	Subject, ID                      string
	HMACKey                          []byte
	IdleExpiresAt, AbsoluteExpiresAt time.Time
}

// ISessionResolver 查找会话并验证凭证摘要、用户存在性及有效期。
type ISessionResolver interface {
	Resolve(ctx context.Context, id string, digest [32]byte) (Session, error)
}

// Admission 携带原子准入所需的请求事实。
type Admission struct {
	Claims     Claims
	Credential Credential
	Proof      Proof
}

// IAdmissionStore 在同一操作内完成最终会话检查、时钟检查和 nonce 占用。
type IAdmissionStore interface {
	Admit(ctx context.Context, admission Admission) error
	Touch(ctx context.Context, id string, at time.Time) error
}
