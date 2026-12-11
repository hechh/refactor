package secure

import (
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"platform-admin/pkg/uerror"
)

const _MAX_ACCESS_BYTES = 4096

// TokenConfig holds the single access-token signing key and its validation policy.
type TokenConfig struct {
	Issuer, Audience, KeyID, Key string
	AccessTTL, Leeway            time.Duration
	Now                          func() time.Time
}

// AccessTokens issues and validates only HS256 access tokens.
type AccessTokens struct {
	cfg TokenConfig
	key []byte
}

type accessPayload struct {
	jwt.RegisteredClaims
	SessionID string `json:"sid"`
	Type      string `json:"typ"`
}

// NewAccessTokens rejects incomplete signing configuration before serving traffic.
func NewAccessTokens(cfg TokenConfig) (*AccessTokens, error) {
	if len(cfg.Key) < 32 || cfg.Issuer == "" || cfg.Audience == "" || cfg.KeyID == "" ||
		cfg.AccessTTL < time.Second || cfg.Leeway < 0 || cfg.Leeway > 30*time.Second {
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid access token configuration")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	key := []byte(cfg.Key)
	cfg.Key = ""
	return &AccessTokens{cfg: cfg, key: key}, nil
}

// Issue returns the signed token and the exact expiry carried in its payload.
func (a *AccessTokens) Issue(subject, sid string) (string, time.Time, error) {
	if strings.TrimSpace(subject) == "" || strings.TrimSpace(sid) == "" {
		return "", time.Time{}, ErrAccessInvalid
	}
	// 同一会话在同一秒内刷新时，签发标识仍应不同。
	issuanceID, err := uuid.NewRandom()
	if err != nil {
		return "", time.Time{}, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "生成令牌签发标识：%w", err)
	}
	now := a.cfg.Now().UTC()
	exp := jwt.NewNumericDate(now.Add(a.cfg.AccessTTL))
	claims := accessPayload{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    a.cfg.Issuer,
			Subject:   subject,
			Audience:  jwt.ClaimStrings{a.cfg.Audience},
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: exp,
			ID:        issuanceID.String(),
		},
		SessionID: sid,
		Type:      "access",
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	token.Header["kid"] = a.cfg.KeyID
	raw, err := token.SignedString(a.key)
	if err != nil {
		return "", time.Time{}, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "签发 access 令牌：%w", err)
	}
	if len(raw) > _MAX_ACCESS_BYTES {
		return "", time.Time{}, ErrAccessInvalid
	}
	return raw, exp.Time, nil
}

// Verify authenticates the payload before distinguishing invalid, expired and valid tokens.
func (a *AccessTokens) Verify(raw string) (Claims, error) {
	if len(raw) == 0 || len(raw) > _MAX_ACCESS_BYTES {
		return Claims{}, ErrAccessInvalid
	}
	var payload accessPayload
	parser := jwt.NewParser(jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithoutClaimsValidation(), jwt.WithStrictDecoding())
	parsed, err := parser.ParseWithClaims(raw, &payload, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodHS256 || token.Header["kid"] != a.cfg.KeyID {
			return nil, ErrAccessInvalid
		}
		return a.key, nil
	})
	if err != nil || parsed == nil || !parsed.Valid || payload.Type != "access" || payload.Issuer != a.cfg.Issuer ||
		len(payload.Audience) != 1 || payload.Audience[0] != a.cfg.Audience || strings.TrimSpace(payload.Subject) == "" ||
		strings.TrimSpace(payload.SessionID) == "" || payload.IssuedAt == nil || payload.ExpiresAt == nil ||
		!payload.ExpiresAt.After(payload.IssuedAt.Time) || payload.ExpiresAt.Sub(payload.IssuedAt.Time) > a.cfg.AccessTTL {
		return Claims{}, ErrAccessInvalid
	}
	now := a.cfg.Now().UTC()
	if payload.IssuedAt.After(now.Add(a.cfg.Leeway)) || payload.NotBefore != nil && payload.NotBefore.After(now.Add(a.cfg.Leeway)) {
		return Claims{}, ErrAccessInvalid
	}
	deadline := payload.ExpiresAt.Add(a.cfg.Leeway)
	if !now.Before(deadline) {
		return Claims{}, ErrAccessExpired
	}
	return Claims{Subject: payload.Subject, SessionID: payload.SessionID, ExpiresAt: payload.ExpiresAt.Time, ValidUntil: deadline}, nil
}
