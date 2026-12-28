//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
)

// androidApp is the headers every request of the driver app carries.
var androidApp = map[string]string{"X-App-Platform": "android", "X-App-Version": "1.2.0", "X-App-Build": "7"}

// syncAs syncs as an app that sends these headers.
func (d *driverApp) syncAs(headers map[string]string, req service.SyncRequest) {
	d.e.t.Helper()
	req.DeviceID = d.device
	if st, _ := d.e.apiSending(http.MethodPost, "/api/v1/driver/sync", d.token, headers, req, nil); st != http.StatusOK {
		d.e.t.Fatalf("sync: status %d", st)
	}
}

// TestPhoneHealth (FR-009, FR-033): what the driver app says of the phone
// with each sync is kept for each phone and shown on the driver's page. When
// the app has stopped recording a trip that is on the road, the office is
// alerted once, and the alert resolves itself when it records again; not
// when the driver has turned sharing off.
func TestPhoneHealth(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Healthy Phones Freight")
	driverID, phone, pin := office.addDriver("Hana Girma")
	id, tracking := office.book("Addis Ababa", "Mekelle", driverID)
	d := e.signIn(phone, pin)
	if r := d.status(clientID(), id, "in_transit"); !r.OK {
		t.Fatalf("depart: %+v", r)
	}

	yes, no, battery, waiting := true, false, 62, 14
	health := func(recording *bool) *driversync.Health {
		fix := time.Now().Add(-25 * time.Minute)
		return &driversync.Health{
			Model: "Tecno Spark 10", OSVersion: "Android 13", Location: driversync.LocationAlways, Precise: &yes,
			Notifications: &yes, BatteryExempt: &no, Recording: recording, LastFixAt: &fix, PositionsWaiting: &waiting,
		}
	}
	d.syncAs(androidApp, service.SyncRequest{Battery: &battery, Device: health(&yes)})
	app := func() *api.DriverApp {
		t.Helper()
		return read[api.DriverDetail](office, "/api/v1/drivers/"+driverID).App
	}
	got := app()
	if got == nil || got.Battery == nil || *got.Battery != battery {
		t.Fatalf("the driver's phone: %+v", got)
	}
	for _, want := range []string{"Kiflet for Android, version 1.2.0", "Tecno Spark 10, Android 13", "The phone may stop Kiflet to save battery", "last position 25 min ago"} {
		if facts := fmt.Sprint(got.Facts); !strings.Contains(facts, want) {
			t.Errorf("the driver's phone doesn't say %q: %s", want, facts)
		}
	}

	open := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM alerts WHERE shipment_id = $1 AND alert_type = 'recording_stopped' AND acknowledged_at IS NULL`, id)
	}
	check := func(what string, want int64) {
		t.Helper()
		if err := e.svc.Jobs.CheckRecording(ctx); err != nil {
			t.Fatal(err)
		}
		if n := open(); n != want {
			t.Errorf("%s: %d open alerts, want %d", what, n, want)
		}
	}
	exec(t, `UPDATE shipments SET picked_up_at = NOW() - INTERVAL '2 hours' WHERE id = $1`, id)
	check("recording", 0)

	d.syncAs(androidApp, service.SyncRequest{Device: health(&no)})
	check("stopped just now", 0)
	exec(t, `UPDATE driver_devices SET recording_stopped_at = NOW() - INTERVAL '15 minutes' WHERE driver_id = $1`, driverID)
	// Another report that says the same doesn't start the count again.
	d.syncAs(androidApp, service.SyncRequest{Device: health(&no)})
	check("stopped for 15 minutes", 1)
	check("still stopped", 1)
	if msg := scalar[string](t, `SELECT message FROM alerts WHERE shipment_id = $1 AND alert_type = 'recording_stopped'`, id); !strings.Contains(msg, "Hana Girma's phone hasn't recorded the trip of "+tracking+" for 15 minutes") {
		t.Errorf("message %q", msg)
	}
	if l := read[api.AlertList](office, alertsPath); len(l.Alerts) != 1 || l.Alerts[0].Type.Label != "Trip not being recorded" {
		t.Errorf("the alerts page: %+v", l.Alerts)
	}
	d.syncAs(androidApp, service.SyncRequest{Device: health(&yes)})
	check("recording again", 0)

	// Sharing turned off is the driver's choice, and the page says so.
	d.syncAs(androidApp, service.SyncRequest{TrackingPaused: true, Device: health(&no)})
	exec(t, `UPDATE driver_devices SET recording_stopped_at = NOW() - INTERVAL '15 minutes' WHERE driver_id = $1`, driverID)
	check("sharing turned off", 0)

	// The PWA on another phone, used last, says nothing of recording: no
	// alert from the phone the driver left behind.
	d.syncAs(androidApp, service.SyncRequest{Device: health(&no)})
	exec(t, `UPDATE driver_devices SET recording_stopped_at = NOW() - INTERVAL '15 minutes', last_sync_at = NOW() - INTERVAL '5 minutes' WHERE driver_id = $1`, driverID)
	d.device = clientID()
	d.syncAs(nil, service.SyncRequest{AppVersion: "pwa-1"})
	check("the driver has changed phones", 0)
	if facts := fmt.Sprint(app().Facts); !strings.Contains(facts, "In the browser, version pwa-1") || !strings.Contains(facts, "Other phones") {
		t.Errorf("the phone used last, and that there is another, aren't both there: %s", facts)
	}

	// A phone's strange numbers never hold up a sync.
	big, minus := 1<<40, -5
	old := time.Unix(0, 0)
	d.syncAs(androidApp, service.SyncRequest{
		Battery: &big, Pending: &minus, StorageKB: &big, DeviceTime: &old,
		Device: &driversync.Health{Model: strings.Repeat("ሀ", 500), Location: "sometimes", LastFixAt: &old, PositionsWaiting: &big},
	})
	if n := scalar[int64](t, `SELECT count(*) FROM driver_devices WHERE driver_id = $1 AND battery_level IS NULL AND location_permission IS NULL AND char_length(model) = 80`, driverID); n != 1 {
		t.Error("the phone's strange numbers weren't kept within bounds")
	}
}

// TestDriverDiagnostics (operations): a driver's report is kept once however
// often it is sent, from an app of any version; the company's office can
// read it, and no other company's.
func TestDriverDiagnostics(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Reporting Freight"), e.company("Curious Freight")
	driverID, phone, pin := office.addDriver("Abebe Kebede")
	d := e.signIn(phone, pin)

	report := service.DiagnosticsReport{DeviceID: d.device, Log: []service.DiagnosticsLine{
		{At: "2026-12-25T09:00:00Z", Kind: "sync_failed", Detail: "timed out"},
	}}
	headers := map[string]string{"Idempotency-Key": clientID(), "X-App-Platform": "android", "X-App-Version": "0.9.0"}
	var first, again struct {
		ID string `json:"id"`
	}
	const path = "/api/v1/driver/diagnostics"
	if st, _ := e.apiSending(http.MethodPost, path, d.token, headers, report, &first); st != http.StatusCreated || first.ID == "" {
		t.Fatalf("a report: status %d", st)
	}
	if st, h := e.apiSending(http.MethodPost, path, d.token, headers, report, &again); st != http.StatusCreated || again.ID != first.ID || h.Get("Idempotent-Replayed") != "true" {
		t.Errorf("sent again: status %d, %q, want %q", st, again.ID, first.ID)
	}
	if list := read[api.DriverDetail](office, "/api/v1/drivers/"+driverID).Reports; len(list) != 1 || list[0].Id.String() != first.ID {
		t.Errorf("the driver's reports: %+v", list)
	}
	kept := "/api/v1/drivers/" + driverID + "/reports/" + first.ID
	if res, body := office.fetch(kept); res.StatusCode != http.StatusOK || !strings.Contains(string(body), "timed out") {
		t.Errorf("the report: status %d %s", res.StatusCode, body)
	}
	other.refused("another company's report", http.StatusNotFound, "not_found", "GET", kept, nil, nil)
	if st := e.api(http.MethodPost, path, "", report, nil); st != http.StatusUnauthorized {
		t.Errorf("without a token: status %d", st)
	}
	if st := e.api(http.MethodPost, path, d.token, service.DiagnosticsReport{Log: make([]service.DiagnosticsLine, 2001)}, nil); st != http.StatusBadRequest {
		t.Errorf("a report of 2,001 lines: status %d", st)
	}

	// Twenty are kept, and those thirty days old go.
	for range 21 {
		if st := e.api(http.MethodPost, path, d.token, report, nil); st != http.StatusCreated {
			t.Fatalf("another report: status %d", st)
		}
	}
	count := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM driver_diagnostics WHERE driver_id = $1`, driverID)
	}
	if n := count(); n != 20 {
		t.Errorf("%d reports kept, want 20", n)
	}
	exec(t, `UPDATE driver_diagnostics SET created_at = NOW() - INTERVAL '31 days' WHERE driver_id = $1`, driverID)
	if err := e.svc.Jobs.Retention(everyone); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 0 {
		t.Errorf("%d reports left after 31 days", n)
	}
}
