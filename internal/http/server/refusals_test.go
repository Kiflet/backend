package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/text"
)

// Someone who asks too often is told so in the API's shape; a customer, in their own
// language; and a person at a plain address, in plain text.
func TestTooManyRequests(t *testing.T) {
	const office = "Too many requests. Wait a minute and try again."
	for _, c := range []struct {
		name, path, accepts, want string
		plain                     bool
	}{
		{name: "the office", path: "/api/v1/shipments", accepts: "am", want: office},
		{name: "a customer", path: "/api/v1/track/KF-1", want: text.T(text.English, "error.slow_down_detail")},
		{name: "a customer who reads Amharic", path: "/api/v1/confirm/abc", accepts: "am-ET,am;q=0.9",
			want: text.T(text.Amharic, "error.slow_down_detail")},
		{name: "a customer who chose Amharic", path: "/api/v1/track/KF-1?lang=am", accepts: "en",
			want: text.T(text.Amharic, "error.slow_down_detail")},
		{name: "a language we don't have", path: "/api/v1/track/KF-1?lang=xx",
			want: text.T(text.English, "error.slow_down_detail")},
		{name: "not the API", path: "/simulate/telebirr/1", want: office, plain: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, c.path, nil)
			r.Header.Set("Accept-Language", c.accepts)
			w := httptest.NewRecorder()
			tooManyRequests(w, r)
			if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), c.want) {
				t.Errorf("%d %s, want %q", w.Code, w.Body, c.want)
			}
			if inShape := strings.Contains(w.Body.String(), `"rate_limited"`); inShape == c.plain {
				t.Errorf("answered %s", w.Body)
			}
		})
	}
}

// A body that says it is compressed and isn't is refused before anyone reads it.
func TestABodyThatIsNotGzip(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/driver/sync", strings.NewReader("{}"))
	r.Header.Set("Content-Encoding", "gzip")
	w := httptest.NewRecorder()
	decompressBody(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the handler was asked")
	})).ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "not valid gzip") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// A handler that cuts its answer off on purpose isn't answered for, nor logged as a fault.
func TestAnAnswerCutOffStaysCutOff(t *testing.T) {
	var log strings.Builder
	s := &Server{Deps: Deps{Log: slog.New(slog.NewTextHandler(&log, nil))}}
	defer func() {
		if err, _ := recover().(error); !errors.Is(err, http.ErrAbortHandler) {
			t.Errorf("recovered %v", err)
		}
		if log.Len() > 0 {
			t.Errorf("logged %s", &log)
		}
	}()
	s.recoverer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

// pinged is a database that can be reached, or can't.
type pinged struct{ err error }

func (d pinged) Ping(context.Context) error { return d.err }

// What a process without the web role serves: its health, and its figures to whoever
// holds the token.
func TestOpsHandler(t *testing.T) {
	for _, c := range []struct {
		name, path, token string
		database          error
		want              int
	}{
		{name: "up", path: "/healthz", want: http.StatusOK},
		{name: "up without its database", path: "/healthz", database: errors.New("away"), want: http.StatusOK},
		{name: "ready", path: "/readyz", want: http.StatusOK},
		{name: "not ready", path: "/readyz", database: errors.New("away"), want: http.StatusServiceUnavailable},
		{name: "figures", path: "/metrics", token: "a-token", want: http.StatusOK},
		{name: "figures without the token", path: "/metrics", want: http.StatusNotFound},
		{name: "nothing of the API", path: "/api/v1/me", want: http.StatusNotFound},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := &Server{Deps: Deps{
				Config:   &config.Config{Monitoring: config.Monitoring{MetricsToken: "a-token"}},
				Database: pinged{c.database}, Now: time.Now, Log: slog.New(slog.DiscardHandler),
			}}
			r := httptest.NewRequest(http.MethodGet, c.path, nil)
			if c.token != "" {
				r.Header.Set("Authorization", "Bearer "+c.token)
			}
			w := httptest.NewRecorder()
			s.OpsHandler().ServeHTTP(w, r)
			if w.Code != c.want {
				t.Errorf("%d %s, want %d", w.Code, w.Body, c.want)
			}
		})
	}
}
