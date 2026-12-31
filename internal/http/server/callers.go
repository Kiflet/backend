package server

import (
	"net/http"
	"strings"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// Who is asking, and whether they may (docs/architecture.md, section 11, "Who may call what").

// everyCompany starts each request without a company, which nobody knows until
// it is authenticated (signedIn, requireAPIKey). A public page's stays so:
// it finds a load by its number or its link.
func everyCompany(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(database.ForEveryCompany(r.Context())))
	})
}

// signedIn is the request of someone who has signed in, from the dashboard or the
// driver app. From here on it sees their company's rows and no others, whatever its
// queries ask for; the platform's own people work across companies.
func signedIn(r *http.Request, p *identity.Principal, source string) *http.Request {
	from := identity.ClientFrom(r.Context())
	ctx := identity.WithPrincipal(r.Context(), p)
	ctx = identity.WithActor(ctx, p.Actor(source, from.IP, from.UserAgent))
	if !p.IsPlatformAdmin() {
		ctx = database.ForCompany(ctx, p.TenantID)
	}
	return r.WithContext(ctx)
}

// principal is who signed in to make the request.
func principal(r *http.Request) *identity.Principal { return identity.PrincipalFrom(r.Context()) }

// fail answers with err as the API does.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	apihttp.NewErrors(s.Log).Write(w, r, text.English, err)
}

// appOnly keeps an operation tagged app for Kiflet/web: a request with an
// Authorization header, an API key or a driver's token, is refused, so that no
// integration comes to rely on what changes with the web app.
func appOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			refuse(w, r, http.StatusForbidden, "forbidden",
				"This operation is for Kiflet's own pages. The ones for API keys are in the API's documentation.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// hasEnded says whether a session was refused because it isn't good any more, and not
// because it couldn't be read.
func hasEnded(refusal error) bool {
	why, known := apperror.As(refusal)
	return known && why != nil
}

// requireSession lets in someone signed in to the dashboard.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(identityhttp.CookieName)
		if err != nil {
			refuse(w, r, http.StatusUnauthorized, "unauthorized", "Sign in required.")
			return
		}
		p, err := s.Sessions.Authenticate(r.Context(), c.Value, identity.SessionWeb)
		if err != nil {
			if hasEnded(err) {
				http.SetCookie(w, s.Cookies.Ended())
			}
			s.fail(w, r, err)
			return
		}
		next.ServeHTTP(w, signedIn(r, p, identity.SourceDashboard))
	})
}

// maybeSession is requireSession for signing out, which someone whose session
// has already ended may ask for too. When it can't tell, the request fails
// and the cookie stays, to try again.
func (s *Server) maybeSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(identityhttp.CookieName); err == nil {
			p, err := s.Sessions.Authenticate(r.Context(), c.Value, identity.SessionWeb)
			if err == nil {
				r = signedIn(r, p, identity.SourceDashboard)
			} else if !hasEnded(err) {
				s.fail(w, r, err)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// requireOwnPassword refuses someone who signed in with a password they
// were given until they have chosen their own.
func requireOwnPassword(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal(r).MustChangeCredential {
			refuse(w, r, http.StatusForbidden, "password_change_required", "Choose your own password first.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireCompany refuses Kiflet's operator, who works for no company.
func requireCompany(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal(r).IsPlatformAdmin() {
			refuse(w, r, http.StatusForbidden, "forbidden", "This is for a company's own staff.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireRole lets in someone whose role allows it.
func (s *Server) requireRole(allowed func(*identity.Principal) bool) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowed(principal(r)) {
				s.fail(w, r, identity.ErrNotAllowed)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// requireAPIKey lets in a company's own system, with its API key.
func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		a, err := s.Keys.Authenticate(r.Context(), strings.TrimSpace(key), identity.ClientFrom(r.Context()))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(database.ForCompany(identity.WithActor(r.Context(), a), a.TenantID)))
	})
}

// requireCaller lets in a company's own system with its API key, or someone
// signed in to the dashboard. A request with an Authorization header is known
// by it alone. perKey limits a key's requests.
func (s *Server) requireCaller(perKey middleware) middleware {
	small := bodyOf(apihttp.MaxBody)
	return func(next http.Handler) http.Handler {
		system := perKey(s.requireAPIKey(small(next)))
		person := s.requireSession(requireOwnPassword(requireCompany(small(next))))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie(identityhttp.CookieName); err == nil && r.Header.Get("Authorization") == "" {
				person.ServeHTTP(w, r)
				return
			}
			system.ServeHTTP(w, r)
		})
	}
}

// errNotDriver answers someone else's token.
var errNotDriver = apperror.Forbidden("Only drivers can use the driver app.")

// requireDriver lets in a driver, with the token their app signed in for.
func (s *Server) requireDriver(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearer(r)
		if !ok {
			refuse(w, r, http.StatusUnauthorized, "unauthorized", "Sign in required.")
			return
		}
		p, err := s.Sessions.Authenticate(r.Context(), token, identity.SessionAPI)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if !p.IsDriver() {
			s.fail(w, r, errNotDriver)
			return
		}
		next.ServeHTTP(w, signedIn(r, p, identity.SourceApp))
	})
}

// bearer is the token a request carries, if it has one.
func bearer(r *http.Request) (string, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token, ok && token != ""
}

// errAppTooOld answers an app below the minimum version: it keeps everything
// it holds and asks the driver to update.
var errAppTooOld = &apperror.Error{
	Kind:    apperror.KindUpgrade,
	Message: "This version of Kiflet is too old. Update the app to go on; nothing on this phone is lost.",
}

// requireAppVersion refuses a driver app older than the server takes
// (DRIVER_APP_MINIMUM). Signing out and the configuration, which says what
// the minimum is, are open to any.
func (s *Server) requireAppVersion(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Config.DriverApp.Minimum.Below(r.Header.Get("X-App-Platform"), r.Header.Get("X-App-Version")) {
			s.fail(w, r, errAppTooOld)
			return
		}
		next.ServeHTTP(w, r)
	})
}
