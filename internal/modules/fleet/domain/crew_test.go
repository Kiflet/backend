package domain

import (
	"slices"
	"testing"
	"time"
)

func TestCrewOf(t *testing.T) {
	today := time.Date(2026, time.December, 30, 9, 30, 0, 0, time.UTC)
	heard := func(ago time.Duration) *DriverApp { return &DriverApp{LastSyncAt: today.Add(-ago)} }
	got := CrewOf([]ListedDriver{
		{Name: "Abebe", Active: true, OnDuty: true},
		{Name: "Bekele", Active: true, OnDuty: true, App: heard(time.Hour)},
		{Name: "Chala", Active: true, OnDuty: true, App: heard(time.Minute), LicenceUntil: dayOn(2026, time.December, 30)},
		{Name: "Desta", Active: true, OnDuty: true},
		{Name: "Eyasu", Active: true, OnDuty: true, Loads: 1},
		{Name: "Fasil", Active: true, OnDuty: true, LicenceUntil: dayOn(2026, time.December, 29)},
		{Name: "Girma", Active: true},
		{Name: "Hailu"},
	}, today)
	if got.Active != 7 || got.OnDuty != 6 {
		t.Errorf("%d active and %d on duty, want 7 and 6", got.Active, got.OnDuty)
	}
	var free []string
	for _, d := range got.Free {
		free = append(free, d.Name)
	}
	// Those who were never heard from stay in the order of the list.
	if want := []string{"Chala", "Bekele", "Abebe", "Desta"}; !slices.Equal(free, want) {
		t.Errorf("free: %q, want %q", free, want)
	}
}
