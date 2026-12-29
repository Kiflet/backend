package http

import (
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/platform/api"
)

func TestPhoneFacts(t *testing.T) {
	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	yes, no, four, kb := true, false, 4, 1536
	fix, oldest := now.Add(-20*time.Minute), now.Add(-3*time.Hour)

	// The PWA says nothing of the phone, and nothing is made up for it.
	pwa := driversync.Device{App: driversync.App{Platform: driversync.PlatformPWA, Version: "a1b2"}}
	if got := phoneFacts([]driversync.Device{pwa}, now); len(got) != 1 || got[0].Value != "In the browser, version a1b2" {
		t.Errorf("the PWA: %v", got)
	}

	bad := driversync.Device{
		App: driversync.App{Platform: driversync.PlatformAndroid, Version: "1.2.0"},
		Health: driversync.Health{
			Model: "Tecno Spark 10", OSVersion: "Android 13", Location: driversync.LocationDenied, Precise: &no,
			Recording: &no, LastFixAt: &fix, PositionsWaiting: &four, OldestWaitingAt: &oldest,
			Notifications: &no, BatteryExempt: &no, DataTodayKB: &kb,
		},
	}
	want := []api.PhoneFact{
		{Name: "App", Value: "Kiflet for Android, version 1.2.0"},
		{Name: "Phone", Value: "Tecno Spark 10, Android 13"},
		{Name: "Recording the trip", Value: "Not now, last position 20 min ago", Warn: true},
		{Name: "Location", Value: "Not allowed on the phone", Warn: true},
		{Name: "Positions waiting", Value: "4, the oldest from 3 h ago"},
		{Name: "Notifications", Value: "Not allowed on the phone", Warn: true},
		{Name: "Battery saving", Value: "The phone may stop Kiflet to save battery", Warn: true},
		{Name: "Data used today", Value: "1.5 MB"},
		{Name: "Other phones", Value: "1, the last used 3 h ago"},
	}
	got := phoneFacts([]driversync.Device{bad, {LastSyncAt: oldest}}, now)
	if len(got) != len(want) {
		t.Fatalf("%d facts, want %d: %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("fact %d: %v, want %v", i, got[i], want[i])
		}
	}

	// Not recording because the driver turned sharing off is their choice.
	bad.TrackingPaused = true
	if got := phoneFacts([]driversync.Device{bad}, now); got[2].Warn {
		t.Error("a driver not sharing their location is shown as a fault")
	}
	good := driversync.Device{Health: driversync.Health{Location: driversync.LocationAlways, Precise: &yes, Recording: &yes, Notifications: &yes, BatteryExempt: &yes}}
	for _, f := range phoneFacts([]driversync.Device{good}, now) {
		if f.Warn {
			t.Errorf("a phone with nothing wrong: %v", f)
		}
	}
}

func TestAgo(t *testing.T) {
	const day = 24 * time.Hour
	for d, want := range map[time.Duration]string{
		30 * time.Second: "just now", time.Minute: "1 min ago", 59 * time.Minute: "59 min ago", 5 * time.Hour: "5 h ago",
		day: "yesterday", 2*day - time.Second: "yesterday", 2 * day: "2 days ago", 59 * day: "59 days ago", 95 * day: "3 months ago",
	} {
		if got := ago(d); got != want {
			t.Errorf("%s: %q, want %q", d, got, want)
		}
	}
}
