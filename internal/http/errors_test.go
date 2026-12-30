package http

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// TestErrorsInAmharic: an error with words in the reader's language is told in
// it, beside its field too; one without is told as it is.
func TestErrorsInAmharic(t *testing.T) {
	known := &apperror.Error{
		Kind: apperror.KindInvalid, Field: "code", Message: "That code isn't right.", Key: "error.internal_detail",
	}
	words := text.T(text.Amharic, known.Key)
	for _, tc := range []struct {
		name, lang string
		err        error
		status     int
		want       []string
	}{
		{"in English", text.English, known, 400, []string{`"message":"That code isn't right."`}},
		{"in Amharic", text.Amharic, known, 400, []string{`"message":"` + words, `"fields":{"code":"` + words}},
		{"in the page's Amharic", text.English, In(text.Amharic, known), 400, []string{`"message":"` + words, `"fields":{"code":"` + words}},
		{"in the page's English", text.Amharic, fmt.Errorf("a page: %w", In(text.English, known)), 400, []string{`"message":"That code isn't right."`}},
		{"our own fault, on a page in Amharic", text.English, In(text.Amharic, errors.New("disk full")), 500, []string{`"message":"` + words}},
		{"without words", text.Amharic, apperror.NotFound("Not found."), 404, []string{`"message":"Not found."`}},
		{"a NUL character", text.English, fmt.Errorf("save: %w", &pgconn.PgError{Code: "22021"}), 400,
			[]string{`"code":"validation_error"`, "a character we can't keep"}},
		{"another refusal of the database's", text.English, &pgconn.PgError{Code: "23505", Message: "disk full"}, 500,
			[]string{`"code":"internal"`}},
		{"our own fault", text.Amharic, errors.New("disk full"), 500, []string{`"message":"` + words}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log strings.Builder
			w := httptest.NewRecorder()
			NewErrors(slog.New(slog.NewTextHandler(&log, nil))).
				Write(w, httptest.NewRequest(http.MethodGet, "/x", http.NoBody), tc.lang, tc.err)
			for _, want := range tc.want {
				if w.Code != tc.status || !strings.Contains(w.Body.String(), want) {
					t.Errorf("answered %d %s; want %d with %s", w.Code, w.Body, tc.status, want)
				}
			}
			if logged := strings.Contains(log.String(), "disk full"); logged != (tc.status == 500) {
				t.Errorf("logged: %s", log.String())
			}
		})
	}
}

// TestIn: an error to say in a language is still the error that it is.
func TestIn(t *testing.T) {
	if gone := apperror.NotFound("Gone."); !errors.Is(In(text.Amharic, gone), gone) || !apperror.IsNotFound(In(text.Amharic, gone)) {
		t.Error("an error to say in Amharic is another one")
	}
}

// TestUnfinished: an answer that fails once it has begun is cut off, and only the
// log says why, unless it is that whoever asked has gone.
func TestUnfinished(t *testing.T) {
	left, leave := context.WithCancel(t.Context())
	leave()
	t.Run("a fault", func(t *testing.T) { cutOff(t.Context(), t, true) })
	t.Run("no one there", func(t *testing.T) { cutOff(left, t, false) })
}

func cutOff(ctx context.Context, t *testing.T, logged bool) {
	t.Helper()
	var log strings.Builder
	w, full := httptest.NewRecorder(), errors.New("disk full")
	defer func() {
		if stopped, _ := recover().(error); !errors.Is(stopped, http.ErrAbortHandler) {
			t.Errorf("stopped with %v, want %v", stopped, http.ErrAbortHandler)
		}
		if w.Body.Len() != 0 || strings.Contains(log.String(), "disk full") != logged {
			t.Errorf("answered %q, logged %q", w.Body, log.String())
		}
	}()
	err := Unfinished(full)
	if !errors.Is(err, full) {
		t.Errorf("%v isn't %v", err, full)
	}
	NewErrors(slog.New(slog.NewTextHandler(&log, nil))).
		Write(w, httptest.NewRequestWithContext(ctx, http.MethodGet, "/x", http.NoBody), text.English, fmt.Errorf("a file: %w", err))
}

// TestLogPath: a link that works for whoever holds it isn't in the log.
func TestLogPath(t *testing.T) {
	got := map[string]string{}
	r := chi.NewRouter()
	keep := func(_ http.ResponseWriter, r *http.Request) { got[r.URL.Path] = LogPath(r) }
	r.Get("/confirm/{token}", keep)
	r.Get("/shipments/{id}", keep)
	for path, want := range map[string]string{
		"/confirm/secret": "/confirm/{token}",
		"/shipments/42":   "/shipments/42",
	} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, http.NoBody))
		if got[path] != want {
			t.Errorf("%s is logged as %q, want %q", path, got[path], want)
		}
	}
	if p := LogPath(httptest.NewRequest(http.MethodGet, "/health", http.NoBody)); p != "/health" {
		t.Errorf("without a route: %q", p)
	}
}
