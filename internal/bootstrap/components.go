package bootstrap

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"platform-admin/framework/handler"
	"platform-admin/framework/secure"
	"platform-admin/internal/auth"
	"platform-admin/internal/config"
)

type authComponents struct {
	module *auth.Module
	router handler.Config
}

func assembleAuth(cfg *config.Config, logger *slog.Logger) (authComponents, error) {
	s := cfg.Security
	jwt, err := secure.NewAccessTokens(secure.TokenConfig{Issuer: s.JWT.Issuer, Audience: s.JWT.Audience, KeyID: s.JWT.KeyID, Key: s.JWT.Key,
		AccessTTL: s.JWT.AccessTTL, Leeway: s.JWT.Leeway})
	if err != nil {
		return authComponents{}, err
	}
	store := auth.NewMemoryStore(auth.StoreConfig{IdleTTL: s.Session.IdleTTL, WindowPast: s.HMAC.WindowPast, WindowFuture: s.HMAC.WindowFuture, NonceTTL: s.HMAC.NonceTTL})
	username, err := limiter(cfg.RateLimit.Login.PerUsername)
	if err != nil {
		return authComponents{}, err
	}
	svc, err := auth.NewService(store, jwt, auth.ServiceConfig{RegistrationEnabled: cfg.Auth.RegistrationEnabled, UsernamePattern: cfg.Auth.UsernamePattern,
		PasswordMin: cfg.Auth.PasswordMinLength, PasswordMax: cfg.Auth.PasswordMaxBytes, BcryptCost: cfg.Auth.BcryptCost, DisplayNameMax: cfg.Auth.DisplayNameMaxLength,
		IdleTTL: s.Session.IdleTTL, AbsoluteTTL: s.Session.AbsoluteTTL, RefreshTTL: s.Refresh.TTL, UsernameLimit: username})
	if err != nil {
		return authComponents{}, err
	}
	session := secure.Cookie{Name: s.Session.CookieName, Path: "/", Secure: s.Cookies.Secure, SameSite: sameSite(s.Cookies.SessionSameSite)}
	refresh := secure.Cookie{Name: s.Refresh.CookieName, Path: s.Refresh.CookiePath, Secure: s.Cookies.Secure, SameSite: sameSite(s.Cookies.RefreshSameSite)}
	cfgChain := secure.ChainConfig{Tokens: jwt, Sessions: store, Admission: store, SessionCookie: session, RefreshCookie: refresh,
		Origin: cfg.Server.PublicOrigin, CSRFHeader: s.CSRF.RequestHeader, CSRFValue: s.CSRF.RequestHeaderValue, Logger: logger,
		MaxBodyBytes: cfg.Server.MaxBodyBytes, ErrorMapper: mapError, Responder: respondError}
	sessionStage, err := secure.SessionOnly(cfgChain)
	if err != nil {
		return authComponents{}, err
	}
	protectedStage, err := secure.Protected(cfgChain)
	if err != nil {
		return authComponents{}, err
	}
	public, err := publicStages(cfg)
	if err != nil {
		return authComponents{}, err
	}
	return authComponents{module: auth.NewModule(svc, session, refresh), router: handler.Config{Public: public,
		SessionOnly: []gin.HandlerFunc{sessionStage}, Protected: []gin.HandlerFunc{protectedStage}, SessionGate: secure.SessionAdmitted,
		ProtectedGate: secure.Admitted, MaxBodyBytes: cfg.Server.MaxBodyBytes, ErrorMapper: mapError, Responder: respondError}}, nil
}

func sameSite(raw string) http.SameSite {
	if raw == "Strict" {
		return http.SameSiteStrictMode
	}
	return http.SameSiteLaxMode
}
