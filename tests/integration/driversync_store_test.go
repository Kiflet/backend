//go:build integration

package integration

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	driversyncstore "github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// TestPhonesOfAnotherCompany (FR-039): a driver's phones, reports and feed, asked for or
// written as if the driver were another company's, are never seen and never change, on a
// connection that sees every company's rows.
func TestPhonesOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Phones"), e.company("Asked Phones")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, phone, pin := theirs.addDriver("Haile Gebre")
	driver := uuid.MustParse(driverID)
	theirs.book("Addis Ababa", "Adama", driverID)
	d := e.signIn(phone, pin)
	d.syncAs(androidApp, api.SyncRequest{})
	var kept struct{ ID uuid.UUID }
	if st := e.api(http.MethodPost, "/api/v1/driver/diagnostics", d.token, map[string]any{"log": []struct{}{}}, &kept); st != http.StatusCreated {
		t.Fatalf("a report: status %d", st)
	}

	phones, q := driversyncapp.NewPhones(everyRow{pool}, time.Now), driversyncstore.New(everyRow{pool})
	seen := func(company uuid.UUID) (devices, reports, entries int, seq int64) {
		t.Helper()
		used, err := phones.List(everyone, company, driver)
		if err != nil {
			t.Fatal(err)
		}
		sent, err := phones.ListDiagnostics(everyone, company, driver)
		if err != nil {
			t.Fatal(err)
		}
		feed, err := q.ListFeedEntries(everyone, driversyncstore.ListFeedEntriesParams{DriverID: driver, TenantID: company, MaxEntries: 10})
		if err != nil {
			t.Fatal(err)
		}
		head, err := q.GetFeedHead(everyone, driversyncstore.GetFeedHeadParams{DriverID: driver, TenantID: company})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return len(used), len(sent), len(feed), head.Seq
	}
	devices, reports, entries, seq := seen(them)
	if devices != 1 || reports != 1 || entries == 0 || seq != int64(entries) {
		t.Fatalf("their own: %d phones, %d reports, %d entries up to %d", devices, reports, entries, seq)
	}
	if devices, reports, entries, seq := seen(us); devices+reports+entries != 0 || seq != 0 {
		t.Errorf("as ours: %d phones, %d reports, %d entries up to %d", devices, reports, entries, seq)
	}
	if _, err := phones.Diagnostics(everyone, us, driver, kept.ID); !errors.Is(err, driversyncapp.ErrNoReport) {
		t.Errorf("their report as ours: %v", err)
	}
	if _, err := phones.Diagnostics(everyone, them, driver, kept.ID); err != nil {
		t.Errorf("their own report: %v", err)
	}

	// Written as if the driver were ours.
	if err := q.AddFeedEntries(everyone, driversyncstore.AddFeedEntriesParams{
		DriverID: driver, TenantID: us, Kinds: []string{"shipment"}, RefIds: []uuid.UUID{uuid.New()},
		Ops: []string{"upsert"}, Reasons: []string{""},
	}); err != nil {
		t.Fatal(err)
	}
	asOurs := identity.Actor{TenantID: us, UserID: driver}
	if _, err := phones.KeepReport(everyone, asOurs, domain.App{}, domain.Report{}); err == nil {
		t.Error("a report of their driver was kept as ours")
	}
	if err := q.ReportDevice(everyone, driversyncstore.ReportDeviceParams{
		DriverID: driver, TenantID: us, DeviceID: d.device, Platform: "ios",
	}); err != nil {
		t.Fatal(err)
	}
	if err := phones.Forget(everyone, everyRow{pool}, us, driver); err != nil {
		t.Fatal(err)
	}
	if dev, rep, ent, s := seen(them); dev != devices || rep != reports || ent != entries || s != seq {
		t.Errorf("theirs after that: %d phones, %d reports, %d entries up to %d", dev, rep, ent, s)
	}
	if used, err := phones.List(everyone, them, driver); err != nil || used[0].App.Platform != "android" {
		t.Errorf("their phone: %+v, %v", used, err)
	}

	if err := phones.Forget(everyone, everyRow{pool}, them, driver); err != nil {
		t.Fatal(err)
	}
	if devices, reports, _, _ := seen(them); devices+reports != 0 {
		t.Errorf("once forgotten: %d phones, %d reports", devices, reports)
	}
}
