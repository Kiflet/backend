package domain

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
)

// TestSign: the signature is Standard Webhooks', checked against the example in its
// specification, so a receiver can use any of its libraries.
func TestSign(t *testing.T) {
	at, body := time.Unix(1614265330, 0), []byte(`{"test": 2432232314}`)
	got := Sign("whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw", "msg_p5jXN8AQM9LWM0D4loKWxJek", at, body)
	if want := "v1,g0hM9SsE+OTPJTGt/tmIKtSyZlE3uFJELVlNIOLJ1OE="; got != want {
		t.Errorf("signature %s, want %s", got, want)
	}
	if plain := Sign("not base64!", "msg", at, body); plain == got || !strings.HasPrefix(plain, "v1,") {
		t.Errorf("with a secret of another kind: %s", plain)
	}
}

func TestBody(t *testing.T) {
	addis := time.FixedZone("EAT", 3*60*60)
	got, err := Body(Test, time.Date(2026, 12, 30, 1, 2, 3, 4, addis), map[string]string{"message": "Hello"})
	if want := `{"data":{"message":"Hello"},"timestamp":"2026-12-29T22:02:03Z","type":"test"}`; err != nil || string(got) != want {
		t.Errorf("%s, %v; want %s", got, err, want)
	}
}

func TestAboutShipment(t *testing.T) {
	at := time.Date(2026, 12, 30, 9, 30, 0, 0, time.FixedZone("EAT", 3*60*60))
	lat, lng := 8.54, 39.27
	raw, err := json.Marshal(AboutShipment(shipments.Changed{
		Shipment: shipments.Shipment{ID: uuid.New(), TrackingNumber: "KF-1", Status: "issue"},
		Actor:    identity.Actor{Name: "Hana Girma", Source: identity.SourceApp},
		Change: shipments.Change{
			Type: "status_changed", From: "in_transit", To: "issue", Reason: "breakdown", Note: "Near Adama", Lat: &lat, Lng: &lng,
		},
		OccurredAt: at,
	}, "https://kiflet.example"))
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Shipment shipments.JSON
		Event    shipments.EventJSON
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if sh := got.Shipment; sh.TrackingNumber != "KF-1" || sh.Status.Code != "issue" ||
		!strings.HasPrefix(sh.TrackingURL, "https://kiflet.example/") {
		t.Errorf("the load: %+v", sh)
	}
	e := got.Event
	if e.Type != "status_changed" || e.FromStatus.Code != "in_transit" || e.ToStatus.Label != "Issue" ||
		e.Reason.Code != "breakdown" || e.Note != "Near Adama" || e.Source != "app" || e.Actor != "Hana Girma" ||
		*e.Lat != lat || *e.Lng != lng || !e.At.Equal(at) || e.At.Location() != time.UTC {
		t.Errorf("the entry: %+v", e)
	}
}

func TestStateOf(t *testing.T) {
	for _, c := range []struct {
		status   string
		attempts int
		active   bool
		want     State
	}{
		{"delivered", 1, true, Sent}, {"delivered", 1, false, Sent}, {"failed", 7, true, Failed},
		{"sending", 1, true, Sending}, {"queued", 0, true, Waiting}, {"queued", 2, true, Retrying},
		{"queued", 0, false, Paused}, {"queued", 2, false, Paused},
	} {
		got := StateOf(c.status, c.attempts, c.active)
		if got != c.want || !slices.Contains(States, got) {
			t.Errorf("%+v: %s", c, got)
		}
		if again := (Message{State: got}).CanGoAgain(); again != (got == Sent || got == Failed) {
			t.Errorf("one that is %s can go again: %v", got, again)
		}
	}
}

func TestRetryAfter(t *testing.T) {
	var tries []time.Duration
	for attempts := int32(1); ; attempts++ {
		wait, again := RetryAfter(attempts)
		if !again {
			break
		}
		tries = append(tries, wait)
	}
	want := []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 12 * time.Hour}
	if !slices.Equal(tries, want) {
		t.Errorf("tried again after %v, want %v", tries, want)
	}
	if _, again := RetryAfter(0); again {
		t.Error("one that was never tried is tried again")
	}
}

func TestWhatIsKept(t *testing.T) {
	letters := func(n int) string { return strings.Repeat("ሀ", n) }
	for answer, want := range map[string]string{
		"": "", `{"seen":true}`: `{"seen":true}`, "o\x00k\x00\xff": "ok", letters(1)[:2]: "",
		letters(500): letters(500), letters(501): letters(500) + "…",
	} {
		if got := AnswerBegins([]byte(answer)); got != want {
			t.Errorf("of the answer %q is kept %q, want %q", answer, got, want)
		}
	}
	for said, want := range map[string]string{
		"": "", "EOF": "EOF", "n\x00o\xff": "no", letters(300): letters(300), letters(301): letters(300),
	} {
		if got := Reason(said); got != want {
			t.Errorf("of %q is kept %q, want %q", said, got, want)
		}
	}
}
