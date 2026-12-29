package domain

import (
	"maps"
	"slices"
	"testing"
	"time"
)

func TestDriverGroup(t *testing.T) {
	for _, tt := range []struct {
		name   string
		driver ListedDriver
		want   DriverGroup
	}{
		{"deactivated with loads", ListedDriver{Loads: 2, OnDuty: true}, DriverInactive},
		{"off duty with a load", ListedDriver{Active: true, Loads: 1}, DriverOnTrip},
		{"on duty", ListedDriver{Active: true, OnDuty: true}, DriverAvailable},
		{"off duty", ListedDriver{Active: true}, DriverOffDuty},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.driver.Group()
			if got != tt.want || !slices.Contains(DriverTabs(), Tab(got)) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLastSeen(t *testing.T) {
	now := time.Date(2026, 12, 29, 9, 30, 0, 0, time.UTC)
	adama := func(ago time.Duration, north float64) ListedDriver {
		return ListedDriver{Position: &DriverPosition{Lat: 8.54 + north, Lng: 39.27, At: now.Add(-ago)}}
	}
	if got := (ListedDriver{}).LastSeen(now); got != nil {
		t.Errorf("never seen: %+v", got)
	}
	if got := adama(7*24*time.Hour, 0).LastSeen(now); got != nil {
		t.Errorf("seen a week ago: %+v", got)
	}
	if got := adama(time.Hour, 0).LastSeen(now); got == nil || got.Town != "Adama" || !got.Inside || !got.At.Equal(now.Add(-time.Hour)) {
		t.Errorf("in Adama: %+v", got)
	}
	if got := adama(7*24*time.Hour-time.Second, 0.05).LastSeen(now); got == nil || got.Town != "Adama" || got.Inside {
		t.Errorf("five kilometres out of it, a week ago but for a second: %+v", got)
	}
}

func TestLastSync(t *testing.T) {
	if got := (ListedDriver{}).LastSyncAt(); got != nil {
		t.Errorf("a driver who never signed in: %v", got)
	}
	at := time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
	if got := (ListedDriver{App: &DriverApp{LastSyncAt: at}}).LastSyncAt(); got == nil || !got.Equal(at) {
		t.Errorf("got %v, want %v", got, at)
	}
}

func TestListDrivers(t *testing.T) {
	today := time.Date(2026, 11, 19, 15, 0, 0, 0, time.UTC)
	all := []ListedDriver{
		{Name: "Abebe", Active: true, Loads: 1, LicenceUntil: dayOn(2026, time.December, 2)},
		{Name: "Bekele", Active: true, OnDuty: true, LicenceUntil: dayOn(2026, time.November, 1)},
		{Name: "Chala", Active: true, LicenceUntil: dayOn(2028, time.January, 1)},
		{Name: "Desta", Active: true},
		{Name: "Eyasu", LicenceUntil: dayOn(2020, time.January, 1)},
	}
	names := func(drivers []ListedDriver) []string {
		out := []string{}
		for _, d := range drivers {
			out = append(out, d.Name)
		}
		return out
	}
	count := map[Tab]int{TabAll: 4, Tab(DriverOnTrip): 1, Tab(DriverAvailable): 1, Tab(DriverOffDuty): 2, Tab(DriverInactive): 1}
	for tab, want := range map[Tab][]string{
		TabAll:               {"Abebe", "Bekele", "Chala", "Desta"},
		Tab(DriverOnTrip):    {"Abebe"},
		Tab(DriverAvailable): {"Bekele"},
		Tab(DriverOffDuty):   {"Chala", "Desta"},
		Tab(DriverInactive):  {"Eyasu"},
	} {
		got := ListDrivers(all, tab, today)
		if shown := names(got.Shown); !slices.Equal(shown, want) {
			t.Errorf("tab %s shows %q, want %q", tab, shown, want)
		}
		if !maps.Equal(got.Count, count) {
			t.Errorf("tab %s: counts %v, want %v", tab, got.Count, count)
		}
		// Those who left need no licence, and the first to run out is first.
		if due := names(got.LicencesDue); !slices.Equal(due, []string{"Bekele", "Abebe"}) {
			t.Errorf("tab %s: licences due %q", tab, due)
		}
	}
}
