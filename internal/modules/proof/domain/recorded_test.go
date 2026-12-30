package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

var now = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)

func TestTidy(t *testing.T) {
	before := now.Add(-3 * time.Hour)
	for name, c := range map[string]struct{ said, want Recorded }{
		"all of it": {
			Recorded{ReceivedBy: " Hana Girma ", ReceivedByPhone: "+251 911 234567", Notes: " Gate 4\n", AwayBecause: " gps_inaccurate ", At: before},
			Recorded{ReceivedBy: "Hana Girma", ReceivedByPhone: "0911234567", Notes: "Gate 4", AwayBecause: "gps_inaccurate", At: before},
		},
		"no more than a name": {Recorded{ReceivedBy: "Hana"}, Recorded{ReceivedBy: "Hana", At: now}},
		"a clock ahead":       {Recorded{ReceivedBy: "Hana", At: now.Add(time.Minute)}, Recorded{ReceivedBy: "Hana", At: now}},
		// A slip in what isn't needed is no reason to refuse it.
		"half a number":      {Recorded{ReceivedBy: "Hana", ReceivedByPhone: "0911 22"}, Recorded{ReceivedBy: "Hana", At: now}},
		"words for a number": {Recorded{ReceivedBy: "Hana", ReceivedByPhone: "ask Abebe"}, Recorded{ReceivedBy: "Hana", At: now}},
		"an unknown reason":  {Recorded{ReceivedBy: "Hana", AwayBecause: "teleported"}, Recorded{ReceivedBy: "Hana", AwayBecause: "other", At: now}},
		"a long note":        {Recorded{ReceivedBy: "Hana", Notes: strings.Repeat("ሀ", 1100)}, Recorded{ReceivedBy: "Hana", Notes: strings.Repeat("ሀ", 1000), At: now}},
		"the longest name":   {Recorded{ReceivedBy: strings.Repeat("ሀ", 120)}, Recorded{ReceivedBy: strings.Repeat("ሀ", 120), At: now}},
	} {
		got, err := c.said.Tidy(now)
		if err != nil || got.ReceivedBy != c.want.ReceivedBy || got.ReceivedByPhone != c.want.ReceivedByPhone ||
			got.Notes != c.want.Notes || got.AwayBecause != c.want.AwayBecause || !got.At.Equal(c.want.At) {
			t.Errorf("%s: %+v, %v; want %+v", name, got, err, c.want)
		}
	}
	for name, by := range map[string]string{"no one": " ", "too long": strings.Repeat("ሀ", 121)} {
		_, err := Recorded{ReceivedBy: by}.Tidy(now)
		if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindInvalid || e.Field != "recipient_name" {
			t.Errorf("%s: %v", name, err)
		}
	}
}
