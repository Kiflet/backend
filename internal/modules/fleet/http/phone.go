package http

import (
	"fmt"
	"strconv"
	"time"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/platform/api"
)

// phoneFacts are what the phone that a driver used last says of itself, beside
// what every app has always sent (its battery, what is waiting), and Warn marks
// what explains a gap in their trail or would cause one. An app says only what it
// knows, so what is missing isn't shown. phones are the driver's, the latest
// first, and at least one.
func phoneFacts(phones []driversync.Device, now time.Time) []api.PhoneFact {
	d := phones[0]
	facts := []api.PhoneFact{{Name: "App", Value: appName(d.App)}}
	if h := d.Health; h.Model != "" {
		facts = append(facts, api.PhoneFact{Name: "Phone", Value: joined(h.Model, h.OSVersion)})
	}
	facts = append(facts, positionFacts(d, now)...)
	facts = append(facts, settingFacts(d.Health)...)
	if n := len(phones) - 1; n > 0 {
		facts = append(facts, api.PhoneFact{
			Name: "Other phones", Value: fmt.Sprintf("%d, the last used %s", n, ago(now.Sub(phones[1].LastSyncAt))),
		})
	}
	return facts
}

func appName(a driversync.App) string {
	name := "In the browser"
	switch a.Platform {
	case driversync.PlatformAndroid:
		name = "Kiflet for Android"
	case driversync.PlatformIOS:
		name = "Kiflet for iPhone"
	}
	if a.Version != "" {
		name += ", version " + a.Version
	}
	return name
}

// positionFacts are about how the phone records where it is.
func positionFacts(d driversync.Device, now time.Time) []api.PhoneFact {
	var facts []api.PhoneFact
	h := d.Health
	if on := h.Recording; on != nil {
		value := "Not now"
		if *on {
			value = "Yes"
		}
		if h.LastFixAt != nil {
			value += ", last position " + ago(now.Sub(*h.LastFixAt))
		}
		// A driver who turned sharing off isn't a fault.
		facts = append(facts, api.PhoneFact{Name: "Recording the trip", Value: value, Warn: !*on && !d.TrackingPaused})
	}
	if h.Location == driversync.LocationDenied {
		facts = append(facts, api.PhoneFact{Name: "Location", Value: "Not allowed on the phone", Warn: true})
	} else if isOff(h.Precise) {
		facts = append(facts, api.PhoneFact{Name: "Location", Value: "Approximate only", Warn: true})
	}
	if n := valueOf(h.PositionsWaiting); n > 0 {
		value := strconv.Itoa(n)
		if h.OldestWaitingAt != nil {
			value += ", the oldest from " + ago(now.Sub(*h.OldestWaitingAt))
		}
		facts = append(facts, api.PhoneFact{Name: "Positions waiting", Value: value})
	}
	return facts
}

// settingFacts are about what the phone lets the app do, and what it costs.
func settingFacts(h driversync.Health) []api.PhoneFact {
	var facts []api.PhoneFact
	if isOff(h.Notifications) {
		facts = append(facts, api.PhoneFact{Name: "Notifications", Value: "Not allowed on the phone", Warn: true})
	}
	if isOff(h.BatteryExempt) {
		facts = append(facts, api.PhoneFact{
			Name: "Battery saving", Value: "The phone may stop Kiflet to save battery", Warn: true,
		})
	}
	if kb := h.DataTodayKB; kb != nil {
		facts = append(facts, api.PhoneFact{Name: "Data used today", Value: fmt.Sprintf("%.1f MB", float64(*kb)/1024)})
	}
	return facts
}

// isOff is whether the phone said that something is off.
func isOff(setting *bool) bool { return setting != nil && !*setting }

func joined(what, more string) string {
	if more == "" {
		return what
	}
	return what + ", " + more
}

// ago is roughly how long ago something was: "5 min ago", "yesterday".
func ago(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < day:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	case d < 2*day:
		return "yesterday"
	case d < 60*day:
		return fmt.Sprintf("%d days ago", d/day)
	default:
		return fmt.Sprintf("%d months ago", d/(30*day))
	}
}
