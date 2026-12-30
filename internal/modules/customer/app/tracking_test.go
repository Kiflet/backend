package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

func TestTrack(t *testing.T) {
	p := aLoad(shipments.StatusInTransit)
	p.seen = &shipments.Seen{Lat: 8.7512, Lng: 38.9831, At: now.Add(-time.Minute)}
	p.history = []shipments.PublicEvent{{EventType: "created", OccurredAt: now.Add(-time.Hour)}}
	got, err := p.tracking().Track(t.Context(), " et-20261225-aaaaaaaaaa ", "")
	if err != nil || got.TrackingNumber != p.load.TrackingNumber || got.CompanyName != "Abay Freight" || got.Language != text.Amharic {
		t.Fatalf("%+v, %v", got, err)
	}
	if got.Seen == nil || got.Seen.Lat != 8.75 || !got.Seen.At.Equal(p.seen.At) || len(got.Updates) != 1 || got.Steps[0].At == nil {
		t.Errorf("seen %+v, with %+v", got.Seen, got.Updates)
	}
	if got, err := p.tracking().Track(t.Context(), p.load.TrackingNumber, text.English); err != nil || got.Language != text.English {
		t.Errorf("in English: %+v, %v", got, err)
	}

	// Never seen, or it can't be told: the page is shown without it.
	p.seen = nil
	if got, err := p.tracking().Track(t.Context(), p.load.TrackingNumber, ""); err != nil || got.Seen != nil || p.log.Len() != 0 {
		t.Errorf("never seen: %+v, %v, logged %q", got.Seen, err, p.log.String())
	}
	p.fails["LastFix"] = errDown
	if got, err := p.tracking().Track(t.Context(), p.load.TrackingNumber, ""); err != nil || got.Seen != nil || !strings.Contains(p.log.String(), errDown.Error()) {
		t.Errorf("no telling: %+v, %v, logged %q", got.Seen, err, p.log.String())
	}

	// Only on the road: a parked truck's place is no business of the customer's.
	p = aLoad(shipments.StatusDelivered)
	p.seen = &shipments.Seen{Lat: 8.7512, Lng: 38.9831, At: now}
	if got, err := p.tracking().Track(t.Context(), p.load.TrackingNumber, ""); err != nil || got.Seen != nil {
		t.Errorf("delivered, it is at %+v, %v", got.Seen, err)
	}
}

func TestTrackRefused(t *testing.T) {
	p := aLoad(shipments.StatusInTransit)
	if _, err := p.tracking().Track(t.Context(), "ET-1", ""); !errors.Is(err, domain.ErrNumberUnknown) {
		t.Errorf("an unknown number: %v", err)
	}
	for _, name := range []string{"ByTrackingNumber", "Company", "PublicEvents"} {
		p := aLoad(shipments.StatusInTransit)
		p.fails[name] = errDown
		if _, err := p.tracking().Track(t.Context(), p.load.TrackingNumber, ""); !errors.Is(err, errDown) {
			t.Errorf("%s fails: %v", name, err)
		}
	}
}

func TestAskCode(t *testing.T) {
	p := aLoad(shipments.StatusPending)
	p.phone = []shipments.PhoneShipment{{}}
	number, err := p.lookups().AskCode(t.Context(), "+251 911 23 45 67", text.English)
	if err != nil || number != "0911234567" || p.sent.Phone != number || !slices.Equal(p.asked, []string{number}) {
		t.Fatalf("%q, %v, asked for %v, sent %+v", number, err, p.asked, p.sent)
	}
	if words := p.sent.Words("123456"); words != text.T(text.English, "sms.lookup_code", "Kiflet", "123456") {
		t.Errorf("the text is %q", words)
	}

	// The answer is the same for a phone without loads, which gets no text.
	p.phone = nil
	if number, err := p.lookups().AskCode(t.Context(), "0911234567", text.English); err != nil || number != "0911234567" || p.sent.Phone != number || p.sent.Words != nil {
		t.Errorf("without loads: %q, %v, sent %+v", number, err, p.sent)
	}

	if _, err := p.lookups().AskCode(t.Context(), "12", text.English); !errors.Is(err, domain.ErrPhone) {
		t.Errorf("a number that isn't one: %v", err)
	}
	for _, name := range []string{"Send", "ForPhone"} {
		p.fails[name] = errDown
		if _, err := p.lookups().AskCode(t.Context(), "0911234567", text.English); !errors.Is(err, errDown) {
			t.Errorf("%s fails: %v", name, err)
		}
	}
}

// A pass is good for half an hour, for its phone only, and can't be made up.
func TestLoads(t *testing.T) {
	p := aLoad(shipments.StatusPending)
	p.phone = []shipments.PhoneShipment{{TrackingNumber: "ET-1"}}
	pass, err := p.lookups().Verify(t.Context(), "0911 23 45 67", " 123456 ")
	if err != nil || !pass.Until.Equal(now.Add(30*time.Minute)) || pass.Lasts != 30*time.Minute {
		t.Fatalf("%+v, %v", pass, err)
	}
	number, loads, err := p.lookups().Loads(t.Context(), pass.Token)
	if err != nil || number != "0911234567" || len(loads) != 1 || !slices.Equal(p.asked, []string{number}) {
		t.Errorf("%q, %+v, %v, asked for %v", number, loads, err, p.asked)
	}
	rest := pass.Token[len("0911234567"):]
	for _, bad := range []string{"", "x", pass.Token + "0", "0922000000" + rest, strings.Replace(pass.Token, ".1", ".2", 1), "0911234567.99999999999.x"} {
		if _, _, err := p.lookups().Loads(t.Context(), bad); !errors.Is(err, domain.ErrPassExpired) {
			t.Errorf("%q passes: %v", bad, err)
		}
	}
	l := p.lookups()
	l.now = func() time.Time { return pass.Until }
	if _, _, err := l.Loads(t.Context(), pass.Token); err != nil {
		t.Errorf("until it ends: %v", err)
	}
	l.now = func() time.Time { return pass.Until.Add(time.Second) }
	if _, _, err := l.Loads(t.Context(), pass.Token); !errors.Is(err, domain.ErrPassExpired) {
		t.Errorf("once it has ended: %v", err)
	}
	p.fails["ForPhone"] = errDown
	if _, _, err := p.lookups().Loads(t.Context(), pass.Token); !errors.Is(err, errDown) {
		t.Errorf("a lost connection: %v", err)
	}
	if _, err := p.lookups().Verify(t.Context(), "12", "123456"); !errors.Is(err, domain.ErrPhone) {
		t.Errorf("a number that isn't one: %v", err)
	}
	if _, err := p.lookups().Verify(t.Context(), "0911234567", "000000"); err == nil {
		t.Error("a wrong code gets a pass")
	}
}
