package sms

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiflet/backend/pkg/logger"
)

const number = "0912345678"

// gateway answers the Ethio telecom adapter's calls. answer decides each /sms/send's; by
// default the message is accepted as MSG<n>.
type gateway struct {
	expiresIn int
	answer    func(n int) (int, any)

	mu       sync.Mutex
	logins   int
	sends    int
	tokens   []string
	messages []outgoing
	now      time.Time
}

func (g *gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	status, body := g.handle(r)
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		panic(err)
	}
}

func (g *gateway) handle(r *http.Request) (status int, body any) {
	switch r.URL.Path {
	case "/auth/token":
		var in signIn
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.APIKey != "api-key" {
			return http.StatusUnauthorized, nil
		}
		g.logins++
		return http.StatusOK, signedIn{Token: fmt.Sprintf("token-%d", g.logins), ExpiresIn: g.expiresIn}
	case "/sms/send":
		g.sends++
		g.tokens = append(g.tokens, r.Header.Get("Authorization"))
		var m outgoing
		if json.NewDecoder(r.Body).Decode(&m) != nil {
			return http.StatusBadRequest, nil
		}
		g.messages = append(g.messages, m)
		if g.answer != nil {
			return g.answer(g.sends)
		}
		return http.StatusOK, taken{MessageID: fmt.Sprintf("MSG%d", g.sends), Status: "accepted"}
	}
	return http.StatusNotFound, nil
}

func (g *gateway) clock() time.Time { return g.now }

// open starts the gateway, and returns a client of it whose key is key.
func (g *gateway) open(t *testing.T, key string) *EthioTelecom {
	t.Helper()
	srv := httptest.NewServer(g)
	t.Cleanup(srv.Close)
	g.expiresIn, g.now = 3600, time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	return NewEthioTelecom(EthioTelecomConfig{URL: srv.URL + "/", APIKey: key, SenderID: "KIFLET"}, g.clock, logger.Discard())
}

func TestEthioTelecom(t *testing.T) {
	g := &gateway{}
	p := g.open(t, "api-key")
	id, err := p.Send(t.Context(), number, "Your code is 482913.")
	if err != nil || id != "MSG1" {
		t.Fatalf("%q, %v", id, err)
	}
	if want := (outgoing{To: "+251912345678", From: "KIFLET", Message: "Your code is 482913."}); !slices.Equal(g.messages, []outgoing{want}) {
		t.Errorf("sent %+v", g.messages)
	}
	if !slices.Equal(g.tokens, []string{"Bearer token-1"}) {
		t.Errorf("signed with %q", g.tokens)
	}
	if _, err := p.Send(t.Context(), "invalid", "No."); !errors.Is(err, ErrInvalidPhone) || !errors.Is(err, ErrRejected) {
		t.Errorf("to a number that can't be one: %v", err)
	}
	if g.logins != 1 || g.sends != 1 {
		t.Errorf("%d sign-ins and %d messages", g.logins, g.sends)
	}
}

// TestEthioTelecomKeepsItsToken until a minute before the gateway ends it.
func TestEthioTelecomKeepsItsToken(t *testing.T) {
	g := &gateway{}
	p := g.open(t, "api-key")
	for _, tt := range []struct {
		later  time.Duration
		logins int
	}{{0, 1}, {58 * time.Minute, 1}, {59*time.Minute + time.Second, 2}} {
		g.now = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC).Add(tt.later)
		if _, err := p.Send(t.Context(), number, "Hello."); err != nil || g.logins != tt.logins {
			t.Errorf("after %v: %d sign-ins, %v; want %d", tt.later, g.logins, err, tt.logins)
		}
	}
}

func TestEthioTelecomSignsInAgain(t *testing.T) {
	g := &gateway{answer: func(n int) (int, any) {
		if n == 1 {
			return http.StatusUnauthorized, taken{Error: "token expired"}
		}
		return http.StatusOK, taken{MessageID: "MSG-RETRY", Status: "queued"}
	}}
	p := g.open(t, "api-key")
	id, err := p.Send(t.Context(), number, "Hello.")
	if err != nil || id != "MSG-RETRY" || !slices.Equal(g.tokens, []string{"Bearer token-1", "Bearer token-2"}) {
		t.Fatalf("%q, %v, with %q", id, err, g.tokens)
	}
	// Refused again, the message waits for the outbox to try later.
	g.answer = func(int) (int, any) { return http.StatusUnauthorized, nil }
	if _, err := p.Send(t.Context(), number, "Hello."); !errors.Is(err, errTokenRefused) || errors.Is(err, ErrRejected) || g.sends != 4 {
		t.Errorf("refused twice: %v, after %d messages, want one more try", err, g.sends)
	}
}

// TestEthioTelecomSignsInOnce: messages refused together, when the gateway ends its token
// early, sign in again once between them, not once each.
func TestEthioTelecomSignsInOnce(t *testing.T) {
	g := &gateway{}
	p := g.open(t, "api-key")
	if _, err := p.Send(t.Context(), number, "The first."); err != nil {
		t.Fatal(err)
	}
	g.answer = func(n int) (int, any) {
		if g.tokens[n-1] == "Bearer token-1" {
			return http.StatusUnauthorized, nil
		}
		return http.StatusOK, taken{Status: "accepted"}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := p.Send(t.Context(), number, "Together."); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if g.logins != 2 {
		t.Errorf("signed in %d times, want once at first and once after", g.logins)
	}
}

// TestEthioTelecomSignInFails: a deployment's mistake mustn't fail its messages for good.
func TestEthioTelecomSignInFails(t *testing.T) {
	g := &gateway{}
	if _, err := g.open(t, "wrong-key").Send(t.Context(), number, "Hello."); err == nil || errors.Is(err, ErrRejected) || g.sends != 0 {
		t.Errorf("a wrong key: %v, after %d messages", err, g.sends)
	}
	for name, body := range map[string]string{"no token": `{}`, "not JSON": `<html>`} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, body) //nolint:errcheck // the test sees that it is missing
		}))
		p := NewEthioTelecom(EthioTelecomConfig{URL: srv.URL, APIKey: "api-key"}, time.Now, logger.Discard())
		if _, err := p.Send(t.Context(), number, "Hello."); err == nil || errors.Is(err, ErrRejected) {
			t.Errorf("%s: %v", name, err)
		}
		srv.Close()
		if _, err := p.Send(t.Context(), number, "Hello."); err == nil || errors.Is(err, ErrRejected) {
			t.Errorf("a gateway that is away: %v", err)
		}
	}
}

// TestEthioTelecomRefusals: what is refused for good, and what is worth trying again.
func TestEthioTelecomRefusals(t *testing.T) {
	for name, tt := range map[string]struct {
		status   int
		body     any
		rejected bool
	}{
		"bad request":     {http.StatusBadRequest, taken{Error: "invalid destination"}, true},
		"forbidden":       {http.StatusForbidden, taken{Error: strings.Repeat("number barred ", 50)}, true},
		"rejected answer": {http.StatusOK, taken{Status: "rejected", Error: "not a mobile number"}, true},
		"timeout":         {http.StatusRequestTimeout, nil, false},
		"too many":        {http.StatusTooManyRequests, nil, false},
		"server error":    {http.StatusInternalServerError, nil, false},
		"unavailable":     {http.StatusServiceUnavailable, nil, false},
		"unknown status":  {http.StatusOK, taken{Status: "failed", Error: "try later"}, false},
		"unreadable":      {http.StatusOK, "<html>", false},
	} {
		g := &gateway{answer: func(int) (int, any) { return tt.status, tt.body }}
		_, err := g.open(t, "api-key").Send(t.Context(), number, "Hello.")
		if err == nil || errors.Is(err, ErrRejected) != tt.rejected || len(err.Error()) > 300 {
			t.Errorf("%s: %v", name, err)
		}
		if g.sends != 1 {
			t.Errorf("%s: tried %d times; the outbox tries again, not this", name, g.sends)
		}
	}
}

// TestEthioTelecomCutOff: an answer that breaks off says nothing of the message, unless it
// had already been refused.
func TestEthioTelecomCutOff(t *testing.T) {
	for status, rejected := range map[int]bool{http.StatusOK: false, http.StatusForbidden: true} {
		g := &gateway{expiresIn: 3600}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/auth/token" {
				g.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Length", "1000")
			w.WriteHeader(status)
			fmt.Fprint(w, `{"message_id"`) //nolint:errcheck // cut off in any case
		}))
		defer srv.Close()
		p := NewEthioTelecom(EthioTelecomConfig{URL: srv.URL, APIKey: "api-key"}, g.clock, logger.Discard())
		if _, err := p.Send(t.Context(), number, "Hello."); err == nil || errors.Is(err, ErrRejected) != rejected {
			t.Errorf("status %d: %v", status, err)
		}
	}
}
