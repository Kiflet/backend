package web

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/tracing"
)

func principal(r *http.Request) *identity.Principal {
	return identity.PrincipalFrom(r.Context())
}

// withPrincipal is the request of someone who has signed in. From here on it
// sees their company's rows and no others, whatever its queries ask for; the
// platform's own people work across companies.
func withPrincipal(r *http.Request, p *identity.Principal) *http.Request {
	ctx := identity.WithPrincipal(r.Context(), p)
	if !p.IsPlatformAdmin() {
		ctx = database.ForCompany(ctx, p.TenantID)
	}
	return r.WithContext(ctx)
}

// everyCompany starts each request without a company, which nobody knows until
// it is authenticated (withPrincipal, requireAPIKey). A public page's stays so:
// it finds a load by its number or its link.
func (s *Server) everyCompany(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(database.ForEveryCompany(r.Context())))
	})
}

func remoteIP(r *http.Request) string { return clientInfo(r).IP }

func clientInfo(r *http.Request) identity.ClientInfo { return identity.ClientFrom(r.Context()) }

func actor(r *http.Request) identity.Actor {
	return principal(r).Actor(identity.SourceDashboard, remoteIP(r), r.UserAgent())
}

// client notes where a request came from (identity.ClientFrom). Forwarding headers are believed
// only when the deployment says a proxy sets them; otherwise anyone could
// claim any address and walk around the rate limits. Even then, only the
// last X-Forwarded-For entry: X-Real-IP is one the client can send too, and
// proxies such as Caddy pass it through.
func (s *Server) client(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			ip = r.RemoteAddr
		}
		if xff := r.Header.Values("X-Forwarded-For"); s.cfg.HTTP.TrustProxy && len(xff) > 0 {
			// The proxy appends the address it saw, to the last header;
			// earlier entries are whatever the client chose to send.
			parts := strings.Split(xff[len(xff)-1], ",")
			if last := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(last) != nil {
				ip = last
			}
		}
		from := identity.ClientInfo{IP: ip, UserAgent: r.UserAgent()}
		next.ServeHTTP(w, r.WithContext(identity.WithClient(r.Context(), from)))
	})
}

func ipKey(r *http.Request) (string, error) { return remoteIP(r), nil }

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				s.log.ErrorContext(r.Context(), "handler panic", slog.String("panic", fmt.Sprint(v)),
					slog.String("stack", string(debug.Stack())), slog.String("path", apihttp.LogPath(r)))
				http.Error(w, "Something went wrong on our side.", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// logRequests logs each request and counts it for /metrics.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		// A WebSocket stays open as long as its page: it is counted in
		// kiflet_websocket_connections instead.
		counted := r.Header.Get("Upgrade") == ""
		quiet := strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/healthz" || r.URL.Path == "/readyz"
		if counted {
			metrics.HTTPInFlight.Inc()
			defer metrics.HTTPInFlight.Dec()
		}
		served := false
		if counted && !quiet && r.URL.Path != "/metrics" {
			traced, span := tracing.Request(r)
			r = traced
			defer func() {
				status := answerOf(ww)
				if !served {
					status = http.StatusInternalServerError // a panic, which recoverer answers
				}
				tracing.Answered(span, r.Method, routeOf(r), status)
			}()
		}
		next.ServeHTTP(ww, r)
		served = true
		if counted {
			observeRequest(r, answerOf(ww), time.Since(start))
		}
		level := slog.LevelInfo
		if quiet && ww.Status() < 400 {
			level = slog.LevelDebug
		}
		if ww.Status() >= 500 {
			level = slog.LevelError
		}
		s.log.LogAttrs(r.Context(), level, "request", slog.String("method", r.Method), slog.String("path", apihttp.LogPath(r)),
			slog.Int("status", ww.Status()), slog.Int("bytes", ww.BytesWritten()),
			slog.Duration("duration", time.Since(start)), slog.String("ip", remoteIP(r)))
	})
}

// answerOf is the status a request was answered with.
func answerOf(ww chimw.WrapResponseWriter) int {
	return cmp.Or(ww.Status(), http.StatusOK)
}

// routeOf is a request's route pattern, such as /app/shipments/{id}, once it
// has been routed.
func routeOf(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		if p := rc.RoutePattern(); p != "" {
			return p
		}
	}
	return "unmatched"
}

// observeRequest counts a request under its route, so that IDs in paths don't
// each become a series.
func observeRequest(r *http.Request, status int, took time.Duration) {
	route := routeOf(r)
	metrics.HTTPRequests.WithLabelValues(route, r.Method, strconv.Itoa(status)).Inc()
	metrics.HTTPDuration.WithLabelValues(route, r.Method).Observe(took.Seconds())
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	csp := strings.Join([]string{
		"default-src 'self'",
		"script-src 'self'",
		"style-src 'self' 'unsafe-inline'",
		"img-src 'self' data: blob: https:",
		"connect-src 'self'",
		"font-src 'self'",
		"worker-src 'self'",
		"manifest-src 'self'",
		"frame-ancestors 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"object-src 'none'",
	}, "; ")
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "geolocation=(self), camera=(self), microphone=(), payment=()")
		if s.cfg.SecureCookies() {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

// sameOrigin is the WebSocket origin check: a page on another site must not
// be able to open a live feed with the visitor's cookie.
func (s *Server) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

// maxUploadBytes bounds a request body after decompression. A sync carrying
// a few deliveries with photos is well under this.
const maxUploadBytes = 32 << 20

// decompressBody accepts gzip-compressed request bodies, which the driver app
// uses to keep syncs small on slow networks.
func (s *Server) decompressBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
		if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				writeJSONError(w, r, http.StatusBadRequest, "validation_error", "The request body is not valid gzip.")
				return
			}
			defer gz.Close()
			// Bounded after decompression too, and refused past it rather
			// than cut short.
			r.Body = http.MaxBytesReader(w, gz, maxUploadBytes)
			r.Header.Del("Content-Encoding")
		}
		next.ServeHTTP(w, r)
	})
}

// requireDriver authenticates the driver app's bearer token.
func (s *Server) requireDriver(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "Sign in required.")
			return
		}
		p, err := s.sessions.Authenticate(r.Context(), token, identity.SessionAPI)
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		if !p.IsDriver() {
			s.apiError(w, r, errNotDriver)
			return
		}
		next.ServeHTTP(w, withPrincipal(r, p))
	})
}

// errNotDriver answers someone else's token.
var errNotDriver = apperror.Forbidden("Only drivers can use the driver app.")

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
		if s.cfg.DriverApp.Minimum.Below(r.Header.Get("X-App-Platform"), r.Header.Get("X-App-Version")) {
			s.apiError(w, r, errAppTooOld)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// asActor lets a signed-in driver's request use the API's conventions
// (idempotent), which go by who is acting.
func asActor(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ci := clientInfo(r)
		a := principal(r).Actor(identity.SourceApp, ci.IP, ci.UserAgent)
		next(w, r.WithContext(identity.WithActor(r.Context(), a)))
	}
}

func (s *Server) requireMetricsToken(next http.Handler) http.Handler {
	want := []byte("Bearer " + s.cfg.Monitoring.MetricsToken)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) tooManyRequests(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		msg := "Too many requests. Wait a minute and try again."
		if customerCall(r) {
			msg = text.T(customerLang(r), "error.slow_down_detail")
		}
		writeJSONError(w, r, http.StatusTooManyRequests, "rate_limited", msg)
		return
	}
	http.Error(w, "Too many requests. Wait a minute and try again.", http.StatusTooManyRequests)
}

// staticFiles serves what the driver app and the API's documentation load
// from /static, revalidated each time. The driver app's own files are
// driver.go's.
func (s *Server) staticFiles() http.Handler {
	files := http.FileServerFS(s.assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || strings.HasPrefix(r.URL.Path, "driver/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

// assetVersion fingerprints the static files: the version a release says it
// is.
func assetVersion(fsys fs.FS) string {
	h := sha256.New()
	_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err == nil {
			h.Write([]byte(p))
			h.Write(b)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:10]
}

// crossOrigin refuses a request a browser sends from another site that
// would change something (docs/audit-2026-11-19.md, A2): browsers say so
// with Sec-Fetch-Site or Origin, and http.CrossOriginProtection reads them.
// Exempt are only the requests that carry no ambient credential: those
// with an Authorization header (an API key or a driver's token, which a
// page on another site can't send by itself), and the providers' calls to
// /api/callbacks, checked by their secrets and signatures. Every request a
// cookie may authenticate, the API's included, is checked.
func crossOrigin(next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const msg = "This request came from another site."
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeJSONError(w, r, http.StatusForbidden, "cross_site", msg)
			return
		}
		http.Error(w, msg, http.StatusForbidden)
	}))
	checked := protection.Handler(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || strings.HasPrefix(r.URL.Path, "/api/callbacks/") {
			next.ServeHTTP(w, r)
			return
		}
		checked.ServeHTTP(w, r)
	})
}

// requestID gives every request an ID, which the log and an API error
// carry and every answer names in X-Request-Id. A caller's own
// X-Request-Id is kept when it is a short token (the web app's server
// passing its own along); anything else is replaced.
func requestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-Id")
		if !requestIDPattern.MatchString(id) {
			var b [16]byte
			_, _ = rand.Read(b[:])
			id = hex.EncodeToString(b[:])
		}
		w.Header().Set("X-Request-Id", id)
		ctx := logger.With(r.Context(), slog.String("request_id", id))
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, chimw.RequestIDKey, id)))
	})
}

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)
