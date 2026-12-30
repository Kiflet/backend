package domain

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestChoices(t *testing.T) {
	mixed := slices.Clone(problems)
	slices.Reverse(mixed)
	for _, c := range []struct {
		types []string
		want  string
	}{
		{nil, "none"}, {[]string{}, "none"}, {Types, "all"}, {problems, "problems"}, {mixed, "problems"},
		{problems[1:], "own"}, {[]string{Delivered}, "own"}, {append([]string{Delivered}, problems[1:]...), "own"},
	} {
		if got := ChoiceOf(c.types); got != c.want {
			t.Errorf("%v is %s, want %s", c.types, got, c.want)
		}
	}
	own := []string{Delivered}
	for choice, want := range map[string][]string{"all": Types, "problems": problems, "none": {}, "own": own, "": own} {
		got, err := TypesOf(choice, own)
		if err != nil || got == nil || !slices.Equal(got, want) {
			t.Errorf("%q is %v, %v", choice, got, err)
		}
	}
	_, err := TypesOf("some", own)
	if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Kind != apperror.KindInvalid || e.Field != "channel" ||
		e.Message != "Choose how each person gets alerts." {
		t.Errorf("a choice there isn't: %v", err)
	}
}

func TestKnown(t *testing.T) {
	if got := Known([]string{Delivered, "gone", IssueReported, Delivered}); !slices.Equal(got, []string{IssueReported, Delivered}) {
		t.Errorf("%v", got)
	}
	if got := Known(nil); got == nil || len(got) != 0 {
		t.Errorf("none is %v, not an empty list", got)
	}
}

func TestCopies(t *testing.T) {
	const site = "https://kiflet.example"
	load, driver, truck := uuid.New(), uuid.New(), uuid.New()
	message := strings.Repeat("ሀ", 300)
	for page, a := range map[string]Alert{
		"/app/shipments/" + load.String(): {ShipmentID: load, DriverID: driver, VehicleID: truck},
		"/app/vehicles/" + truck.String(): {VehicleID: truck, DriverID: driver},
		"/app/drivers/" + driver.String(): {DriverID: driver},
		"/app/alerts":                     {},
	} {
		a.Type, a.Message = LongStop, message
		subject, paragraphs := a.Email("Kiflet", site)
		if subject != "Long stop: "+strings.Repeat("ሀ", 80) || !slices.Equal(paragraphs, []string{
			message, "Open it in Kiflet: " + site + page,
			"You get this because you chose to have these alerts emailed. Change that under Account in Kiflet.",
		}) {
			t.Errorf("the email: %q, %q", subject, paragraphs)
		}
		want := "Long stop: " + strings.Repeat("ሀ", 220)
		if a.ShipmentID != uuid.Nil {
			want += " " + site + page
		}
		if got := a.Text(site); got != want {
			t.Errorf("the text: %q", got)
		}
	}
}

func TestCustomer(t *testing.T) {
	sara := Customer{Name: "Sara", Phone: "0911000001"}
	for kind, want := range map[string]bool{
		CustomerIssue: true, ETAExceeded: true, DelayReported: true, IssueReported: true, LongStop: true,
		DriverOffline: false, Delivered: false, DeliveryHeld: false,
	} {
		got := Listed{Type: kind, Load: &Load{Customer: sara}}.Customer()
		if (got != nil) != want || want && *got != sara {
			t.Errorf("%s: %+v", kind, got)
		}
	}
	if got := (Listed{Type: LongStop}).Customer(); got != nil {
		t.Errorf("of no load: %+v", got)
	}
}

func TestRules(t *testing.T) {
	if err := DefaultRules.Check(); err != nil {
		t.Errorf("the ones a company starts with: %v", err)
	}
	set := map[string]func(*Rules, int){
		"late_minutes":    func(r *Rules, v int) { r.LateMinutes = v },
		"offline_minutes": func(r *Rules, v int) { r.OfflineMinutes = v },
		"stop_minutes":    func(r *Rules, v int) { r.StopMinutes = v },
		"route_km":        func(r *Rules, v int) { r.RouteKm = v },
	}
	if len(set) != len(Limits) {
		t.Errorf("%d limits", len(Limits))
	}
	for _, l := range Limits {
		for v, ok := range map[int]bool{l.Min - 1: false, l.Min: true, l.Max: true, l.Max + 1: false} {
			r := DefaultRules
			set[l.Field](&r, v)
			err := r.Check()
			if e, refused := errors.AsType[*apperror.Error](err); refused == ok || refused && (e.Field != l.Field || e.Message == "") {
				t.Errorf("%s at %d: %v", l.Field, v, err)
			}
		}
	}
	quiet := DefaultRules
	quiet.ProblemsOn = false
	if quiet.Allow(IssueReported) || quiet.Allow(DelayReported) || !quiet.Allow(LongStop) || !DefaultRules.Allow(IssueReported) {
		t.Error("what a driver reports goes by the company's rule, and nothing else does")
	}
}
