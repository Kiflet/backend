//go:build integration

package integration

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/platform/appversion"
	"github.com/kiflet/backend/internal/service"
)

// TestAppVersions (operations): an app below the minimum version is refused
// with 426 app_too_old wherever it would sign in or send, and works again
// once updated; the config names both versions. The PWA, which sends no
// version, and an app on a platform with no minimum are taken.
func TestAppVersions(t *testing.T) {
	e := newEnv(t, func(s *setup) {
		s.cfg.DriverApp.Minimum = appversion.ByPlatform{"android": "1.2.0"}
		s.cfg.DriverApp.Recommended = appversion.ByPlatform{"android": "1.4.0"}
	})
	office := e.company("Versioned Freight")
	_, phone, pin := office.addDriver("Abebe Kebede")
	d := e.signIn(phone, pin)

	app := func(platform, version string) map[string]string {
		return map[string]string{"X-App-Platform": platform, "X-App-Version": version, "X-App-Build": "7"}
	}
	for _, op := range []struct {
		path string
		body any
	}{
		{"/api/v1/driver/login", map[string]string{"phone": phone, "pin": pin}},
		{"/api/v1/driver/pin-reset/request", map[string]string{"phone": phone}},
		{"/api/v1/driver/pin-reset/confirm", map[string]string{"phone": phone, "code": "000000", "pin": "4826"}},
		{"/api/v1/driver/pin", map[string]string{"current_pin": pin, "new_pin": "4826"}},
		{"/api/v1/driver/uploads", map[string]any{"files": []any{}}},
		{"/api/v1/driver/sync", service.SyncRequest{}},
	} {
		var fail apiFault
		if st, _ := e.apiSending(http.MethodPost, op.path, d.token, app("android", "1.1.9"), op.body, &fail); st != http.StatusUpgradeRequired || fail.Error.Code != "app_too_old" {
			t.Errorf("%s from an old app: status %d, %q", op.path, st, fail.Error.Code)
		}
	}
	for name, headers := range map[string]map[string]string{
		"updated": app("android", "1.2.0"), "another platform": app("ios", "0.9.0"), "the PWA": nil,
	} {
		if st, _ := e.apiSending(http.MethodPost, "/api/v1/driver/sync", d.token, headers, service.SyncRequest{}, nil); st != http.StatusOK {
			t.Errorf("a sync, %s: status %d", name, st)
		}
	}

	// An old app can still read what the minimum is, and sign out.
	var config struct {
		Minimum     map[string]string `json:"min_app_version"`
		Recommended map[string]string `json:"recommended_app_version"`
	}
	if st, _ := e.apiSending(http.MethodGet, "/api/v1/driver/config", "", app("android", "1.1.9"), nil, &config); st != http.StatusOK ||
		config.Minimum["android"] != "1.2.0" || config.Recommended["android"] != "1.4.0" || config.Minimum["ios"] != "" {
		t.Errorf("the config for an old app: status %d, %+v", st, config)
	}
	if st, _ := e.apiSending(http.MethodPost, "/api/v1/driver/logout", d.token, app("android", "1.1.9"), nil, nil); st != http.StatusOK {
		t.Errorf("signing out from an old app: status %d", st)
	}
}

// TestDriverConfig (FR-017, FR-039): the driver app's configuration gives
// each status's buttons, main one first, and the driver's words for every
// code in English and Amharic; its ETag lets the app fetch it again only
// when it changed, and each sync names the current one.
func TestDriverConfig(t *testing.T) {
	e := newEnv(t)
	var config struct {
		Transitions map[string][]string                     `json:"transitions"`
		Moves       map[string][]model.Move                 `json:"moves"`
		PODFrom     []string                                `json:"pod_from"`
		Labels      map[string]map[string]map[string]string `json:"labels"`
		driversync.Settings
		SMSCommands map[string]string  `json:"sms_commands"`
		MapStyles   *map[string]string `json:"map_styles"`
	}
	st, h := e.apiWithHeaders(http.MethodGet, "/api/v1/driver/config", "", nil, &config)
	tag := h.Get("ETag")
	if st != http.StatusOK || len(tag) < 3 || tag[0] != '"' {
		t.Fatalf("config: status %d, ETag %q", st, tag)
	}

	// The buttons, main one first.
	if got := config.Transitions[model.StatusInTransit]; !slices.Equal(got, []string{"arrived", "delayed", "issue"}) {
		t.Errorf("transitions from in transit: %v", got)
	}
	if got := config.Moves[model.StatusArrived]; len(got) == 0 || got[0] != (model.Move{To: "delivered", Move: "delivered"}) {
		t.Errorf("the main button once arrived should record the delivery: %v", got)
	}
	if got := config.Moves[model.StatusDelayed]; len(got) == 0 || got[0] != (model.Move{To: "in_transit", Move: "resume"}) {
		t.Errorf("the main button when delayed should be back on the road: %v", got)
	}
	if got := config.Moves[model.StatusDelivered]; got == nil || len(got) != 0 {
		t.Errorf("a delivered load has no buttons: %v", got)
	}

	// The words, in both languages, for every code a driver reads.
	for lang, want := range map[string]map[string]string{
		"en": {"move.in_transit": "Start trip", "move.resume": "Back on the road", "status.issue": "Issue", "refusal.reassigned": "This shipment is another driver's now.", "removal.unassigned": "This shipment was taken off you."},
		"am": {"move.in_transit": "ጉዞ ጀምር", "removal.reassigned": "ይህ ጭነት ለሌላ ሹፌር ተሰጥቷል።"},
	} {
		for key, words := range want {
			kind, code, _ := strings.Cut(key, ".")
			if got := config.Labels[lang][kind][code]; got != words {
				t.Errorf("%s %s: %q, want %q", lang, key, got, words)
			}
		}
	}
	for _, kind := range []string{"status", "reason", "priority", "move", "refusal", "removal", "held"} {
		if len(config.Labels["am"][kind]) == 0 || len(config.Labels["am"][kind]) != len(config.Labels["en"][kind]) {
			t.Errorf("%s: %d words in Amharic, %d in English", kind, len(config.Labels["am"][kind]), len(config.Labels["en"][kind]))
		}
	}
	for _, moves := range config.Moves {
		for _, m := range moves {
			if config.Labels["am"]["move"][m.Move] == "" {
				t.Errorf("move %q has no words", m.Move)
			}
		}
	}

	// The numbers the app works by, and the texts it offers without data.
	if config.Settings != driversync.DefaultSettings {
		t.Errorf("settings: %+v", config.Settings)
	}
	if config.GPS.MovedM != 75 || config.SMSFallbackAfterS != 900 {
		t.Errorf("gps %+v, SMS after %d s", config.GPS, config.SMSFallbackAfterS)
	}
	if got := config.SMSCommands[model.StatusArrived]; got != "ET {ref} 3" {
		t.Errorf("the SMS for arrived: %q", got)
	}
	if config.MapStyles != nil {
		t.Errorf("no map style is set, yet the config names %v", *config.MapStyles)
	}

	// Fetched again: unchanged.
	if st, h := e.apiSending(http.MethodGet, "/api/v1/driver/config", "", map[string]string{"If-None-Match": tag}, nil, nil); st != http.StatusNotModified || h.Get("ETag") != tag {
		t.Errorf("config with its own ETag: status %d, ETag %q", st, h.Get("ETag"))
	}
	if st, _ := e.apiSending(http.MethodGet, "/api/v1/driver/config", "", map[string]string{"If-None-Match": `"old"`}, nil, nil); st != http.StatusOK {
		t.Errorf("config with another ETag: status %d", st)
	}

	// Each sync names it.
	office := e.company("Configured Freight")
	_, phone, pin := office.addDriver("Hirut Kebede")
	resp, code := e.signIn(phone, pin).sync(service.SyncRequest{})
	if code != http.StatusOK || resp.ConfigETag != tag {
		t.Errorf("sync: status %d, config_etag %q, want %q", code, resp.ConfigETag, tag)
	}
}

// TestDriverMapStyles (operations): the driver app's map is drawn in the
// styles the deployment names, the dark one the light unless set.
func TestDriverMapStyles(t *testing.T) {
	e := newEnv(t, func(s *setup) { s.cfg.DriverApp.Map.StyleURL = "https://tiles.example/desk.json" })
	var config struct {
		MapStyles map[string]string `json:"map_styles"`
	}
	if st := e.api(http.MethodGet, "/api/v1/driver/config", "", nil, &config); st != http.StatusOK ||
		config.MapStyles["light"] != "https://tiles.example/desk.json" || config.MapStyles["dark"] != "https://tiles.example/desk.json" {
		t.Errorf("status %d, map styles %v", st, config.MapStyles)
	}
}
