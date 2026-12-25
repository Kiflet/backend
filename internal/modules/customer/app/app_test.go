package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/modules/customer"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/text"
)

func TestSteps(t *testing.T) {
	s := steps(text.English, shipments.StatusArrived)
	if !s[3].Current || !s[2].Done || s[2].Current || s[4].Done {
		t.Errorf("arrived steps = %+v", s)
	}
	if s[0].Code != customer.StepBooked || s[0].Label != "Booked" {
		t.Errorf("the first step is %+v", s[0])
	}
	for _, s := range steps(text.English, shipments.StatusCancelled) {
		if s.Done || s.Current {
			t.Error("a cancelled load has no progress")
		}
	}
	// Every status a load can be in is at a stage, or cancelled.
	for _, st := range []string{shipments.StatusPending, shipments.StatusAssigned, shipments.StatusInTransit, shipments.StatusDelayed, shipments.StatusIssue, shipments.StatusArrived, shipments.StatusDelivered} {
		if !slices.ContainsFunc(steps(text.English, st), func(s customer.Step) bool { return s.Current }) {
			t.Errorf("%s is at no stage", st)
		}
	}
}

func TestRoughlyHidesTheExactPlace(t *testing.T) {
	p := roughly(text.English, Fix{Lat: 8.5432, Lng: 39.2701, At: time.Now()})
	if p.Near != "near Adama" {
		t.Errorf("near = %q, want %q", p.Near, "near Adama")
	}
	if p.Lat != 8.55 || p.Lng != 39.25 {
		t.Errorf("the position is %v, %v, want it rounded to 0.05 degrees", p.Lat, p.Lng)
	}
}

// The updates name no one and no exact place, and date the stages they
// began: the first time, for a load that set off twice.
func TestUpdates(t *testing.T) {
	at := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	event := func(kind, to, reason string, hours int) shipments.PublicEvent {
		lat, lng := 8.5432, 39.2701
		e := shipments.PublicEvent{EventType: kind, OccurredAt: pgtype.Timestamptz{Time: at.Add(time.Duration(hours) * time.Hour), Valid: true}, Latitude: &lat, Longitude: &lng}
		if to != "" {
			e.ToStatus = &to
		}
		if reason != "" {
			e.Reason = &reason
		}
		return e
	}
	s := steps(text.English, shipments.StatusDelivered)
	var got []customer.Update
	for _, e := range []shipments.PublicEvent{
		event("created", "", "", 0),
		event("assigned", "", "", 1),
		event("note", "", "", 1),
		event("status_changed", shipments.StatusInTransit, "", 2),
		event("status_changed", shipments.StatusDelayed, "breakdown", 3),
		event("status_changed", shipments.StatusInTransit, "", 4),
		event("status_changed", shipments.StatusArrived, "", 5),
		event("status_changed", shipments.StatusDelivered, "", 6),
		event("customer_confirmed", "", "", 7),
	} {
		if u, ok := update(text.English, "Abay Freight", e); ok {
			got = append(got, u)
			reach(s, u)
		}
	}
	var codes []string
	for _, u := range got {
		codes = append(codes, u.Code)
	}
	if want := []string{"booked", "assigned", "in_transit", "delayed", "in_transit", "arrived", "delivered", "confirmed"}; !slices.Equal(codes, want) {
		t.Fatalf("the updates are %v, want %v", codes, want)
	}
	if d := got[3].Detail; d != text.Reason(text.English, "breakdown")+" · near Adama" {
		t.Errorf("the delay's detail is %q", d)
	}
	if d := got[6].Detail; d != "" {
		t.Errorf("where it was delivered is the customer's address, not for the page: %q", d)
	}
	for i, want := range []int{0, 1, 2, 5, 6} {
		if s[i].At == nil || !s[i].At.Equal(at.Add(time.Duration(want)*time.Hour)) {
			t.Errorf("%s was reached at %v, want %d hours after booking", s[i].Code, s[i].At, want)
		}
	}
	if u, _ := update(text.English, "Abay Freight", event("status_changed", shipments.StatusCancelled, "", 8)); u.Detail != "Contact Abay Freight for details · near Adama" {
		t.Errorf("a cancelled load's detail is %q", u.Detail)
	}
}

// The token of a verified phone is good for half an hour, for that phone
// only, and can't be made up.
func TestLookupToken(t *testing.T) {
	now := time.Date(2026, 12, 25, 6, 0, 0, 0, time.UTC)
	checked := ""
	s := New(Deps{
		Sign: func(v string) string { return "signed(" + v + ")" }, Now: func() time.Time { return now },
		CheckCode: func(_ context.Context, phone, code string) error {
			checked = phone + " " + code
			return nil
		},
	})
	token, err := s.VerifyCode(context.Background(), "0911 23 45 67", " 123456 ")
	if err != nil || checked != "0911234567 123456" {
		t.Fatalf("verify: %v, checked %q", err, checked)
	}
	if p, ok := s.Phone(token); !ok || p != "0911234567" {
		t.Errorf("the token is for %q, %v", p, ok)
	}
	for _, bad := range []string{"", "x", token + "0", "0922000000" + token[len("0911234567"):], "0911234567.99999999999." + "signed(x)"} {
		if p, ok := s.Phone(bad); ok {
			t.Errorf("%q passes for %q", bad, p)
		}
	}
	now = now.Add(customer.LookupTTL + time.Second)
	if _, ok := s.Phone(token); ok {
		t.Error("the token still works after half an hour")
	}
	if _, err := s.VerifyCode(context.Background(), "12", "123456"); err != customer.ErrPhone {
		t.Errorf("a number that isn't one: %v", err)
	}
}

func TestActions(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		d    customer.Delivery
		want []string
	}{
		{customer.Delivery{Status: shipments.StatusDelivered}, []string{"confirm", "report_problem"}},
		{customer.Delivery{Status: shipments.StatusDelivered, Problem: "Two bags torn"}, []string{"confirm", "report_problem"}},
		{customer.Delivery{Status: shipments.StatusDelivered, ConfirmedAt: &now}, []string{"report_problem"}},
		{customer.Delivery{Status: shipments.StatusArrived}, []string{}},
	} {
		if got := c.d.Actions(); !slices.Equal(got, c.want) {
			t.Errorf("%s, confirmed %v: %v, want %v", c.d.Status, c.d.ConfirmedAt != nil, got, c.want)
		}
	}
}

func TestCut(t *testing.T) {
	if got := cut("ሁለት ከረጢት", 4); got != "ሁለት " {
		t.Errorf("cut to four letters: %q", got)
	}
}
