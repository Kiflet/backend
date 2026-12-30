package http

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// Setup is what the deployment says of the driver app.
type Setup struct {
	AppName string
	// Version is the server's.
	Version string
	// SMSNumber is where a driver without data texts what they did.
	SMSNumber string
	// SMSCommands are the texts that report each status, with {ref} for the load's.
	SMSCommands map[string]string
	// TileURL and TileCredit are the PWA's map; MapStyle and MapStyleDark the app's, by
	// day and by night. Without a style, the app shows distance and direction.
	TileURL, TileCredit    string
	MapStyle, MapStyleDark string
	// MinimumVersion is the oldest app that the server takes, for each platform that has
	// one, and RecommendedVersion the one that it suggests updating to.
	MinimumVersion, RecommendedVersion map[string]string
}

// config is what the app needs to work offline: the status rules, the reasons and their
// words. It mirrors the server's rules, so that the app never offers a move that the
// server would refuse. Its tag changes with it, and each sync names it, so that the app
// fetches it again only when it has changed.
type config struct {
	body []byte
	tag  string
}

func newConfig(s Setup) (config, error) {
	c := api.DriverConfig{
		AppName: s.AppName, Version: s.Version, SmsNumber: s.SMSNumber,
		Statuses: labelled(text.KindStatus, shipments.AllStatuses), Transitions: map[string][]string{},
		Moves: map[string][]api.DriverMove{}, PodFrom: []string{},
		DelayReasons:    labelled(text.KindReason, shipments.DelayReasons),
		IssueReasons:    labelled(text.KindReason, shipments.IssueReasons),
		LocationReasons: labelled(text.KindReason, proof.LocationReasons),
		Labels:          labels(), MaxPhotos: proof.MaxPhotos,
		TileUrl: s.TileURL, TileCredit: s.TileCredit, SmsCommands: s.SMSCommands,
	}
	for _, status := range shipments.AllStatuses {
		c.Transitions[status] = append([]string{}, shipments.DriverTransitions(status)...)
		c.Moves[status] = []api.DriverMove{}
		for _, m := range shipments.DriverMoves(status) {
			c.Moves[status] = append(c.Moves[status], api.DriverMove{Move: m.Move, To: m.To})
		}
		if shipments.CanRecordDelivery(status) {
			c.PodFrom = append(c.PodFrom, status)
		}
	}
	work(&c, domain.ToWorkBy)
	if s.MapStyle != "" {
		c.MapStyles = &struct {
			Dark  string `json:"dark"`
			Light string `json:"light"`
		}{Light: s.MapStyle, Dark: cmp.Or(s.MapStyleDark, s.MapStyle)}
	}
	c.MinAppVersion, c.RecommendedAppVersion = versions(s.MinimumVersion), versions(s.RecommendedVersion)

	body, err := json.Marshal(c)
	if err != nil {
		return config{}, fmt.Errorf("the driver app's configuration: %w", err)
	}
	sum := sha256.Sum256(body)
	return config{body: body, tag: `"` + hex.EncodeToString(sum[:8]) + `"`}, nil
}

// work adds the numbers that the app works by.
func work(c *api.DriverConfig, w domain.Working) {
	g := w.GPS
	c.Gps = api.DriverGPS{
		MovedM: g.MovedM, IntervalS: g.IntervalS, MaxIntervalS: g.MaxIntervalS,
		ParkedAfterS: g.ParkedAfterS, ParkedCheckS: g.ParkedCheckS, ParkedLeftM: g.ParkedLeftM,
		MaxAccuracyM: g.MaxAccuracyM, SavingBelowBattery: g.SavingBelowBattery,
		SavingIntervalS: g.SavingIntervalS, SavingParkedCheckS: g.SavingParkedCheckS,
		SavingMaxAccuracyM: g.SavingMaxAccuracyM,
	}
	c.PhotoMaxPx, c.PhotoQuality = w.PhotoMaxPx, w.PhotoQuality
	c.SyncIntervalS, c.SyncIntervalSavingS = w.SyncIntervalS, w.SyncIntervalSavingS
	c.SmsFallbackAfterS = w.SMSFallbackAfterS
}

// labelled are codes with the office's words for them, in English. The driver's own are in
// the labels.
func labelled(kind string, codes []string) []api.CodeLabel {
	out := make([]api.CodeLabel, len(codes))
	for i, c := range codes {
		out[i] = api.CodeLabel{Code: c, Label: text.Label(text.English, text.Office, kind, c)}
	}
	return out
}

// labels are the driver's words for every code that they may read, for each language,
// kind and code. A code added on the server reads right on a phone that hasn't been
// updated.
func labels() map[string]map[string]map[string]string {
	moves := map[string]bool{}
	for _, status := range shipments.AllStatuses {
		for _, m := range shipments.DriverMoves(status) {
			moves[m.Move] = true
		}
	}
	codes := map[string][]string{
		text.KindStatus: shipments.AllStatuses,
		text.KindReason: slices.Concat(
			shipments.DelayReasons, shipments.IssueReasons, proof.LocationReasons, shipments.CancelReasons,
		),
		text.KindPriority: shipments.Priorities,
		text.KindMove:     slices.Collect(maps.Keys(moves)),
		text.KindRefusal:  domain.Refusals,
		text.KindRemoval:  domain.Removals,
		text.KindHeld:     proof.HeldCodes,
	}
	out := map[string]map[string]map[string]string{}
	for _, lang := range text.Languages {
		out[lang.Code] = map[string]map[string]string{}
		for kind, of := range codes {
			words := make(map[string]string, len(of))
			for _, c := range of {
				words[c] = text.Label(lang.Code, text.Driver, kind, c)
			}
			out[lang.Code][kind] = words
		}
	}
	return out
}

// versions are the versions of the platforms that have one; nil when none has.
func versions(of map[string]string) *api.AppVersions {
	if len(of) == 0 {
		return nil
	}
	named := func(platform string) *string {
		if v, ok := of[platform]; ok {
			return &v
		}
		return nil
	}
	return &api.AppVersions{Android: named(domain.PlatformAndroid), Ios: named(domain.PlatformIOS)}
}

// GetDriverConfig is the configuration, or that the app has it already.
func (h *Handler) GetDriverConfig(
	_ context.Context, r api.GetDriverConfigRequestObject,
) (api.GetDriverConfigResponseObject, error) {
	asked := r.Params.IfNoneMatch
	return configAnswer{config: h.config, held: asked != nil && names(*asked, h.config.tag)}, nil
}

// names says whether an If-None-Match header names a tag, weakly, as RFC 9110 (13.1.2) has
// it.
func names(header, tag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == tag {
			return true
		}
	}
	return false
}

// configAnswer is the configuration, which an app may keep as long as it asks each time
// whether it has changed.
type configAnswer struct {
	config
	// held says that the app has it.
	held bool
}

// VisitGetDriverConfigResponse writes it.
func (a configAnswer) VisitGetDriverConfigResponse(w http.ResponseWriter) error {
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", a.tag)
	if a.held {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	w.Header().Set("Content-Type", "application/json")
	_, err := w.Write(a.body)
	return err
}
