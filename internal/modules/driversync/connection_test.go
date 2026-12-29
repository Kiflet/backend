package driversync

import (
	"slices"
	"testing"
	"time"
)

func TestConnectionAt(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name string
		last *time.Time
		want Connection
	}{
		{"never", nil, Never},
		{"no time", new(time.Time), Never},
		{"a clock ahead of ours", new(now.Add(time.Minute)), Live},
		{"fifteen minutes", new(now.Add(-15 * time.Minute)), Live},
		{"a little more", new(now.Add(-15*time.Minute - time.Second)), Stale},
		{"four hours", new(now.Add(-4 * time.Hour)), Stale},
		{"a little more than that", new(now.Add(-4*time.Hour - time.Second)), Offline},
	} {
		if got := ConnectionAt(tt.last, now); got != tt.want || !slices.Contains(Connections, got) {
			t.Errorf("%s: %q, want %q", tt.name, got, tt.want)
		}
	}
}
