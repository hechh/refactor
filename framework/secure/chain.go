package secure

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
	"platform-admin/framework/middleware"

	"platform-admin/pkg/uerror"
)

// ChainConfig 注入安全依赖和协议失败的响应适配器。
type ChainConfig struct {
	Tokens                        ITokenVerifier
	Sessions                      ISessionResolver
	Admission                     IAdmissionStore
	SessionCookie, RefreshCookie  Cookie
	Origin, CSRFHeader, CSRFValue string
	ErrorMapper                   handler.ErrorMapper
	Responder                     handler.Responder
	MaxBodyBytes                  int64
	Now                           func() time.Time
	Logger                        *slog.Logger
}

// SessionOnly 验证同源凭证请求；不使用 Bearer、nonce 或空闲续期。
func SessionOnly(cfg ChainConfig) (gin.HandlerFunc, error) {
	if !cfg.validSession() || cfg.Origin == "" || cfg.CSRFHeader == "" || cfg.CSRFValue == "" {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "missing SessionOnly dependencies")
	}
	return func(c *gin.Context) {
		if err := verifyOrigin(c.Request, cfg); err != nil {
			cfg.reject(c, err)
			return
		}
		session, _, err := cfg.resolve(c)
		if err != nil {
			cfg.reject(c, err)
			return
		}
		c.Set(_IDENTITY_KEY, Identity{Subject: session.Subject, SessionID: session.ID})
	}, nil
}

// Protected 完成所有协议校验和最终存储准入后才交给后续处理。
func Protected(cfg ChainConfig) (gin.HandlerFunc, error) {
	if !cfg.validSession() || cfg.Tokens == nil || cfg.Admission == nil {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "missing Protected dependencies")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	return func(c *gin.Context) {
		identity, err := cfg.admit(c)
		if err != nil {
			cfg.reject(c, err)
			return
		}
		c.Set(_IDENTITY_KEY, identity)
		c.Set(_ADMITTED_KEY, true)
		c.Next()
		if handler.Succeeded(c) {
			if err := cfg.Admission.Touch(c.Request.Context(), identity.SessionID, cfg.Now()); err != nil {
				cfg.Logger.WarnContext(c.Request.Context(), "会话未续期", "route", c.FullPath(),
					"request_id", middleware.ID(c), "trace_id", middleware.TraceID(c))
			}
		}
	}, nil
}

func (cfg ChainConfig) validSession() bool {
	return cfg.Sessions != nil && cfg.SessionCookie.Name != "" && cfg.ErrorMapper != nil && cfg.Responder != nil
}

func (cfg ChainConfig) admit(c *gin.Context) (Identity, error) {
	raw, err := Bearer(c.Request)
	if err != nil {
		return Identity{}, err
	}
	claims, err := cfg.Tokens.Verify(raw)
	if err != nil {
		return Identity{}, err
	}
	session, credential, err := cfg.resolve(c)
	if err != nil {
		return Identity{}, err
	}
	if session.ID != claims.SessionID || session.Subject != claims.Subject {
		return Identity{}, ErrSessionInvalid
	}
	proof, err := VerifySignature(c, session.HMACKey, raw, cfg.MaxBodyBytes)
	if err != nil {
		return Identity{}, err
	}
	if err := cfg.Admission.Admit(c.Request.Context(), Admission{Claims: claims, Credential: credential, Proof: proof}); err != nil {
		return Identity{}, err
	}
	return Identity{Subject: session.Subject, SessionID: session.ID}, nil
}

func (cfg ChainConfig) resolve(c *gin.Context) (Session, Credential, error) {
	credential, err := SessionCredential(c.Request, cfg.SessionCookie.Name)
	if err != nil {
		return Session{}, Credential{}, err
	}
	session, err := cfg.Sessions.Resolve(c.Request.Context(), credential.ID, credential.Digest)
	if err == nil && (session.ID != credential.ID || session.Subject == "") {
		err = ErrSessionInvalid
	}
	return session, credential, err
}

// ShouldClearSessionCookies 要求已确认会话失效；无关凭证不匹配或存储异常不触发清理。
func ShouldClearSessionCookies(err error) bool {
	return errors.Is(err, ErrSessionExpired) || errors.Is(err, ErrSessionTerminated)
}

func (cfg ChainConfig) reject(c *gin.Context, err error) {
	if ShouldClearSessionCookies(err) {
		cfg.SessionCookie.Clear(c.Writer)
		if cfg.RefreshCookie.Name != "" {
			cfg.RefreshCookie.Clear(c.Writer)
		}
	}
	handler.Reject(c, cfg.ErrorMapper, cfg.Responder, err)
}

func verifyOrigin(r *http.Request, cfg ChainConfig) error {
	origin, ok := singleHeader(r, "Origin")
	if !ok || origin == "null" || origin != cfg.Origin {
		return ErrOrigin
	}
	marker, ok := singleHeader(r, cfg.CSRFHeader)
	if !ok || marker != cfg.CSRFValue || r.Method != http.MethodPost {
		return ErrCSRFHeader
	}
	return nil
}
