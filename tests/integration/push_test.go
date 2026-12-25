//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// pushToken is a phone's token, as Expo would give it.
func pushToken() string { return fmt.Sprintf("ExponentPushToken[%d]", rand.Int64()) }

// pushTo registers a token for the driver's phone.
func (d *driverApp) pushTo(token string) int {
	d.e.t.Helper()
	return d.e.api(http.MethodPost, "/api/v1/driver/push-token", d.token, service.PushToken{Token: token, Platform: "android", DeviceID: d.device}, nil)
}

// pushesTo is how many notifications a token has been sent.
func (e *env) pushesTo(token string) int {
	n := 0
	for _, it := range append(e.inbox.Items(), inboxes.items()...) {
		if it.Kind == "push" && it.To == token {
			n++
		}
	}
	return n
}

// TestPushes (FR-007, FR-011, FR-012, FR-035): a driver's phone is notified
// of a new load, a change, a cancellation and a message, in the driver's
// language and without the customer's name, as long as they are signed in
// on it.
func TestPushes(t *testing.T) {
	e := newEnv(t)
	office := e.company("Notifying Freight")
	abebeID, abebePhone, abebePIN := office.addDriver("Abebe Kebede")
	saraID, saraPhone, saraPIN := office.addDriver("Sara Tesfaye")
	abebe, sara := e.signIn(abebePhone, abebePIN), e.signIn(saraPhone, saraPIN)
	a, s := pushToken(), pushToken()
	if st := abebe.pushTo(a); st != http.StatusOK {
		t.Fatalf("register: status %d", st)
	}
	if st := sara.pushTo(s); st != http.StatusOK {
		t.Fatalf("register: status %d", st)
	}
	am := "am"
	sara.sync(service.SyncRequest{Settings: &service.SettingsChange{Language: &am}})

	load, tracking := office.book("Addis Ababa", "Adama", abebeID)
	ref := tracking[len(tracking)-4:]
	it := e.received("push", a, "New load "+ref)
	if !strings.Contains(it.Body, "To Adama, due ") || strings.Contains(it.Title+it.Body, "Abyssinia") {
		t.Errorf("a new load: %q; want where to and by when, and no customer", it.Body)
	}
	_, data, _ := strings.Cut(it.Body, "\n")
	var got map[string]string
	if err := json.Unmarshal([]byte(data), &got); err != nil || got["type"] != "load_assigned" || got["load_id"] != load || got["ref"] != ref {
		t.Errorf("its data is %s (%v)", data, err)
	}

	office.mustPost("/app/shipments/"+load+"/note", url.Values{"to": {"driver"}, "note": {"Call Abyssinia Traders first"}})
	if it := e.received("push", a, "Message from the office"); !strings.Contains(it.Body, "About load "+ref) || strings.Contains(it.Body, "Abyssinia") {
		t.Errorf("a message: %q; want which load, and none of its words", it.Body)
	}

	// Another driver's now: one is told it's gone and the other it's new,
	// each in their language.
	office.mustPost("/app/shipments/"+load+"/assign", url.Values{"driver_id": {saraID}})
	e.received("push", a, "gave it to another driver")
	e.received("push", s, text.T("am", "push.assigned", ref))
	office.mustPost("/app/shipments/"+load+"/cancel", url.Values{"reason": {"customer_request"}})
	e.received("push", s, text.T("am", "push.cancelled.cancelled"))

	// Everyone on the road.
	second, _ := office.book("Addis Ababa", "Hawassa", abebeID)
	e.received("push", a, "To Hawassa")
	office.mustPost("/app/drivers/message", url.Values{"body": {"Road closed at Mojo."}})
	e.received("push", a, "Open Kiflet to read it")

	// What the driver does is no news to them, and a phone they signed out
	// on hears no more.
	before := e.pushesTo(a)
	if r := abebe.status(clientID(), second, "in_transit"); !r.OK {
		t.Fatalf("departed: %+v", r)
	}
	if st := e.api(http.MethodPost, "/api/v1/driver/logout", abebe.token, nil, nil); st != http.StatusOK {
		t.Fatalf("sign out: status %d", st)
	}
	office.mustPost("/app/shipments/"+second+"/note", url.Values{"to": {"driver"}, "note": {"Are you there?"}})
	eventually(t, "the signed-out phone let go", func() bool {
		return scalar[int64](t, `SELECT count(*) FROM push_tokens WHERE token = $1`, a) == 0
	})
	if n := e.pushesTo(a); n != before {
		t.Errorf("%d pushes to a driver after they left and signed out", n-before)
	}
}

// TestPushTokens (operations): a phone has one token and tells one driver,
// whoever signed in on it last.
func TestPushTokens(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Token Freight"), e.company("Next Freight")
	driverID, phone, pin := office.addDriver("First Driver")
	nextID, nextPhone, nextPIN := other.addDriver("Next Driver")
	d, next := e.signIn(phone, pin), e.signIn(nextPhone, nextPIN)
	holder := func(token string) string {
		return scalar[string](t, `SELECT COALESCE((SELECT driver_id::text FROM push_tokens WHERE token = $1), '')`, token)
	}

	old, now := pushToken(), pushToken()
	d.pushTo(old)
	d.pushTo(old) // as at each start
	d.pushTo(now)
	if holder(old) != "" || holder(now) != driverID {
		t.Error("a phone's new token should take the old one's place")
	}
	if st := next.pushTo(now); st != http.StatusOK || holder(now) != nextID {
		t.Errorf("signed in on by another driver: status %d, held by %q", st, holder(now))
	}
	for name, bad := range map[string]service.PushToken{
		"not a token":    {Token: "hello", Platform: "android", DeviceID: "d"},
		"the PWA":        {Token: pushToken(), Platform: "pwa", DeviceID: "d"},
		"a long device":  {Token: pushToken(), Platform: "ios", DeviceID: strings.Repeat("d", 101)},
		"nothing at all": {},
	} {
		if st := e.api(http.MethodPost, "/api/v1/driver/push-token", d.token, bad, nil); st != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, st)
		}
	}
	if st := e.api(http.MethodPost, "/api/v1/driver/push-token", "", service.PushToken{}, nil); st != http.StatusUnauthorized {
		t.Errorf("without a token: status %d", st)
	}
}

// expoServer plays Expo's push service.
type expoServer struct {
	mu       sync.Mutex
	down     int             // how many requests to refuse first
	sent     map[string]int  // by token
	gone     map[string]bool // tokens whose receipt says the app is gone
	tickets  map[string]string
	receipts int
}

func (x *expoServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.down > 0 {
		x.down--
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	data := any(nil)
	switch r.URL.Path {
	case "/send":
		var msgs []struct{ To string }
		_ = json.NewDecoder(r.Body).Decode(&msgs)
		var out []map[string]string
		for _, m := range msgs {
			x.sent[m.To]++
			id := fmt.Sprintf("ticket-%d", rand.Int64())
			x.tickets[id] = m.To
			out = append(out, map[string]string{"status": "ok", "id": id})
		}
		data = out
	case "/getReceipts":
		var q struct{ IDs []string }
		_ = json.NewDecoder(r.Body).Decode(&q)
		x.receipts += len(q.IDs)
		out := map[string]any{}
		for _, id := range q.IDs {
			if x.gone[x.tickets[id]] {
				out[id] = map[string]any{"status": "error", "details": map[string]string{"error": "DeviceNotRegistered"}}
			} else {
				out[id] = map[string]any{"status": "ok"}
			}
		}
		data = out
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
}

func (x *expoServer) got(token string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.sent[token]
}

// TestPushesThroughExpo (operations): with the real adapter, a phone that
// no longer has the app is found out from the receipts, and let go.
func TestPushesThroughExpo(t *testing.T) {
	x := &expoServer{sent: map[string]int{}, gone: map[string]bool{}, tickets: map[string]string{}}
	srv := httptest.NewServer(x)
	defer srv.Close()
	e := newEnv(t, func(s *setup) { s.cfg.PushProvider, s.cfg.ExpoPushURL = "expo", srv.URL })
	office := e.company("Expo Freight")
	var ids, tokens []string
	for _, name := range []string{"Keeps App", "Removed App"} {
		id, phone, pin := office.addDriver(name)
		token := pushToken()
		if st := e.signIn(phone, pin).pushTo(token); st != http.StatusOK {
			t.Fatalf("register: status %d", st)
		}
		ids, tokens = append(ids, id), append(tokens, token)
	}
	x.mu.Lock()
	x.gone[tokens[1]] = true
	x.mu.Unlock()
	for i, id := range ids {
		office.book("Addis Ababa", "Adama", id)
		eventually(t, "a push", func() bool { return x.got(tokens[i]) == 1 })
	}
	eventually(t, "the tickets kept", func() bool {
		return scalar[int64](t, `SELECT count(*) FROM push_tokens WHERE token = ANY($1) AND ticket_id IS NOT NULL`, tokens) == 2
	})

	// Not asked about at once: Expo doesn't know yet.
	check := func() {
		t.Helper()
		if err := e.svc.Jobs.RunJob(context.Background(), "push_receipts"); err != nil {
			t.Fatal(err)
		}
	}
	check()
	if x.receipts != 0 {
		t.Errorf("asked for %d receipts at once", x.receipts)
	}
	exec(t, `UPDATE push_tokens SET ticket_at = NOW() - $2::interval WHERE token = ANY($1)`, tokens, 16*time.Minute)
	check()
	left := scalar[[]string](t, `SELECT array_agg(token) FROM push_tokens WHERE token = ANY($1) AND ticket_id IS NULL`, tokens)
	if len(left) != 1 || left[0] != tokens[0] {
		t.Errorf("after the receipts %v are left, want only %s", left, tokens[0])
	}
}
