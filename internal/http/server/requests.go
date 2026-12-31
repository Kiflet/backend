package server

import (
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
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
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/tracing"
)

// What goes before every request, in the order Handler has it.

// client notes where a request came from (identity.ClientFrom).
func (s *Server) client(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		from := identity.ClientInfo{IP: addressOf(r, s.Config.HTTP.TrustProxy), UserAgent: r.UserAgent()}
		next.ServeHTTP(w, r.WithContext(identity.WithClient(r.Context(), from)))
	})
}

// addressOf is the address a request came from. Forwarding headers are believed
// only when the deployment says a proxy sets them; otherwise anyone could
// claim any address and walk around the rate limits. Even then, only the
// last X-Forwarded-For entry: X-Real-IP is one the client can send too, and
// proxies such as Caddy pass it through.
func addressOf(r *http.Request, trustProxy bool) string {
	if forwarded := r.Header.Values("X-Forwarded-For"); trustProxy && len(forwarded) > 0 {
		// The proxy appends the address it saw, to the last header;
		// earlier entries are whatever the client chose to send.
		entries := strings.Split(forwarded[len(forwarded)-1], ",")
		if last := strings.TrimSpace(entries[len(entries)-1]); net.ParseIP(last) != nil {
			return last
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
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
			rand.Read(b[:])
			id = hex.EncodeToString(b[:])
		}
		w.Header().Set("X-Request-Id", id)
		ctx := logger.With(r.Context(), slog.String("request_id", id))
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, chimw.RequestIDKey, id)))
	})
}

var requestIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{8,64}$`)

// recoverer answers a request whose handler panicked, and logs where.
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer s.recovered(w, r)
		next.ServeHTTP(w, r)
	})
}

// recovered is deferred, to catch a panic.
func (s *Server) recovered(w http.ResponseWriter, r *http.Request) {
	switch v := recover(); v {
	case nil:
	case http.ErrAbortHandler:
		panic(v) // net/http's own way to cut an answer off
	default:
		s.Log.ErrorContext(r.Context(), "handler panic", slog.String("panic", fmt.Sprint(v)),
			slog.String("stack", string(debug.Stack())), slog.String("path", apihttp.LogPath(r)))
		http.Error(w, "Something went wrong on our side.", http.StatusInternalServerError)
	}
}

// logRequests logs each request, counts it for /metrics and traces it.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := s.Now()
		answer := chimw.NewWrapResponseWriter(w, r.ProtoMajor)
		// A WebSocket stays open as long as its page: it is counted in
		// kiflet_websocket_connections instead.
		counted := r.Header.Get("Upgrade") == ""
		quiet := strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/healthz" || r.URL.Path == "/readyz"
		if counted {
			metrics.HTTPInFlight.Inc()
			defer metrics.HTTPInFlight.Dec()
		}
		if counted && !quiet && r.URL.Path != "/metrics" {
			var ended func()
			r, ended = traced(r, answer)
			defer ended()
		}
		next.ServeHTTP(answer, r)
		took := s.Now().Sub(start)
		if counted {
			observeRequest(r, statusOf(answer), took)
		}
		s.Log.LogAttrs(r.Context(), levelOf(answer.Status(), quiet), "request",
			slog.String("method", r.Method), slog.String("path", apihttp.LogPath(r)),
			slog.Int("status", answer.Status()), slog.Int("bytes", answer.BytesWritten()),
			slog.Duration("duration", took), slog.String("ip", identity.ClientFrom(r.Context()).IP))
	})
}

// traced begins a request's span. ended, which is deferred, ends it with how it was
// answered; a panic, which recoverer answers, is a fault.
func traced(r *http.Request, answer chimw.WrapResponseWriter) (of *http.Request, ended func()) {
	of, span := tracing.Request(r)
	return of, func() {
		status := statusOf(answer)
		v := recover()
		if v != nil {
			status = http.StatusInternalServerError
		}
		tracing.Answered(span, of.Method, routeOf(of), status)
		if v != nil {
			panic(v)
		}
	}
}

// levelOf is how much a request matters in the log: one that failed is an error, and
// one that only checks on the server is hardly read.
func levelOf(status int, quiet bool) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case quiet && status < http.StatusBadRequest:
		return slog.LevelDebug
	}
	return slog.LevelInfo
}

// statusOf is the status a request was answered with.
func statusOf(answer chimw.WrapResponseWriter) int { return cmp.Or(answer.Status(), http.StatusOK) }

// routeOf is a request's route pattern, such as /api/v1/shipments/{ref}, once it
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

// contentPolicy is what a page of ours may load, and from where.
var contentPolicy = strings.Join([]string{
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

// securityHeaders sets what browsers are told of every answer.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "geolocation=(self), camera=(self), microphone=(), payment=()")
		if s.Config.SecureCookies() {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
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
			refuse(w, r, http.StatusForbidden, "cross_site", msg)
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

// sameOrigin is crossOrigin for the live socket: a page on another site must
// not be able to open one with the visitor's cookie.
func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

// maxUploadBytes bounds a request body after decompression. A sync carrying
// a few deliveries with photos is well under this.
const maxUploadBytes = 32 << 20

// decompressBody accepts gzip-compressed request bodies, which the driver app
// uses to keep syncs small on slow networks.
func decompressBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
		if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
			gz, err := gzip.NewReader(r.Body)
			if err != nil {
				refuse(w, r, http.StatusBadRequest, "validation_error", "The request body is not valid gzip.")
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
