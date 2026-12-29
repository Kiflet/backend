package web

import (
	"net/http"
	"time"

	"github.com/kiflet/backend/internal/modules/customer"
)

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
