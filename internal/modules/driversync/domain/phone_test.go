package domain

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// What a phone says is kept within bounds, and never refused.
func TestDeviceBounded(t *testing.T) {
	long, year := strings.Repeat("ሀ", 500), 365*24*time.Hour
	ago, ancient := now.Add(-time.Hour), time.Unix(0, 0)
	for name, c := range map[string]struct{ said, want Device }{
		"what can be": {
			Device{
				ID: "a", App: App{PlatformAndroid, "1.2.0", "7"}, Battery: new(100), Pending: new(0), StorageKB: new(9),
				ClockOffset: new(time.Minute), Health: Health{Location: LocationWhileUsing, LastFixAt: &ago, OldestWaitingAt: &ago},
			},
			Device{
				ID: "a", App: App{PlatformAndroid, "1.2.0", "7"}, Battery: new(100), Pending: new(0), StorageKB: new(9),
				ClockOffset: new(time.Minute), Health: Health{Location: LocationWhileUsing, LastFixAt: &ago, OldestWaitingAt: &ago},
			},
		},
		"what can't": {
			Device{
				ID: long, App: App{"symbian", long, long}, Battery: new(101), Pending: new(-1), StorageKB: new(1 << 40),
				ClockOffset: new(-2 * year),
				Health: Health{
					Model: long, OSVersion: long, Location: "sometimes", LastFixAt: &ancient, OldestWaitingAt: new(now.AddDate(300, 0, 0)),
					PositionsWaiting: new(-1), DataTodayKB: new(1 << 40),
				},
			},
			Device{
				ID: long[:300], App: App{PlatformPWA, long[:120], long[:120]}, StorageKB: new(math.MaxInt32), ClockOffset: new(-year),
				Health: Health{Model: long[:240], OSVersion: long[:120], DataTodayKB: new(math.MaxInt32)},
			},
		},
		"nothing": {Device{Battery: new(-1), ClockOffset: new(2 * year)}, Device{App: App{Platform: PlatformPWA}, ClockOffset: &year}},
	} {
		if got := c.said.Bounded(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
	for _, p := range []string{PlatformAndroid, PlatformIOS} {
		if got := (App{Platform: p}).Bounded().Platform; got != p {
			t.Errorf("%s is kept as %s", p, got)
		}
	}
}

func TestReportCheck(t *testing.T) {
	if err := (Report{Log: make([]LogLine, 2000)}).Check(); err != nil {
		t.Errorf("a report of 2,000 lines: %v", err)
	}
	err := Report{Log: make([]LogLine, 2001)}.Check()
	if e, ok := errors.AsType[*apperror.Error](err); !ok || e.Kind != apperror.KindInvalid || e.Field != "log" {
		t.Errorf("a report of 2,001 lines: %v", err)
	}
}
