package web

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/tracing"
)

// A client may send any forwarding header it likes. Behind a proxy, only
// the address the proxy added counts; without one, none do.
func TestClientIPBelievesOnlyTheProxy(t *testing.T) {
	for _, c := range []struct {
		name    string
		proxy   bool
		headers [][2]string
		want    string
	}{
		{"no proxy", false, [][2]string{{"X-Forwarded-For", "198.51.100.7"}, {"X-Real-IP", "203.0.113.9"}}, "192.0.2.1"},
		{"the proxy's entry", true, [][2]string{{"X-Forwarded-For", "203.0.113.9, 198.51.100.7"}}, "198.51.100.7"},
		{"a header of the client's before the proxy's", true, [][2]string{{"X-Forwarded-For", "203.0.113.9"}, {"X-Forwarded-For", "198.51.100.7"}}, "198.51.100.7"},
		// Caddy passes a client's X-Real-IP through untouched.
		{"X-Real-IP", true, [][2]string{{"X-Real-IP", "203.0.113.9"}, {"X-Forwarded-For", "198.51.100.7"}}, "198.51.100.7"},
		{"X-Real-IP alone", true, [][2]string{{"X-Real-IP", "203.0.113.9"}}, "192.0.2.1"},
		{"not an address", true, [][2]string{{"X-Forwarded-For", "198.51.100.7, unknown"}}, "192.0.2.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{cfg: &config.Config{HTTP: config.HTTP{TrustProxy: c.proxy}}}
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.RemoteAddr = "192.0.2.1:51234"
			for _, h := range c.headers {
				req.Header.Add(h[0], h[1])
			}
			var got string
			s.clientIP(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got = remoteIP(r)
			})).ServeHTTP(httptest.NewRecorder(), req)
			if got != c.want {
				t.Errorf("client IP %q, want %q", got, c.want)
			}
		})
	}
}

// A link that works for whoever holds it isn't in the log: with one from
// the log, anyone who reads it could reset a password. Other paths are, as
// they were asked for.
func TestLinksStayOutOfTheLog(t *testing.T) {
	var log bytes.Buffer
	s := &Server{cfg: &config.Config{}, log: logger.New(logger.Options{Output: &log, TraceID: tracing.ID})}
	h := chi.NewRouter()
	h.Use(s.logRequests, s.recoverer)
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	h.Group(func(r chi.Router) {
		r.Get("/track/{number}", ok)
		r.Get("/reset/{token}", ok)
		r.Get("/c/{token}/media/{n}", func(http.ResponseWriter, *http.Request) { panic("no such file") })
	})
	for path, want := range map[string]string{
		"/track/ET-20261225-7K3M9QX2PA":     "/track/ET-20261225-7K3M9QX2PA",
		"/reset/s3cret-t0ken":               "/reset/{token}",
		"/reset/s3cret%2Ft0ken":             "/reset/{token}",
		"/c/s3cret-t0ken/media/1?lang=am":   "/c/{token}/media/{n}",
		"/nowhere/ET-20261225-7K3M9QX2PA/2": "/nowhere/ET-20261225-7K3M9QX2PA/2",
	} {
		log.Reset()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
		if got := log.String(); !strings.Contains(got, `"path":"`+want+`"`) || strings.Contains(got, "s3cret") {
			t.Errorf("%s is logged as %s, want the path %s", path, got, want)
		}
	}
}

// A request's span is named by its route, and the log has its trace to look it
// up by. One that panics has failed. The checks that a machine is well, and
// the files every page loads, aren't traced.
func TestRequestsAreTraced(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	defer otel.SetTracerProvider(noop.NewTracerProvider())
	var log bytes.Buffer
	s := &Server{cfg: &config.Config{}, log: logger.New(logger.Options{Output: &log, TraceID: tracing.ID})}
	h := chi.NewRouter()
	h.Use(s.recoverer, s.logRequests) // as routes() has them
	ok := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }
	for _, path := range []string{"/track/{number}", "/healthz", "/readyz", "/metrics", "/static/openapi.json", "/ws"} {
		h.Get(path, ok)
	}
	h.Get("/c/{token}/media/{n}", func(http.ResponseWriter, *http.Request) { panic("no such file") })
	for path, want := range map[string]string{
		"/track/ET-20261225-7K3M9QX2PA": "GET /track/{number}",
		"/c/s3cret-t0ken/media/1":       "GET /c/{token}/media/{n}",
		"/nowhere/s3cret-t0ken":         "GET unmatched",
		"/healthz":                      "",
		"/readyz":                       "",
		"/metrics":                      "",
		"/static/openapi.json":          "",
		"/ws":                           "",
	} {
		log.Reset()
		spans.Reset()
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if path == "/ws" {
			r.Header.Set("Upgrade", "websocket")
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
		ended := spans.Ended()
		if want == "" {
			if len(ended) != 0 {
				t.Errorf("%s has the span %q, want none", path, ended[0].Name())
			}
			continue
		}
		if len(ended) != 1 || ended[0].Name() != want {
			t.Errorf("%s: spans %v, want one, %q", path, ended, want)
			continue
		}
		failed := strings.HasPrefix(path, "/c/")
		if got := ended[0].Status().Code == codes.Error; got != failed {
			t.Errorf("%s: failed is %v, want %v", path, got, failed)
		}
		// A panic is logged by recoverer, without the request's line.
		if id := ended[0].SpanContext().TraceID().String(); !failed && !strings.Contains(log.String(), `"trace_id":"`+id+`"`) {
			t.Errorf("%s: the log doesn't have the trace %s: %s", path, id, log.String())
		}
	}
}

// A request a browser sends from another site is refused, the API's
// included, unless it carries no ambient credential: an Authorization
// header, or a provider's call to /api/callbacks (audit A2).
func TestCrossOrigin(t *testing.T) {
	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	h := crossOrigin(ok)
	for _, c := range []struct {
		name, path, site, auth string
		want                   int
	}{
		{"a form from another site", "/dev/cbebirr", "cross-site", "", http.StatusForbidden},
		{"the API from another site, with no key", "/api/v1/driver/login", "cross-site", "", http.StatusForbidden},
		{"the API from another site, with a key", "/api/v1/shipments", "cross-site", "Bearer kf_test", http.StatusNoContent},
		{"a provider's call", "/api/callbacks/sms/inbound", "cross-site", "", http.StatusNoContent},
		{"the driver app, on its own site", "/api/v1/driver/login", "same-origin", "", http.StatusNoContent},
		{"a phone's app or a server, no browser headers", "/api/v1/driver/login", "", "", http.StatusNoContent},
	} {
		r := httptest.NewRequest(http.MethodPost, "https://app.kiflet.et"+c.path, nil)
		if c.site != "" {
			r.Header.Set("Sec-Fetch-Site", c.site)
		}
		if c.auth != "" {
			r.Header.Set("Authorization", c.auth)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d", c.name, w.Code, c.want)
		}
		if w.Code == http.StatusForbidden && strings.HasPrefix(c.path, "/api/") && !strings.Contains(w.Body.String(), `"code":"cross_site"`) {
			t.Errorf("%s: the refusal isn't the API's: %s", c.name, w.Body)
		}
	}
}

// Every answer names its request's ID, which the handler sees too; a
// caller's own is kept when it is a short token, and replaced otherwise.
func TestRequestID(t *testing.T) {
	var seen string
	h := requestID(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { seen = chimw.GetReqID(r.Context()) }))
	for _, c := range []struct{ sent, kept string }{
		{"", ""},
		{"web-7f3a9c21", "web-7f3a9c21"},
		{"short", ""},
		{"has spaces and\nnew lines", ""},
		{strings.Repeat("a", 65), ""},
	} {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/driver/config", nil)
		if c.sent != "" {
			r.Header.Set("X-Request-Id", c.sent)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		got := w.Header().Get("X-Request-Id")
		if got == "" || got != seen {
			t.Errorf("sent %q: answered %q, the handler saw %q", c.sent, got, seen)
		}
		if c.kept != "" && got != c.kept || c.kept == "" && (got == c.sent || len(got) != 32) {
			t.Errorf("sent %q: answered %q", c.sent, got)
		}
	}
}

// If-Match names the versions a change may go ahead on: strong tags only,
// "*" or none for any.
func TestIfMatch(t *testing.T) {
	for _, c := range []struct {
		header  string
		refuses []int32
		allows  []int32
	}{
		{"", nil, []int32{1, 7}},
		{"*", nil, []int32{1, 7}},
		{`"3"`, []int32{2, 4}, []int32{3}},
		{`"9", "3"`, []int32{2}, []int32{3, 9}},
		{`W/"3"`, []int32{3}, nil},
		{`3`, []int32{3}, nil},
		{`3"`, []int32{3}, nil},
		{`"three"`, []int32{3}, nil},
	} {
		r := httptest.NewRequest(http.MethodPatch, "/api/v1/shipments/x", nil)
		if c.header != "" {
			r.Header.Set("If-Match", c.header)
		}
		ctx := ifMatch(r)
		for _, v := range c.allows {
			if service.CheckVersion(ctx, v) != nil {
				t.Errorf("If-Match %s refused version %d", c.header, v)
			}
		}
		for _, v := range c.refuses {
			if service.CheckVersion(ctx, v) == nil {
				t.Errorf("If-Match %s allowed version %d", c.header, v)
			}
		}
	}
	if got := etag(12); got != `"12"` {
		t.Errorf("etag: %s", got)
	}
}
