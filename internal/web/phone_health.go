package web

import (
	"fmt"
	"time"

	"github.com/kiflet/backend/internal/modules/driversync"
)

// phoneFact is a line about a driver's phone on their page; Warn marks what
// explains a gap in their trail, or would cause one.
type phoneFact struct {
	Name, Value string
	Warn        bool
}

// phoneFacts are what the phone a driver used last says of itself, beside
// what every app has always sent (its battery, what is waiting). An app says
// only what it knows, so what is missing isn't shown.
func phoneFacts(phones []driversync.Device, now time.Time) []phoneFact {
	if len(phones) == 0 {
		return nil
	}
	d := phones[0]
	h := d.Health
	var out []phoneFact
	add := func(name, value string, warn bool) { out = append(out, phoneFact{name, value, warn}) }

	app := map[string]string{
		driversync.PlatformAndroid: "Kiflet for Android", driversync.PlatformIOS: "Kiflet for iPhone",
	}[d.App.Platform]
	if app == "" {
		app = "In the browser"
	}
	if d.App.Version != "" {
		app += ", version " + d.App.Version
	}
	add("App", app, false)
	if h.Model != "" {
		model := h.Model
		if h.OSVersion != "" {
			model += ", " + h.OSVersion
		}
		add("Phone", model, false)
	}
	if h.Recording != nil {
		value := "Yes"
		if !*h.Recording {
			value = "Not now"
		}
		if h.LastFixAt != nil {
			value += ", last position " + relative(now.Sub(*h.LastFixAt))
		}
		add("Recording the trip", value, !*h.Recording && !d.TrackingPaused)
	}
	switch {
	case h.Location == driversync.LocationDenied:
		add("Location", "Not allowed on the phone", true)
	case h.Precise != nil && !*h.Precise:
		add("Location", "Approximate only", true)
	}
	if n := h.PositionsWaiting; n != nil && *n > 0 {
		value := fmt.Sprintf("%d", *n)
		if h.OldestWaitingAt != nil {
			value += ", the oldest from " + relative(now.Sub(*h.OldestWaitingAt))
		}
		add("Positions waiting", value, false)
	}
	if h.Notifications != nil && !*h.Notifications {
		add("Notifications", "Not allowed on the phone", true)
	}
	if h.BatteryExempt != nil && !*h.BatteryExempt {
		add("Battery saving", "The phone may stop Kiflet to save battery", true)
	}
	if n := h.DataTodayKB; n != nil {
		add("Data used today", fmt.Sprintf("%.1f MB", float64(*n)/1024), false)
	}
	if len(phones) > 1 {
		add("Other phones", fmt.Sprintf("%d, the last used %s", len(phones)-1, relative(now.Sub(phones[1].LastSyncAt))), false)
	}
	return out
}
