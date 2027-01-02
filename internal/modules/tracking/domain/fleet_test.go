package domain

import (
	"slices"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/driversync"
)

// A driver is as reachable as their phone was lately, whether it synced then or was seen
// then: a tracking worker may store positions of a phone that synced a while ago.
func TestConnection(t *testing.T) {
	ago := func(d time.Duration) *time.Time { return new(now.Add(-d)) }
	for name, c := range map[string]struct {
		seen   time.Time
		synced *time.Time
		want   driversync.Connection
	}{
		"never synced":        {*ago(time.Minute), nil, driversync.Live},
		"synced since":        {*ago(5 * time.Hour), ago(time.Minute), driversync.Live},
		"synced before":       {*ago(time.Hour), ago(5 * time.Hour), driversync.Stale},
		"neither for a while": {*ago(5 * time.Hour), ago(6 * time.Hour), driversync.Offline},
	} {
		if got := (Driver{At: c.seen, SyncedAt: c.synced}).Connection(now); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

func TestRegions(t *testing.T) {
	addis := Place{Lat: new(9.03), Lng: new(38.74)}
	adama := Place{Lat: new(8.54), Lng: new(39.27)}
	mojo := Place{Lat: new(8.5833), Lng: new(39.1167)}
	desert := Place{Lat: new(5.0), Lng: new(47.5)} // farther than 150 km from any town
	for name, c := range map[string]struct {
		from, to Place
		want     []string
	}{
		"of both ends":        {addis, adama, []string{"Addis Ababa", "Oromia"}},
		"the same twice":      {mojo, adama, []string{"Oromia"}},
		"one that isn't told": {Place{Lat: new(9.03)}, adama, []string{"Oromia"}},
		"far from any town":   {desert, desert, []string{}},
	} {
		if got := (Load{From: c.from, To: c.to}).Regions(); got == nil || !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
	if got := (Driver{Lat: 8.54, Lng: 39.27}).Region(); got != "Oromia" {
		t.Errorf("a driver at Adama is in %q", got)
	}
}

func TestLate(t *testing.T) {
	if (Load{}).Late(now) || (Load{Due: &now}).Late(now) || !(Load{Due: &now}).Late(now.Add(time.Second)) {
		t.Error("a load isn't late from just after it was due")
	}
}
