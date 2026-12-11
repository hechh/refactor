package secure

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/google/uuid"
)

// Credential holds an opaque session reference and the digest of its verified wire secret.
type Credential struct {
	ID     string
	Digest [32]byte
}

// Bearer requires a single Authorization field and never falls back to cookies.
func Bearer(r *http.Request) (string, error) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 || strings.Contains(values[0], ",") {
		return "", ErrAccessRequired
	}
	scheme, value, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", ErrAccessRequired
	}
	if value == "" || len(value) > _MAX_ACCESS_BYTES || strings.ContainsAny(value, " \r\n\t") {
		return "", ErrAccessInvalid
	}
	return value, nil
}

// SessionCredential validates the session cookie before making any store calls.
func SessionCredential(r *http.Request, name string) (Credential, error) {
	value, ok := CookieValue(r, name)
	if !ok {
		return Credential{}, ErrSessionRequired
	}
	id, secret, found := strings.Cut(value, ".")
	uid, err := uuid.Parse(id)
	decoded, valid := DecodeSecret(secret)
	if !found || err != nil || uid.String() != id || !valid {
		return Credential{}, ErrSessionInvalid
	}
	return Credential{ID: id, Digest: sha256.Sum256(decoded)}, nil
}

// DecodeSecret accepts only a canonical unpadded Base64URL encoding of 32 random bytes.
func DecodeSecret(value string) ([]byte, bool) {
	if len(value) != base64.RawURLEncoding.EncodedLen(32) {
		return nil, false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(value)
	return decoded, err == nil && len(decoded) == 32
}
