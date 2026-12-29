package domain

import (
	"strings"
	"testing"
)

func TestDevice(t *testing.T) {
	const webkit = "AppleWebKit/537.36 (KHTML, like Gecko)"
	for want, agent := range map[string]string{
		"Chrome on Android":           "Mozilla/5.0 (Linux; Android 13; SM-A135F) " + webkit + " Chrome/120.0.0.0 Mobile Safari/537.36",
		"Samsung Internet on Android": "Mozilla/5.0 (Linux; Android 13) " + webkit + " SamsungBrowser/23.0 Chrome/115.0.0.0 Safari/537.36",
		"Safari on iPhone":            "Mozilla/5.0 (iPhone; CPU iPhone OS 17_1 like Mac OS X) " + webkit + " Version/17.1 Safari/604.1",
		"Edge on Windows":             "Mozilla/5.0 (Windows NT 10.0; Win64; x64) " + webkit + " Chrome/120.0.0.0 Safari/537.36 Edg/120.0.0.0",
		"Firefox on Mac":              "Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:121.0) Gecko/20100101 Firefox/121.0",
		"Chrome on Linux":             "Mozilla/5.0 (X11; Linux x86_64) " + webkit + " HeadlessChrome/120.0.0.0 Safari/537.36",
		"Firefox":                     "Firefox/121.0",
		"ChromeOS":                    "Something (X11; CrOS x86_64)",
		"curl/8.4.0":                  "curl/8.4.0",
		"":                            "",
		strings.Repeat("a", 59) + "…": strings.Repeat("a", 61),
		strings.Repeat("b", 60):       strings.Repeat("b", 60),
	} {
		if got := Device(agent); got != want {
			t.Errorf("%q is %q, want %q", agent, got, want)
		}
	}
}
