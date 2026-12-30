package http

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/driversync/app"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/api"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	abebe   = identity.Actor{TenantID: uuid.UUID{9}, UserID: uuid.UUID{2}, Name: "Abebe", Role: "driver"}
	load    = uuid.UUID{11}
	errDown = errors.New("the connection was lost")

	setup = Setup{
		AppName: "Kiflet", Version: "abc", SMSNumber: "8181", SMSCommands: map[string]string{"arrived": "ET {ref} 3"},
		TileURL: "https://tiles.example/{z}", TileCredit: "Someone",
	}
)

// played plays the use cases.
type played struct {
	by     identity.Actor
	sent   app.Sent
	answer app.Answer
	from   domain.App
	report domain.Report
	err    error
}

func (p *played) Sync(_ context.Context, by identity.Actor, sent app.Sent) (app.Answer, error) {
	p.by, p.sent = by, sent
	return p.answer, p.err
}

func (p *played) KeepReport(
	_ context.Context, by identity.Actor, from domain.App, said domain.Report,
) (uuid.UUID, error) {
	p.by, p.from, p.report = by, from, said
	return uuid.UUID{42}, p.err
}

func handler(t *testing.T, p *played, s Setup) *Handler {
	t.Helper()
	h, err := New(Deps{Syncs: p, Reports: p, Setup: s, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// call sends a driver's request to one of the operations.
func call(t *testing.T, p *played, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	h := handler(t, p, setup)
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	method, do := http.MethodPost, h.Noted(ops.DriverSync)
	switch path {
	case "/driver/diagnostics":
		do = h.Noted(ops.SendDriverDiagnostics)
	case "/driver/config":
		method, do = http.MethodGet, ops.GetDriverConfig
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	for name, value := range headers {
		r.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	do(w, r.WithContext(identity.WithActor(r.Context(), abebe)))
	return w
}

var android = map[string]string{"X-App-Platform": "android", "X-App-Version": "1.2.0", "X-App-Build": "7"}

func TestSyncReads(t *testing.T) {
	p := &played{}
	w := call(t, p, "/driver/sync", `{
		"device_id": "tecno", "app_version": "pwa-1", "device_time": "2026-12-30T08:59:00Z", "battery": 62, "pending": 3,
		"storage_kb": 900, "tracking_paused": true, "power_saving": true, "since": "a cursor",
		"device": {"model": "Spark", "os_version": "13", "location": "always", "precise": true, "notifications": false,
			"battery_exempt": true, "recording": true, "last_fix_at": "2026-12-30T08:00:00Z", "positions_waiting": 4,
			"oldest_waiting_at": "2026-12-30T07:00:00Z", "data_today_kb": 5},
		"settings": {"language": "am", "vibrate": false},
		"statuses": [{"client_id": "s", "shipment_id": "0b000000-0000-0000-0000-000000000000", "status": "delayed",
			"reason": "traffic", "note": "Long queue", "lat": 8.5, "lng": 39.2, "recorded_at": "2026-12-30T06:00:00Z"},
			{"client_id": "t", "shipment_id": "none", "status": "arrived", "recorded_at": null}],
		"pods": [{"client_id": "p", "shipment_id": "0b000000-0000-0000-0000-000000000000", "recipient_name": "Sara",
			"recipient_phone": "0922000001", "signature": "data:s", "photos": ["data:p"], "notes": "Dry", "lat": 8.5, "lng": 39.2,
			"location_reason": "gate", "recorded_at": "2026-12-30T07:00:00Z",
			"signature_file": {"key": "a"}, "photo_files": [{"key": "b", "taken_at": "2026-12-30T06:59:00Z", "lat": 1, "lng": 2}]}],
		"locations": [{"client_id": "l", "shipment_id": "0b000000-0000-0000-0000-000000000000", "lat": 8.5, "lng": 39.2,
			"accuracy": 5, "speed": 60, "heading": 90, "battery": 61, "recorded_at": "2026-12-30T07:30:00Z"}],
		"messages": [{"client_id": "m", "shipment_id": "0b000000-0000-0000-0000-000000000000", "text": "Hello",
			"recorded_at": "2026-12-30T07:40:00Z"}]
	}`, android)
	if w.Code != http.StatusOK || p.by != abebe {
		t.Fatalf("status %d %s, by %+v", w.Code, w.Body, p.by)
	}
	at := func(hour, minute int) time.Time { return time.Date(2026, 12, 30, hour, minute, 0, 0, time.UTC) }
	want := app.Sent{
		Arrived: now, PhoneTime: new(at(8, 59)), Since: "a cursor",
		Phone: domain.Device{
			ID: "tecno", App: domain.App{Platform: "android", Version: "1.2.0", Build: "7"}, Battery: new(62), Pending: new(3),
			StorageKB: new(900), TrackingPaused: true, PowerSaving: true,
			Health: domain.Health{
				Model: "Spark", OSVersion: "13", Location: "always", Precise: new(true), Notifications: new(false),
				BatteryExempt: new(true), Recording: new(true), LastFixAt: new(at(8, 0)), PositionsWaiting: new(4),
				OldestWaitingAt: new(at(7, 0)), DataTodayKB: new(5),
			},
		},
		Settings: &fleet.AppSettings{Language: new("am"), Vibrate: new(false)},
		Statuses: []app.SentStatus{
			{Load: load, StatusChange: shipments.StatusChange{
				ClientID: "s", Status: "delayed", Reason: "traffic", Note: "Long queue", Lat: new(8.5), Lng: new(39.2), At: at(6, 0),
			}},
			{StatusChange: shipments.StatusChange{ClientID: "t", Status: "arrived"}},
		},
		Deliveries: []proof.Recorded{{
			Load: load, ClientID: "p", ReceivedBy: "Sara", ReceivedByPhone: "0922000001", Notes: "Dry", Lat: new(8.5), Lng: new(39.2),
			AwayBecause: "gate", At: at(7, 0), Signature: "data:s", Photos: []string{"data:p"}, SignatureFile: &proof.Named{Key: "a"},
			PhotoFiles: []proof.Named{{Key: "b", TakenAt: new(at(6, 59)), Lat: new(1.0), Lng: new(2.0)}},
		}},
		Fixes: []tracking.Fix{{
			ClientID: "l", ShipmentID: load, Lat: 8.5, Lng: 39.2, Accuracy: new(5.0), Speed: new(60.0), Heading: new(90.0),
			Battery: new(61), RecordedAt: at(7, 30),
		}},
		Messages: []app.SentMessage{{Load: load, ClientID: "m", Text: "Hello", At: at(7, 40)}},
	}
	if !reflect.DeepEqual(p.sent, want) {
		t.Errorf("read\n%+v, want\n%+v", p.sent, want)
	}

	// The PWA names its version in the body, and no app in the headers.
	call(t, p, "/driver/sync", `{"app_version": "pwa-1"}`, nil)
	if p.sent.Phone.App != (domain.App{Version: "pwa-1"}) || p.sent.Settings != nil || p.sent.PhoneTime != nil {
		t.Errorf("from the PWA: %+v", p.sent)
	}
	if w := call(t, p, "/driver/sync", `{"statuses": 7}`, nil); w.Code != http.StatusBadRequest {
		t.Errorf("what isn't a sync: status %d", w.Code)
	}
}

func TestSyncAnswers(t *testing.T) {
	p := &played{answer: app.Answer{At: now, Cursor: "c", Full: true}}
	tag := handler(t, p, setup).config.tag
	// What there is none of is an empty list: the PWA goes through each.
	if got, want := call(t, p, "/driver/sync", `{}`, nil).Body.String(), `{"config_etag":`+string(must(json.Marshal(tag)))+
		`,"cursor":"c","full":true,"locations_stored":0,"messages":[],"removed":[],"removed_shipment_ids":[],"results":[],`+
		`"server_time":"2026-12-30T09:00:00Z","shipments":[]}`; strings.TrimSpace(got) != want {
		t.Errorf("answered\n%s want\n%s", got, want)
	}

	full := shipments.Shipment{
		ID: load, TrackingNumber: "ET-20261230-AB12", Status: "delayed", StatusReason: new("traffic"), Priority: "high",
		OriginCity: new("Adama"), OriginAddress: "Gate 2", OriginLat: new(8.5), OriginLng: new(39.2),
		DestinationCity: new("Mekelle"), DestinationAddress: "Store", DestinationPrecise: true,
		CustomerName: "Sara", CustomerPhone: "0922000001", ConsigneeName: new("Hana"), ConsigneePhone: new("0922000002"),
		CargoDescription: new("Cotton"), CargoWeight: new(1200.5), CargoPieces: new(int32(152)), CargoUnit: new("bales"),
		SpecialInstructions: new("Keep dry"), EstimatedDelivery: &now, CreatedAt: now, UpdatedAt: now,
	}
	p.answer = app.Answer{
		At: now, More: true, Stored: 4,
		Results: []domain.Result{{Kind: domain.ItemPOD, ClientID: "p"}, {Kind: domain.ItemStatus, ClientID: "s", Refused: &domain.Fault}},
		Loads:   []domain.Load{{Shipment: full, Plate: "3-A12345", SignedBefore: []string{"Hana"}}, {}},
		Removed: []domain.Removed{{Load: uuid.UUID{12}, Reason: "cancelled"}}, TakenSince: []uuid.UUID{{13}},
		Messages: []domain.Message{
			{ID: uuid.UUID{21}, Load: load, Number: "ET-1", Text: "Gone. Why.", Did: "cancelled", Note: "Why.", From: "Almaz", At: now},
			{ID: uuid.UUID{22}, Text: "Wait.", From: "Almaz", At: now},
		},
		Profile: &domain.Profile{
			ID: "2", Name: "Abebe", Phone: "0911", Company: "Abyssinia", Vehicle: "3-A12345", MustChangePIN: true, SMSNumber: "8181",
			OfficePhone: "0115", Settings: domain.Settings{Language: "am", BatterySaver: true, Vibrate: true},
		},
	}
	var got api.SyncResponse
	body := call(t, p, "/driver/sync", `{}`, nil).Body.Bytes()
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	id := func(b byte) string { return uuid.UUID{b}.String() }
	want := api.SyncResponse{
		ServerTime: now, More: true, LocationsStored: 4, ConfigEtag: tag,
		Results: []api.SyncResult{
			{ClientId: "p", Kind: "pod", Ok: true},
			{ClientId: "s", Kind: "status", Code: "server_error", Retry: true, Message: "The server couldn't save this. It will be retried."},
		},
		Shipments: []api.DriverShipment{
			{
				Id: id(11), TrackingNumber: "ET-20261230-AB12", Ref: "AB12", Status: "delayed", StatusReason: "traffic", Priority: "high",
				OriginCity: "Adama", OriginAddress: "Gate 2", OriginLat: new(8.5), OriginLng: new(39.2), DestinationCity: "Mekelle",
				DestinationAddress: "Store", DestinationPrecise: true, ToleranceM: 500, CustomerName: "Sara", CustomerPhone: "0922000001",
				ConsigneeName: "Hana", ConsigneePhone: "0922000002", Cargo: "Cotton", WeightKg: 1200.5, Pieces: "152 bales",
				Instructions: "Keep dry", Vehicle: "3-A12345", Eta: &now, CreatedAt: now, UpdatedAt: now, RecentRecipients: []string{"Hana"},
			},
			{Id: id(0), ToleranceM: 15000, RecentRecipients: []string{}},
		},
		Removed: []api.RemovedShipment{{Id: id(12), Reason: "cancelled"}}, RemovedShipmentIds: []string{id(12), id(13)},
		Messages: []api.DriverMessage{
			{Id: id(21), ShipmentId: id(11), TrackingNumber: "ET-1", Text: "Gone. Why.", Kind: "cancelled", Note: "Why.", From: "Almaz", At: now},
			{Id: id(22), Text: "Wait.", From: "Almaz", At: now},
		},
		Driver: &api.DriverProfile{
			Id: "2", Name: "Abebe", Phone: "0911", Company: "Abyssinia", Vehicle: "3-A12345", MustChangePin: true, SmsNumber: "8181",
			OfficePhone: "0115", Settings: api.DriverSettings{Language: "am", BatterySaver: true, Vibrate: true},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answered\n%+v, want\n%+v", got, want)
	}
	// What a load has none of is null.
	if !strings.Contains(string(body), `"picked_up_at":null`) || !strings.Contains(string(body), `"destination_lat":null`) {
		t.Errorf("a load without a pickup or a pin: %s", body)
	}

	p.err = errDown
	if w := call(t, p, "/driver/sync", `{}`, nil); w.Code != http.StatusInternalServerError {
		t.Errorf("a sync that failed: status %d", w.Code)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestSendDiagnostics(t *testing.T) {
	p := &played{}
	w := call(t, p, "/driver/diagnostics", `{"device_id": "tecno", "device": {"model": "Spark"},
		"log": [{"at": "09:00", "kind": "sync_failed", "detail": "timed out"}, {"at": "09:01", "kind": "started"}]}`, android)
	if w.Code != http.StatusCreated || strings.TrimSpace(w.Body.String()) != `{"id":"2a000000-0000-0000-0000-000000000000"}` {
		t.Errorf("status %d %s", w.Code, w.Body)
	}
	if want := (domain.Report{DeviceID: "tecno", Device: &domain.Health{Model: "Spark"}, Log: []domain.LogLine{
		{At: "09:00", Kind: "sync_failed", Detail: "timed out"}, {At: "09:01", Kind: "started"},
	}}); !reflect.DeepEqual(p.report, want) || p.by != abebe || p.from != (domain.App{Platform: "android", Version: "1.2.0", Build: "7"}) {
		t.Errorf("read %+v from %+v", p.report, p.from)
	}
	p.err = errDown
	if w := call(t, p, "/driver/diagnostics", `{"log": []}`, nil); w.Code != http.StatusInternalServerError {
		t.Errorf("a report that couldn't be kept: status %d", w.Code)
	}
}
