package domain

import (
	"testing"
	"time"
)

var now = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)

func TestClock(t *testing.T) {
	at := func(ago time.Duration) time.Time { return now.Add(-ago) }
	for name, c := range map[string]struct {
		says          *time.Time
		arrived, move time.Time
		want          time.Time
	}{
		"a right clock":                              {new(at(0)), at(0), at(time.Hour), at(time.Hour)},
		"a clock an hour slow":                       {new(at(time.Hour)), at(0), at(90 * time.Minute), at(30 * time.Minute)},
		"an hour fast":                               {new(at(-time.Hour)), at(0), at(-30 * time.Minute), at(30 * time.Minute)},
		"a slow upload isn't a slow clock":           {new(at(5 * time.Minute)), at(5 * time.Minute), at(time.Hour), at(time.Hour)},
		"but one of over ten minutes isn't believed": {new(at(20 * time.Minute)), at(20 * time.Minute), at(time.Hour), at(40 * time.Minute)},
		"nor one that hasn't arrived yet":            {new(at(0)), at(-time.Minute), at(time.Hour), at(time.Hour)},
		"nor one that didn't say when it did":        {new(at(time.Minute)), time.Time{}, at(time.Hour), at(59 * time.Minute)},
		"a phone that doesn't say":                   {nil, at(0), at(time.Hour), at(time.Hour)},
		"a move that didn't":                         {new(at(time.Hour)), at(0), time.Time{}, now},
		"a move that hasn't happened yet":            {new(at(0)), at(0), at(-time.Minute), now},
	} {
		if got := ClockOf(c.says, c.arrived, now).When(c.move); !got.Equal(c.want) {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if ClockOf(nil, now, now).Offset != nil {
		t.Error("a phone that doesn't say what time it has isn't known to be right")
	}
}
