//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
)

func inDays(n int) string { return time.Now().AddDate(0, 0, n).Format("2006-01-02") }

// TestDriverLicence (FR-031): a driver's licence date is kept, the office is
// reminded 30 days before and again once it has run out, a driver whose
// licence has run out can't be given a trip, and recording the renewal
// clears it all.
func TestDriverLicence(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Licensed Haulage")
	driverID, phone, _ := office.addDriver("Birhanu Tadesse")
	path := "/api/v1/drivers/" + driverID
	edit := func(licence string) {
		t.Helper()
		office.call(http.StatusOK, "PATCH", path, fields{"licence_expires_on": licence}, nil)
	}
	licence := func() string {
		return scalar[string](t, `SELECT COALESCE(licence_expires_on::text, '') FROM users WHERE id = $1`, driverID)
	}
	open := func() string {
		return scalar[string](t, `SELECT COALESCE(string_agg(severity, ','), '') FROM alerts WHERE driver_id = $1 AND alert_type = 'licence_due' AND acknowledged_at IS NULL`, driverID)
	}

	if office.invalid("a day that doesn't exist", "licence_expires_on", "PATCH", path, fields{"licence_expires_on": "2026-02-31"}); licence() != "" {
		t.Errorf("a day that doesn't exist was kept: %q", licence())
	}
	edit(inDays(10))
	if licence() != inDays(10) {
		t.Fatalf("licence %q, want %s", licence(), inDays(10))
	}
	if due := read[api.DriverRoster](office, "/api/v1/drivers/roster").LicencesDue; len(due) != 1 || due[0].Id.String() != driverID || due[0].Licence.State.Code != "due" {
		t.Errorf("the roster should say the licence runs out soon: %+v", due)
	}

	for range 2 {
		if err := e.svc.Jobs.CheckPapers(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if got := open(); got != "warning" {
		t.Errorf("open licence alerts %q, want one warning", got)
	}

	// The office texts them to renew it.
	office.call(http.StatusOK, "POST", path+"/licence-reminder", nil, nil)
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE phone = $1 AND body LIKE '%your driving licence runs out%'`, phone); n != 1 {
		t.Errorf("%d reminders texted, want 1", n)
	}
	other := e.company("Prying Haulage")
	other.refused("another company's driver", http.StatusNotFound, "not_found", "POST", path+"/licence-reminder", nil, nil)
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE phone = $1 AND body LIKE '%licence%'`, phone); n != 1 {
		t.Error("another company texted the driver")
	}

	// It runs out: the reminder gives way to a critical alert, and the
	// driver can't be given a trip.
	exec(t, `UPDATE users SET licence_expires_on = CURRENT_DATE - 2 WHERE id = $1`, driverID)
	if err := e.svc.Jobs.CheckPapers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := open(); got != "critical" {
		t.Errorf("open licence alerts %q, want one critical", got)
	}
	id, _ := office.book("Addis Ababa", "Adama", "")
	why := office.invalid("a driver whose licence ran out", "driver_id", "POST", shipmentsPath+"/"+id+"/assign", fields{"driver_id": driverID})
	if !strings.Contains(why, "driving licence ran out on") {
		t.Errorf("the refusal should say why: %q", why)
	}
	if assigned := scalar[string](t, `SELECT COALESCE(driver_id::text, '') FROM shipments WHERE id = $1`, id); assigned != "" {
		t.Error("a driver whose licence ran out was given a trip")
	}

	// Renewed: the alert is resolved and the trip can be given.
	edit(inDays(365 * 5))
	if got := open(); got != "" {
		t.Errorf("open licence alerts after renewal: %q", got)
	}
	office.assign(id, driverID)
	if assigned := scalar[string](t, `SELECT COALESCE(driver_id::text, '') FROM shipments WHERE id = $1`, id); assigned != driverID {
		t.Error("the renewed driver couldn't be given the trip")
	}
}

// TestVehiclePapers (FR-032): a vehicle's insurance and inspection (ቦሎ)
// dates, and their reminders, which are about the vehicle and link to it.
func TestVehiclePapers(t *testing.T) {
	e := newEnv(t)
	ctx := everyone
	office := e.company("Inspected Freight")
	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{
		"plate": "3-B21876 AA", "type": "light_truck", "capacity_kg": 3500, "insurance_expires_on": inDays(400), "inspection_due_on": inDays(6),
	}, &truck)
	vehicleID := truck.Id.String()
	path := "/api/v1/vehicles/" + vehicleID
	if got := scalar[string](t, `SELECT insurance_expires_on::text || '|' || inspection_due_on::text FROM vehicles WHERE id = $1`, vehicleID); got != inDays(400)+"|"+inDays(6) {
		t.Fatalf("stored %q", got)
	}
	if due := read[api.Vehicles](office, "/api/v1/vehicles").PapersDue; len(due) != 1 || due[0].Paper.Code != "inspection" || due[0].Vehicle.Id != truck.Id {
		t.Errorf("the vehicles page should say the inspection is due: %+v", due)
	}

	if err := e.svc.Jobs.CheckPapers(ctx); err != nil {
		t.Fatal(err)
	}
	open := func() string {
		return scalar[string](t, `SELECT COALESCE(string_agg(alert_type || ':' || severity, ',' ORDER BY alert_type), '') FROM alerts WHERE vehicle_id = $1 AND acknowledged_at IS NULL`, vehicleID)
	}
	if got := open(); got != "inspection_due:warning" {
		t.Errorf("open alerts %q, want the inspection's", got)
	}
	if l := read[api.AlertList](office, "/api/v1/alerts"); len(l.Alerts) != 1 || l.Alerts[0].Vehicle == nil || l.Alerts[0].Vehicle.Id != truck.Id {
		t.Errorf("the alert should be about the vehicle: %+v", l.Alerts)
	}

	// Insurance lapses too: each paper has its own alert.
	office.call(http.StatusOK, "PATCH", path, fields{"insurance_expires_on": inDays(-1)}, nil)
	if err := e.svc.Jobs.CheckPapers(ctx); err != nil {
		t.Fatal(err)
	}
	if got := open(); got != "inspection_due:warning,insurance_due:critical" {
		t.Errorf("open alerts %q", got)
	}

	// Inspection done: only its alert is resolved.
	office.call(http.StatusOK, "PATCH", path, fields{"inspection_due_on": inDays(365)}, nil)
	if got := open(); got != "insurance_due:critical" {
		t.Errorf("after the inspection: %q", got)
	}
	office.invalid("a date that isn't one", "insurance_expires_on", "PATCH", path, fields{"insurance_expires_on": "next year"})
}
