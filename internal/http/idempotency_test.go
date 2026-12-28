package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/idempotency"
)

// keys keeps the answers in memory.
type keys struct {
	kept            map[idempotency.Request]*idempotency.Response
	fails, unkept   error
	released, begun int
}

func (k *keys) Begin(_ context.Context, r idempotency.Request) (*idempotency.Response, error) {
	k.begun++
	return k.kept[r], k.fails
}

func (k *keys) Finish(_ context.Context, r idempotency.Request, answer idempotency.Response) error {
	if k.unkept != nil {
		return k.unkept
	}
	k.kept[r] = &answer
	return nil
}

func (k *keys) Release(context.Context, idempotency.Request) error {
	k.released++
	return nil
}

// ask sends a create with the key "k" as company, by a person or an API key.
func ask(k *keys, body string, a identity.Actor, create http.HandlerFunc) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/shipments", strings.NewReader(body))
	r.Header.Set("Idempotency-Key", "k")
	w := httptest.NewRecorder()
	r.Body = http.MaxBytesReader(w, r.Body, 100)
	log := slog.New(slog.DiscardHandler)
	NewReplays(k, log).Once(create)(w, r.WithContext(identity.WithActor(r.Context(), a)))
	return w
}

// TestOnce: a create runs once for each caller and key, and the answer sent
// again is the first.
func TestOnce(t *testing.T) {
	k := &keys{kept: map[idempotency.Request]*idempotency.Response{}}
	company := uuid.New()
	person := identity.Actor{TenantID: company, UserID: uuid.New()}
	system := identity.Actor{TenantID: company, KeyID: uuid.New()}
	ran := 0
	create := func(w http.ResponseWriter, r *http.Request) {
		ran++
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != `{"n":1}` {
			t.Errorf("the handler read %q, %v", b, err)
		}
		w.Header().Set("Location", "/api/v1/shipments/1")
		w.Header().Set("ETag", `"1"`)
		w.Header().Set("X-Other", "not kept")
		KeepForReplays(w, map[string]string{"id": "1"})
		WriteJSON(w, http.StatusCreated, map[string]string{"id": "1", "secret": "once"})
	}
	first, again := ask(k, `{"n":1}`, person, create), ask(k, `{"n":1}`, person, create)
	if ran != 1 || first.Code != http.StatusCreated || again.Code != http.StatusCreated {
		t.Fatalf("ran %d times, answered %d and %d", ran, first.Code, again.Code)
	}
	if !strings.Contains(first.Body.String(), "once") || again.Body.String() != `{"id":"1"}` {
		t.Errorf("answered %s and then %s", first.Body, again.Body)
	}
	h := again.Header()
	if h.Get("Idempotent-Replayed") != "true" || h.Get("Location") != "/api/v1/shipments/1" ||
		h.Get("ETag") != `"1"` || h.Get("X-Other") != "" || h.Get("Cache-Control") != "no-store" {
		t.Errorf("sent again with %v", h)
	}
	if ask(k, `{"n":1}`, system, create); ran != 2 {
		t.Error("another caller's request with the same key didn't run")
	}
	if k.released != 0 {
		t.Errorf("%d keys given back after a success", k.released)
	}
}

// TestOnceGivesTheKeyBack: a request that didn't succeed can be sent again.
func TestOnceGivesTheKeyBack(t *testing.T) {
	for name, tc := range map[string]struct {
		create http.HandlerFunc
		unkept error
	}{
		"refused": {create: func(w http.ResponseWriter, r *http.Request) {
			WriteFailure(w, r, http.StatusBadRequest, Failure{Code: "validation_error"})
		}},
		"not kept": {create: func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
		}, unkept: errors.New("the database is down")},
		"a panic": {create: func(http.ResponseWriter, *http.Request) { panic("lost") }},
	} {
		t.Run(name, func(t *testing.T) {
			k := &keys{kept: map[idempotency.Request]*idempotency.Response{}, unkept: tc.unkept}
			func() {
				defer func() { _ = recover() }()
				ask(k, `{}`, identity.Actor{}, tc.create)
			}()
			if k.released != 1 || len(k.kept) != 0 {
				t.Errorf("given back %d times, %d answers kept", k.released, len(k.kept))
			}
		})
	}
}

// TestOnceRefuses: what a key is refused for, before the create runs.
func TestOnceRefuses(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		fails      error
		status     int
		code       string
	}{
		{"another request", `{}`, idempotency.ErrReused, 422, "idempotency_key_reused"},
		{"still running", `{}`, idempotency.ErrInFlight, 409, "idempotency_key_in_flight"},
		{"no database", `{}`, errors.New("down"), 500, "internal"},
		{"a large body", strings.Repeat("x", 101), nil, 413, "too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := ask(&keys{fails: tc.fails}, tc.body, identity.Actor{}, func(http.ResponseWriter, *http.Request) {
				t.Error("the create ran")
			})
			if w.Code != tc.status || !strings.Contains(w.Body.String(), `"code":"`+tc.code+`"`) {
				t.Errorf("answered %d %s; want %d %s", w.Code, w.Body, tc.status, tc.code)
			}
		})
	}
}

// TestWithoutAKey: a request without a key just runs.
func TestWithoutAKey(t *testing.T) {
	k, ran := &keys{}, false
	NewReplays(k, slog.New(slog.DiscardHandler)).Once(func(w http.ResponseWriter, _ *http.Request) {
		ran = true
		KeepForReplays(w, "nothing is kept")
	})(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/", http.NoBody))
	if !ran || k.begun != 0 {
		t.Errorf("ran: %v, %d keys claimed", ran, k.begun)
	}
}
