package domain

import (
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// today is an afternoon where the companies are, whose date in UTC is the
// same.
var today = time.Date(2026, time.November, 19, 15, 0, 0, 0, time.FixedZone("EAT", 3*60*60))

func TestStateOn(t *testing.T) {
	for _, tt := range []struct {
		name   string
		until  *time.Time
		want   PaperState
		urgent bool
	}{
		{"not recorded", nil, PaperNone, false},
		{"until yesterday", dayOn(2026, time.November, 18), PaperLapsed, true},
		{"until today", dayOn(2026, time.November, 19), PaperDue, true},
		{"thirty days to go", dayOn(2026, time.December, 19), PaperDue, true},
		{"thirty-one days to go", dayOn(2026, time.December, 20), PaperValid, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := StateOn(tt.until, today)
			if got != tt.want || got.Urgent() != tt.urgent {
				t.Errorf("got %q, urgent %v; want %q, %v", got, got.Urgent(), tt.want, tt.urgent)
			}
		})
	}
}

// TestStateOnJustPastMidnight: the day is the one where the companies are,
// though it is still the day before in UTC.
func TestStateOnJustPastMidnight(t *testing.T) {
	now := time.Date(2026, time.November, 20, 0, 30, 0, 0, today.Location())
	if got := StateOn(dayOn(2026, time.November, 19), now); got != PaperLapsed {
		t.Errorf("got %q, want %q", got, PaperLapsed)
	}
}

func TestMayDrive(t *testing.T) {
	if err := MayDrive("Abebe", dayOn(2026, time.November, 19), today); err != nil {
		t.Errorf("on the licence's last day: %v", err)
	}
	if err := MayDrive("Abebe", nil, today); err != nil {
		t.Errorf("with no licence recorded: %v", err)
	}
	err := MayDrive("Abebe", dayOn(2026, time.November, 18), today)
	e, ok := apperror.As(err)
	const want = "Abebe's driving licence ran out on 18 Nov 2026. Record the renewed licence on their page before giving them a trip."
	if !ok || e.Field != "driver_id" || e.Message != want {
		t.Errorf("the day after: %v", err)
	}
}

func TestRemind(t *testing.T) {
	soon, gone := *dayOn(2026, time.December, 2), *dayOn(2026, time.November, 2)
	for _, tt := range []struct {
		paper Paper
		whose string
		until time.Time
		want  Reminder
	}{
		{Licence, "Abebe", soon, Reminder{Message: "Abebe's driving licence runs out on 2 Dec 2026. After that they can't be given trips.", Episode: "2026-12-02"}},
		{Licence, "Abebe", gone, Reminder{Message: "Abebe's driving licence ran out on 2 Nov 2026. They can't be given trips until the renewed one is recorded.", Episode: "2026-11-02/lapsed", Lapsed: true}},
		{Insurance, "3-A12345 AA", soon, Reminder{Message: "The insurance on 3-A12345 AA runs out on 2 Dec 2026.", Episode: "2026-12-02"}},
		{Insurance, "3-A12345 AA", gone, Reminder{Message: "The insurance on 3-A12345 AA ran out on 2 Nov 2026.", Episode: "2026-11-02/lapsed", Lapsed: true}},
		{Inspection, "3-A12345 AA", soon, Reminder{Message: "The annual inspection (ቦሎ) of 3-A12345 AA is due on 2 Dec 2026.", Episode: "2026-12-02"}},
		{Inspection, "3-A12345 AA", gone, Reminder{Message: "The annual inspection (ቦሎ) of 3-A12345 AA was due on 2 Nov 2026.", Episode: "2026-11-02/lapsed", Lapsed: true}},
	} {
		if got := Remind(tt.paper, tt.whose, tt.until, today); got != tt.want {
			t.Errorf("%s until %s:\n got %+v\nwant %+v", tt.paper, FormatDay(&tt.until), got, tt.want)
		}
	}
}

func TestParseDay(t *testing.T) {
	if got, err := ParseDay("day", "it ends", "  "); got != nil || err != nil {
		t.Errorf("empty: %v, %v", got, err)
	}
	if got, err := ParseDay("day", "it ends", " 2026-12-02 "); err != nil || FormatDay(got) != "2 Dec 2026" {
		t.Errorf("a day: %v, %v", got, err)
	}
	for _, s := range []string{"2026-13-02", "2101-01-01", "tomorrow"} {
		_, err := ParseDay("day", "it ends", s)
		if e, ok := apperror.As(err); !ok || e.Field != "day" || e.Message != "Enter the date it ends as a day, month and year." {
			t.Errorf("%s: %v", s, err)
		}
	}
	if FormatDay(nil) != "" {
		t.Errorf("no day: %q", FormatDay(nil))
	}
}
