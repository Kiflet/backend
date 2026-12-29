package http

import (
	"net/http"
	"time"
)

// CookieName is the cookie of the dashboard's session. Its value is the
// session's token, which no script can read.
const CookieName = "session"

// Cookies make it, and the one of a sign-up.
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

const (
	// signUpCookie holds the sign-up that waits for its code, on the pages for
	// signing up alone.
	signUpCookie = "signup"
	signUpPath   = "/signup"
	signUpLasts  = 60 * 60 // seconds, as the sign-up waits
)

// SignUp is the cookie that lets a browser finish the sign-up it started.
func (c Cookies) SignUp(token string) *http.Cookie {
	return &http.Cookie{ //nolint:gosec // G124: as above
		Name: signUpCookie, Value: token, Path: signUpPath, MaxAge: signUpLasts,
		HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteLaxMode,
	}
}

// SignUpEnded is the cookie that takes it away.
func (c Cookies) SignUpEnded() *http.Cookie {
	return &http.Cookie{ //nolint:gosec // G124: as above
		Name: signUpCookie, Path: signUpPath, MaxAge: -1,
		HttpOnly: true, Secure: c.Secure, SameSite: http.SameSiteLaxMode,
	}
}
