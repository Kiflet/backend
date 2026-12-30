package http

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
)

func configOf(t *testing.T, s Setup) api.DriverConfig {
	t.Helper()
	var c api.DriverConfig
	if err := json.Unmarshal(handler(t, &played{}, s).config.body, &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestConfig(t *testing.T) {
	c := configOf(t, setup)
	if c.AppName != "Kiflet" || c.Version != "abc" || c.SmsNumber != "8181" || c.TileUrl != setup.TileURL ||
		c.TileCredit != "Someone" || c.SmsCommands["arrived"] != "ET {ref} 3" || c.MaxPhotos != 3 {
		t.Errorf("what the deployment says: %+v", c)
	}
	// The rules, which the app follows without us.
	if got := c.Moves["arrived"]; len(got) == 0 || got[0] != (api.DriverMove{To: "delivered", Move: "delivered"}) {
		t.Errorf("the main button once arrived: %v", got)
	}
	if got := c.Transitions["in_transit"]; !slices.Equal(got, []string{"arrived", "delayed", "issue"}) {
		t.Errorf("from in transit: %v", got)
	}
	if got := c.PodFrom; !slices.Contains(got, "in_transit") || slices.Contains(got, "pending") {
		t.Errorf("a delivery from: %v", got)
	}
	if len(c.Statuses) != len(shipments.AllStatuses) || c.Statuses[0].Label != "Pending" {
		t.Errorf("the statuses: %v", c.Statuses)
	}
	for _, status := range shipments.AllStatuses {
		if c.Moves[status] == nil || c.Transitions[status] == nil {
			t.Errorf("%s has null for its moves", status)
		}
	}
	for _, reasons := range [][]api.CodeLabel{c.DelayReasons, c.IssueReasons, c.LocationReasons} {
		if len(reasons) == 0 || reasons[0].Label == "" || reasons[0].Label == reasons[0].Code {
			t.Errorf("reasons without words: %v", reasons)
		}
	}
	for lang, kinds := range c.Labels {
		for _, kind := range []string{"status", "reason", "priority", "move", "refusal", "removal", "held"} {
			if len(kinds[kind]) == 0 {
				t.Errorf("no words for %s in %s", kind, lang)
			}
			for code, words := range kinds[kind] {
				if words == "" {
					t.Errorf("no words for %s %s in %s", kind, code, lang)
				}
			}
		}
	}
	if len(c.Labels) != 2 || len(c.Labels["en"]["refusal"]) != len(domain.Refusals) {
		t.Errorf("the labels: %v", c.Labels)
	}

	// The numbers that the app works by, each where it belongs.
	if want := (api.DriverGPS{
		MovedM: 75, IntervalS: 60, MaxIntervalS: 300, ParkedAfterS: 600, ParkedCheckS: 300, ParkedLeftM: 150, MaxAccuracyM: 500,
		SavingBelowBattery: 0.2, SavingIntervalS: 900, SavingParkedCheckS: 900, SavingMaxAccuracyM: 3000,
	}); c.Gps != want {
		t.Errorf("the GPS: %+v, want %+v", c.Gps, want)
	}
	if c.PhotoMaxPx != 1280 || c.PhotoQuality != 0.6 || c.SyncIntervalS != 60 || c.SyncIntervalSavingS != 300 || c.SmsFallbackAfterS != 900 {
		t.Errorf("photos %d px at %v, a sync every %d s or %d s, SMS after %d s",
			c.PhotoMaxPx, c.PhotoQuality, c.SyncIntervalS, c.SyncIntervalSavingS, c.SmsFallbackAfterS)
	}
}

// What a deployment may leave out isn't there.
func TestConfigSetUp(t *testing.T) {
	if c := configOf(t, setup); c.MapStyles != nil || c.MinAppVersion != nil || c.RecommendedAppVersion != nil {
		t.Errorf("not set up: %+v %+v %+v", c.MapStyles, c.MinAppVersion, c.RecommendedAppVersion)
	}
	with := setup
	with.MapStyle = "https://tiles.example/day"
	with.MinimumVersion, with.RecommendedVersion = map[string]string{"android": "1.2.0"}, map[string]string{"ios": "1.4.0"}
	c := configOf(t, with)
	if c.MapStyles == nil || c.MapStyles.Light != with.MapStyle || c.MapStyles.Dark != with.MapStyle {
		t.Errorf("one style is for the night too: %+v", c.MapStyles)
	}
	if !reflect.DeepEqual(c.MinAppVersion, &api.AppVersions{Android: new("1.2.0")}) ||
		!reflect.DeepEqual(c.RecommendedAppVersion, &api.AppVersions{Ios: new("1.4.0")}) {
		t.Errorf("the versions: %+v, %+v", c.MinAppVersion, c.RecommendedAppVersion)
	}
	with.MapStyleDark = "https://tiles.example/night"
	if c := configOf(t, with); c.MapStyles.Dark != with.MapStyleDark {
		t.Errorf("the night's style: %+v", c.MapStyles)
	}
}

func TestGetDriverConfig(t *testing.T) {
	p := &played{}
	first := call(t, p, "/driver/config", "", nil)
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || len(tag) != 18 || first.Header().Get("Cache-Control") != "no-cache" ||
		first.Header().Get("Content-Type") != "application/json" || !json.Valid(first.Body.Bytes()) {
		t.Errorf("status %d, headers %v", first.Code, first.Header())
	}
	for held, want := range map[string]int{
		tag: http.StatusNotModified, "W/" + tag: http.StatusNotModified, `"old", ` + tag: http.StatusNotModified,
		"*": http.StatusNotModified, `"old"`: http.StatusOK,
	} {
		w := call(t, p, "/driver/config", "", map[string]string{"If-None-Match": held})
		if w.Code != want || w.Header().Get("ETag") != tag || (w.Code == http.StatusNotModified) != (w.Body.Len() == 0) {
			t.Errorf("holding %s: status %d, %d bytes", held, w.Code, w.Body.Len())
		}
	}
	// Another release's isn't the same.
	other := setup
	other.Version = "abd"
	if handler(t, p, other).config.tag == tag {
		t.Error("a changed configuration has the same tag")
	}
}
