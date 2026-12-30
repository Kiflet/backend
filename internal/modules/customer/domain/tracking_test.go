package domain

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/text"
)

var (
	now  = time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	abay = tenancy.Company{Settings: tenancy.Settings{
		Name: "Abay Freight", ContactPhone: "0911223344", CustomerLanguage: text.Amharic, SMSOnDelivered: true,
	}}
)

func loadThatIs(status string) shipments.Shipment {
	return shipments.Shipment{
		TrackingNumber: "ET-20261225-AAAAAAAAAA", Status: status,
		OriginCity: new("Addis Ababa"), OriginAddress: "Gate 4, Kality",
		DestinationCity: new("Adama"), DestinationAddress: "The customer's gate", EstimatedDelivery: new(now.Add(-time.Hour)),
	}
}

func TestTrack(t *testing.T) {
	got := Track(loadThatIs(shipments.StatusAssigned), abay, text.English, now)
	if got.TrackingNumber != "ET-20261225-AAAAAAAAAA" || got.Language != text.English || got.CompanyName != "Abay Freight" ||
		got.CompanyPhone != "0911223344" || !got.Late || !got.ConfirmByText || got.Confirmed {
		t.Errorf("%+v", got)
	}
	if to := got.Destination; to.Name != "Adama" || to.Lat == nil || *to.Lat < 8 || *to.Lat > 9 || *to.Lng < 39 || *to.Lng > 40 {
		t.Errorf("it goes to %+v", to)
	}

	// In the company's language, unless the reader chose one that we have.
	for _, lang := range []string{"", "fr"} {
		if got := Track(loadThatIs(shipments.StatusAssigned), abay, lang, now); got.Language != text.Amharic || got.Steps[0].Label != text.T(text.Amharic, "step.booked") {
			t.Errorf("asked for in %q, it is in %q, %+v", lang, got.Language, got.Steps[0])
		}
	}

	// Only a load that is still to come is late.
	early, delivered, undated := loadThatIs(shipments.StatusAssigned), loadThatIs(shipments.StatusDelivered), loadThatIs(shipments.StatusAssigned)
	early.EstimatedDelivery, undated.EstimatedDelivery = &now, nil
	delivered.CustomerConfirmedAt = &now
	for name, load := range map[string]shipments.Shipment{"due now": early, "delivered": delivered, "with no date": undated} {
		if Track(load, abay, "", now).Late {
			t.Errorf("a load %s is late", name)
		}
	}
	if !Track(delivered, abay, "", now).Confirmed {
		t.Error("the receiver's confirmation doesn't show")
	}

	// A town that we don't know has a name and no place.
	unknown := loadThatIs(shipments.StatusAssigned)
	unknown.OriginCity, unknown.DestinationCity = new("Nowhere at all"), nil
	got = Track(unknown, abay, "", now)
	if got.Origin.Name != "Nowhere at all" || got.Origin.Lat != nil || got.Destination.Lat != nil {
		t.Errorf("from %+v to %+v", got.Origin, got.Destination)
	}
}

func TestSteps(t *testing.T) {
	steps := stepsTo(shipments.StatusArrived, text.English)
	if !steps[3].Current || !steps[2].Done || steps[2].Current || steps[4].Done {
		t.Errorf("an arrived load's steps are %+v", steps)
	}
	if steps[0].Code != "booked" || steps[0].Label != "Booked" {
		t.Errorf("the first step is %+v", steps[0])
	}
	for _, s := range stepsTo(shipments.StatusCancelled, text.English) {
		if s.Done || s.Current {
			t.Error("a cancelled load has no progress")
		}
	}
	for _, status := range []string{
		shipments.StatusPending, shipments.StatusAssigned, shipments.StatusInTransit, shipments.StatusDelayed,
		shipments.StatusIssue, shipments.StatusArrived, shipments.StatusDelivered, shipments.StatusCancelled,
	} {
		current := slices.ContainsFunc(stepsTo(status, text.English), func(s Step) bool { return s.Current })
		if current == (status == shipments.StatusCancelled) {
			t.Errorf("%s is at a step: %v", status, current)
		}
	}
}

func TestSeenAt(t *testing.T) {
	for _, c := range []struct {
		lat, lng float64
		want     Position
		km       bool
	}{
		// Rounded, so that it isn't the exact place.
		{8.5432, 39.2701, Position{Near: "near Adama", Lat: 8.55, Lng: 39.25}, false},
		{8.85, 39.6, Position{Near: "50 km from Adama", Lat: 8.85, Lng: 39.6}, true},
		{5.5, 45.9, Position{Near: "on the road", Lat: 5.5, Lng: 45.9}, true},
	} {
		got := Track(loadThatIs(shipments.StatusInTransit), abay, text.English, now)
		got.SeenAt(c.lat, c.lng, now)
		c.want.At = now
		if !reflect.DeepEqual(*got.Seen, c.want) || got.KmLeft > 0 != c.km {
			t.Errorf("at %v, %v: %+v with %d km left, want %+v", c.lat, c.lng, *got.Seen, got.KmLeft, c.want)
		}
	}
	nowhere := loadThatIs(shipments.StatusInTransit)
	nowhere.DestinationCity = nil
	got := Track(nowhere, abay, text.English, now)
	if got.SeenAt(9, 39.5, now); got.Seen == nil || got.KmLeft != 0 {
		t.Errorf("bound for a place we don't know, it has %d km left", got.KmLeft)
	}
}

// The updates name no one and no exact place, and date the steps that they began: the
// first time, for a load that set off twice.
func TestTell(t *testing.T) {
	event := func(hours int, kind, to, reason string) shipments.PublicEvent {
		e := shipments.PublicEvent{EventType: kind, OccurredAt: now.Add(time.Duration(hours) * time.Hour), Latitude: new(8.5432), Longitude: new(39.2701)}
		if to != "" {
			e.ToStatus = &to
		}
		if reason != "" {
			e.Reason = &reason
		}
		return e
	}
	got := Track(loadThatIs(shipments.StatusDelivered), abay, text.English, now)
	got.Tell([]shipments.PublicEvent{
		event(0, "created", "", ""),
		event(1, "assigned", "", ""),
		event(1, "note", "", ""),
		event(2, "status_changed", shipments.StatusInTransit, ""),
		event(3, "status_changed", shipments.StatusDelayed, "breakdown"),
		event(4, "status_updated", shipments.StatusInTransit, ""),
		event(5, "status_changed", shipments.StatusArrived, ""),
		event(6, "status_changed", shipments.StatusDelivered, ""),
		event(7, "customer_confirmed", "", ""),
	})
	var codes []string
	for _, u := range got.Updates {
		codes = append(codes, u.Code)
	}
	want := []string{"booked", "assigned", "in_transit", "delayed", "in_transit", "arrived", "delivered", "confirmed"}
	if !slices.Equal(codes, want) {
		t.Fatalf("the updates are %v, want %v", codes, want)
	}
	if u := got.Updates[0]; u.Label != text.T(text.English, "event.booked") || !u.At.Equal(now) || u.Detail != "" {
		t.Errorf("the first update is %+v", u)
	}
	if u := got.Updates[3]; u.Label != text.Status(text.English, "delayed") || u.Detail != text.Reason(text.English, "breakdown")+" · near Adama" {
		t.Errorf("the delay is %+v", u)
	}
	if u := got.Updates[6]; u.Detail != "" {
		t.Errorf("where it was delivered is the customer's address, not for the page: %q", u.Detail)
	}
	for i, hours := range []int{0, 1, 2, 5, 6} {
		if s := got.Steps[i]; s.At == nil || !s.At.Equal(now.Add(time.Duration(hours)*time.Hour)) {
			t.Errorf("%s was reached at %v, want %d hours after booking", s.Code, s.At, hours)
		}
	}

	// A cancelled load says whom to ask, and one that went back is at the step it
	// went back to.
	got = Track(loadThatIs(shipments.StatusCancelled), abay, text.English, now)
	got.Tell([]shipments.PublicEvent{event(8, "status_changed", shipments.StatusCancelled, "")})
	if u := got.Updates[0]; u.Detail != "Contact Abay Freight for details · near Adama" {
		t.Errorf("a cancelled load's detail is %q", u.Detail)
	}
	got = Track(loadThatIs(shipments.StatusAssigned), abay, text.English, now)
	got.Tell([]shipments.PublicEvent{event(2, "status_changed", shipments.StatusInTransit, "")})
	if got.Steps[2].At != nil {
		t.Error("a load back in the yard is on its way")
	}
}
