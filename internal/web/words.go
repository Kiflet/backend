package web

import (
	"fmt"
	"strings"
	"time"
)

// truncateText shortens s to at most n characters, ending with an ellipsis
// when it cuts.
func truncateText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// device names a browser the way people know it, "Chrome on Android", from
// its user agent, or shortens the user agent when it is not recognised.
func device(s string) string {
	var browser, system string
	switch {
	case strings.Contains(s, "Edg/"), strings.Contains(s, "EdgA/"), strings.Contains(s, "EdgiOS/"):
		browser = "Edge"
	case strings.Contains(s, "OPR/"), strings.Contains(s, "Opera"):
		browser = "Opera"
	case strings.Contains(s, "SamsungBrowser/"):
		browser = "Samsung Internet"
	case strings.Contains(s, "Firefox/"), strings.Contains(s, "FxiOS/"):
		browser = "Firefox"
	case strings.Contains(s, "Chrome/"), strings.Contains(s, "CriOS/"):
		browser = "Chrome"
	case strings.Contains(s, "Safari/"):
		browser = "Safari"
	}
	switch {
	case strings.Contains(s, "Android"):
		system = "Android"
	case strings.Contains(s, "iPhone"):
		system = "iPhone"
	case strings.Contains(s, "iPad"):
		system = "iPad"
	case strings.Contains(s, "Windows"):
		system = "Windows"
	case strings.Contains(s, "CrOS"):
		system = "ChromeOS"
	case strings.Contains(s, "Macintosh"):
		system = "Mac"
	case strings.Contains(s, "Linux"):
		system = "Linux"
	}
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "":
		return browser
	case system != "":
		return system
	}
	return truncateText(s, 60)
}

func relative(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d >= 24*time.Hour && d < 48*time.Hour:
		return "yesterday"
	}
	return span(d) + " ago"
}

// span is a rough length of time: "5 min", "3 h", "2 days".
func span(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%d min", max(1, int(d.Minutes())))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h", int(d.Hours()))
	case d < 48*time.Hour:
		return "1 day"
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%d days", int(d.Hours()/24))
	default:
		return fmt.Sprintf("%d months", int(d.Hours()/24/30))
	}
}
