package web

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	notifydomain "github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

type codeLabel struct {
	Code  string `json:"code"`
	Label string `json:"label"`
}

func reasonList(codes []string) []codeLabel {
	out := make([]codeLabel, 0, len(codes))
	for _, c := range codes {
		out = append(out, codeLabel{c, model.ReasonLabel(c)})
	}
	return out
}

// apiDriverConfig is what the app needs to work offline: the status rules,
// reason lists and their words. It mirrors the server's rules so the app
// never offers a move the server would refuse. Its ETag changes with it,
// and each sync names it (config_etag), so the app fetches it again only
// when it has changed.
func (s *Server) apiDriverConfig(w http.ResponseWriter, r *http.Request) {
	body, tag := s.driverConfig()
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", tag)
	if matchesETag(r.Header.Get("If-None-Match"), tag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

// matchesETag reports whether an If-None-Match header names tag; weakly,
// as RFC 9110 (13.1.2) has it.
func matchesETag(header, tag string) bool {
	for t := range strings.SplitSeq(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == tag {
			return true
		}
	}
	return false
}

func (s *Server) buildDriverConfig() ([]byte, string) {
	transitions := map[string][]string{}
	moves := map[string][]model.Move{}
	statuses := make([]codeLabel, 0, len(model.AllStatuses))
	for _, st := range model.AllStatuses {
		statuses = append(statuses, codeLabel{st, model.StatusLabel(st)})
		next := model.AllowedTransitions(st, model.ActorDriver)
		if next == nil {
			next = []string{}
		}
		transitions[st] = next
		moves[st] = model.DriverMoves(st)
	}
	podFrom := []string{}
	for _, st := range model.AllStatuses {
		if model.CanRecordDelivery(st) {
			podFrom = append(podFrom, st)
		}
	}
	settings := driversync.DefaultSettings
	config := map[string]any{
		"app_name":      s.cfg.AppName,
		"version":       s.version,
		"sms_number":    s.cfg.SMS.Number,
		"statuses":      statuses,
		"transitions":   transitions,
		"moves":         moves,
		"pod_from":      podFrom,
		"delay_reasons": reasonList(model.DelayReasons),
		"issue_reasons": reasonList(model.IssueReasons),
		// Asked for when a delivery is recorded away from the destination.
		"location_reasons": reasonList(model.LocationReasons),
		"labels":           driverLabels(),
		"max_photos":       3,
		"tile_url":         s.cfg.DriverApp.Map.TileURL,
		"tile_credit":      s.cfg.DriverApp.Map.TileAttribution,

		"gps":                    settings.GPS,
		"photo_max_px":           settings.PhotoMaxPx,
		"photo_quality":          settings.PhotoQuality,
		"sync_interval_s":        settings.SyncIntervalS,
		"sync_interval_saving_s": settings.SyncIntervalSavingS,
		"sms_commands":           notifydomain.ReportTemplates(),
		"sms_fallback_after_s":   settings.SMSFallbackAfterS,
	}
	if light := s.cfg.DriverApp.Map.StyleURL; light != "" {
		dark := cmp.Or(s.cfg.DriverApp.Map.StyleDarkURL, light)
		config["map_styles"] = map[string]string{"light": light, "dark": dark}
	}
	// The update screen's version and the banner's, for each platform.
	if v := s.cfg.DriverApp.Minimum; len(v) > 0 {
		config["min_app_version"] = v
	}
	if v := s.cfg.DriverApp.Recommended; len(v) > 0 {
		config["recommended_app_version"] = v
	}
	body, err := json.Marshal(config)
	if err != nil {
		panic(err) // maps of strings
	}
	sum := sha256.Sum256(body)
	return body, `"` + hex.EncodeToString(sum[:8]) + `"`
}

// driverLabels are the driver's words for every code they may read, in
// each language (internal/platform/text): for each language, kind and
// code. A code added on the server reads right on phones that haven't
// been updated.
func driverLabels() map[string]map[string]map[string]string {
	moveCodes := []string{}
	for _, st := range model.AllStatuses {
		for _, m := range model.DriverMoves(st) {
			if !slices.Contains(moveCodes, m.Move) {
				moveCodes = append(moveCodes, m.Move)
			}
		}
	}
	kinds := map[string][]string{
		text.KindStatus:   model.AllStatuses,
		text.KindReason:   slices.Concat(model.DelayReasons, model.IssueReasons, model.LocationReasons, model.CancelReasons),
		text.KindPriority: model.Priorities,
		text.KindMove:     moveCodes,
		text.KindRefusal:  driversync.Refusals,
		text.KindRemoval:  {driversync.Reassigned, driversync.Unassigned, driversync.Cancelled},
		text.KindHeld:     service.HeldCodes,
	}
	out := map[string]map[string]map[string]string{}
	for _, l := range text.Languages {
		out[l.Code] = map[string]map[string]string{}
		for kind, codes := range kinds {
			words := map[string]string{}
			for _, c := range codes {
				words[c] = text.Label(l.Code, text.Driver, kind, c)
			}
			out[l.Code][kind] = words
		}
	}
	return out
}

// errAppTooOld answers an app below the minimum version: it keeps everything
// it holds and asks the driver to update.
var errAppTooOld = &service.Error{Kind: service.KindUpgrade, Message: "This version of Kiflet is too old. Update the app to go on; nothing on this phone is lost."}

// requireAppVersion refuses a driver app older than the server takes
// (DRIVER_APP_MINIMUM). Signing out and the configuration, which says what
// the minimum is, are open to any.
func (s *Server) requireAppVersion(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg.DriverApp.Minimum.Below(r.Header.Get("X-App-Platform"), r.Header.Get("X-App-Version")) {
			s.apiError(w, r, errAppTooOld)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type driverLoginRequest struct {
	Phone    string `json:"phone"`
	PIN      string `json:"pin"`
	DeviceID string `json:"device_id"`
}

func (s *Server) loginResponse(w http.ResponseWriter, res *service.LoginResult) {
	writeJSON(w, http.StatusOK, map[string]any{
		"token":           res.Token,
		"expires_at":      res.ExpiresAt,
		"must_change_pin": res.Principal.MustChangeCredential,
		"driver": map[string]string{
			"id": res.Principal.UserID.String(), "name": res.Principal.Name,
			"phone": res.Principal.Phone, "company": res.Principal.TenantName,
		},
	})
}

func (s *Server) apiDriverLogin(w http.ResponseWriter, r *http.Request) {
	var req driverLoginRequest
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	ci := clientInfo(r)
	ci.DeviceID = req.DeviceID
	res, err := s.svc.Auth.DriverLogin(r.Context(), req.Phone, req.PIN, ci)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.loginResponse(w, res)
}

func (s *Server) apiDriverLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Auth.Logout(r.Context(), principal(r), clientInfo(r)); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) apiPINResetRequest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone string `json:"phone"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	if err := s.svc.Auth.RequestPINReset(r.Context(), req.Phone); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "If this number belongs to a driver, a code is on its way by SMS.",
	})
}

func (s *Server) apiPINResetConfirm(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Phone    string `json:"phone"`
		Code     string `json:"code"`
		PIN      string `json:"pin"`
		DeviceID string `json:"device_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	ci := clientInfo(r)
	ci.DeviceID = req.DeviceID
	res, err := s.svc.Auth.ConfirmPINReset(r.Context(), req.Phone, req.Code, req.PIN, ci)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.loginResponse(w, res)
}

func (s *Server) apiChangePIN(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current_pin"`
		New     string `json:"new_pin"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	if err := s.svc.Auth.ChangePIN(r.Context(), principal(r), req.Current, req.New, clientInfo(r)); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) apiSync(w http.ResponseWriter, r *http.Request) {
	// Before the body is read: a body with photos can take minutes to
	// upload, which mustn't count as the phone's clock being slow.
	req := service.SyncRequest{ReceivedAt: time.Now()}
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	req.App = driverApp(r)
	ci := clientInfo(r)
	ci.DeviceID = req.DeviceID
	resp, err := s.svc.Sync.Sync(r.Context(), principal(r), req, ci)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	_, resp.ConfigETag = s.driverConfig()
	writeJSON(w, http.StatusOK, resp)
}

// driverApp is which app a request came from, by its headers; the PWA's has
// none.
func driverApp(r *http.Request) driversync.App {
	return driversync.App{
		Platform: r.Header.Get("X-App-Platform"), Version: r.Header.Get("X-App-Version"), Build: r.Header.Get("X-App-Build"),
	}
}

// asActor lets a signed-in driver's request use the API's conventions
// (idempotent), which go by who is acting.
func asActor(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ci := clientInfo(r)
		a := principal(r).Actor(service.SourceApp, ci.IP, ci.UserAgent)
		next(w, r.WithContext(identity.WithActor(r.Context(), a)))
	}
}

// apiDriverDiagnostics keeps a report a driver sent from their app's Help.
// An app too old to sync can still send one: it may say why.
func (s *Server) apiDriverDiagnostics(w http.ResponseWriter, r *http.Request) {
	var req service.DiagnosticsReport
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	id, err := s.svc.Sync.SendDiagnostics(r.Context(), principal(r), driverApp(r), req)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"id": id.String()})
}

// apiPushToken keeps where to notify the driver's phone.
func (s *Server) apiPushToken(w http.ResponseWriter, r *http.Request) {
	var req service.PushToken
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	if err := s.svc.Sync.RegisterPush(r.Context(), principal(r), req); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// apiPrepareUploads gives the driver's app a key and a URL for each file
// of a delivery it is about to send (the proof module's uploads). Asked
// again for the same files, it gives the same keys, with fresh URLs.
func (s *Server) apiPrepareUploads(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Files []proof.File `json:"files"`
	}
	if err := decodeJSON(r, &req); err != nil {
		s.apiError(w, r, err)
		return
	}
	p := principal(r)
	tickets, err := s.svc.Uploads.Prepare(r.Context(), proof.Driver{TenantID: p.TenantID, UserID: p.UserID}, req.Files)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"uploads": tickets})
}

// apiReceiveUpload stores a file PUT to the API's own upload URL, when
// storage can't take it directly.
func (s *Server) apiReceiveUpload(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiError(w, r, &service.Error{Kind: service.KindNotFound, Message: "No such upload."})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, proof.MaxSize+1)
	if err := s.svc.Uploads.Receive(r.Context(), id, r.URL.Query().Get("token"), r.Header.Get("Content-Type"), r.Body); err != nil {
		if apihttp.TooLarge(err) {
			err = apihttp.ErrTooLarge
		}
		s.apiError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
