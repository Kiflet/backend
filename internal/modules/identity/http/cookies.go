package http

import (
	"net/http"
	"time"
)

// CookieName is the cookie of the dashboard's session. Its value is the
// session's token, which no script can read.
const CookieName = "session"

// Cookies make it.
type Cookies struct {
	// Secure sends it over HTTPS only.
	Secure bool
}

// For is the cookie that keeps a browser signed in until a time, or with the
// zero time until it closes.
func (c Cookies) For(token string, until time.Time) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // G124: without HTTPS only where the site has none, in development
		Name: CookieName, Value: token, Path: "/", Expires: until,
		HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteLaxMode,
	}
}

// Ended is the cookie that takes it away.
func (c Cookies) Ended() *http.Cookie {
	return &http.Cookie{ //nolint:gosec // G124: as above
		Name: CookieName, Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteLaxMode,
	}
}
