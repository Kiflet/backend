package web

import (
	"net/http"
	"time"

	"github.com/kiflet/backend/internal/modules/customer"
)

// signupCookie holds the sign-up waiting for its SMS code, so only the
// browser that filled in the form can finish it.
const signupCookie = "signup"

func (s *Server) signupToken(r *http.Request) string {
	if c, err := r.Cookie(signupCookie); err == nil {
		return c.Value
	}
	return ""
}

func (s *Server) setSignupCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: signupCookie, Value: token, Path: "/signup", MaxAge: 3600,
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSignupCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: signupCookie, Path: "/signup", MaxAge: -1,
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
	})
}

// lookupCookie proves that the visitor holds a phone, on the tracking pages
// only: this app's and, as they move, Kiflet/web's.
const lookupCookie = "lookup"

func (s *Server) setLookupCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: lookupCookie, Value: token, Path: "/track", MaxAge: int(customer.LookupTTL / time.Second),
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
	})
}

// lookupPhone is the phone the visitor has proved they hold, if any.
func (s *Server) lookupPhone(r *http.Request) (string, bool) {
	c, err := r.Cookie(lookupCookie)
	if err != nil {
		return "", false
	}
	return s.svc.Customers.Phone(c.Value)
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, persistent time.Time) {
	c := &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/",
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
	}
	if !persistent.IsZero() {
		c.Expires = persistent
	}
	http.SetCookie(w, c)
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode,
	})
}
