package secure

import (
	"net/http"
	"strings"
	"time"

	"platform-admin/pkg/uerror"
)

// Cookie fixes the path and attributes for both issuance and clearance.
type Cookie struct {
	Name, Path string
	Secure     bool
	SameSite   http.SameSite
}

func (c Cookie) wire(value string, maxAge int) *http.Cookie {
	return &http.Cookie{Name: c.Name, Value: value, Path: c.Path, Secure: c.Secure,
		HttpOnly: true, SameSite: c.SameSite, MaxAge: maxAge}
}

// Set issues a host-only cookie for no longer than the supplied remaining lifetime.
func (c Cookie) Set(w http.ResponseWriter, value string, ttl time.Duration) error {
	return SetCookies(w, ttl, CookieValuePair{Cookie: c, Value: value})
}

// CookieValuePair associates a credential only with its configured attributes.
type CookieValuePair struct {
	Cookie Cookie
	Value  string
}

// SetCookies validates the full batch before writing any Set-Cookie header.
func SetCookies(w http.ResponseWriter, ttl time.Duration, pairs ...CookieValuePair) error {
	cookies := make([]*http.Cookie, 0, len(pairs))
	for _, pair := range pairs {
		cookie, err := pair.Cookie.prepare(pair.Value, ttl)
		if err != nil {
			return err
		}
		cookies = append(cookies, cookie)
	}
	for _, cookie := range cookies {
		http.SetCookie(w, cookie)
	}
	return nil
}

func (c Cookie) prepare(value string, ttl time.Duration) (*http.Cookie, error) {
	switch {
	case strings.HasPrefix(c.Name, "__Host-") && (!c.Secure || c.Path != "/"),
		strings.HasPrefix(c.Name, "__Secure-") && !c.Secure,
		!strings.HasPrefix(c.Path, "/"), value == "", ttl < time.Second:
		return nil, uerror.New(uerror.INTERNAL_FAILURE_CODE, "invalid credential cookie")
	}
	cookie := c.wire(value, int(ttl/time.Second))
	if err := cookie.Valid(); err != nil {
		return nil, uerror.Errorf(uerror.INTERNAL_FAILURE_CODE, "校验凭证 Cookie：%w", err)
	}
	return cookie, nil
}

// Clear expires the same host-only cookie rather than creating a cookie at a broader path.
func (c Cookie) Clear(w http.ResponseWriter) {
	cookie := c.wire("", -1)
	cookie.Expires = time.Unix(0, 0).UTC()
	http.SetCookie(w, cookie)
}

// CookieValue requires one cookie of the exact name even across multiple Cookie fields.
func CookieValue(r *http.Request, name string) (string, bool) {
	var raw string
	found := false
	for _, line := range r.Header.Values("Cookie") {
		for part := range strings.SplitSeq(line, ";") {
			part = strings.TrimSpace(part)
			key, value, hasValue := strings.Cut(part, "=")
			if strings.TrimSpace(key) != name {
				continue
			}
			if found {
				return "", false
			}
			found = true
			if hasValue {
				raw = value
			}
		}
	}
	return raw, found
}
