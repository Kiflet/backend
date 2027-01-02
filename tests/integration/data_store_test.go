//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	billingapp "github.com/kiflet/backend/internal/modules/billing/app"
	"github.com/kiflet/backend/internal/modules/data/store"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	notifyapp "github.com/kiflet/backend/internal/modules/notify/app"
	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	reports "github.com/kiflet/backend/internal/modules/reports/store"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	shipments "github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
)

// held is a company with one of everything that an export holds: a load that a driver
// delivered with their vehicle, its document and its charge.
type held struct {
	id, load, driver, vehicle uuid.UUID
	phone                     string
}

func (e *env) holding(name string) held {
	t := e.t
	t.Helper()
	office := e.company(name)
	driverID, phone, pin := office.addDriver("Derartu Tulu")
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-B21456 AA", "type": "light_truck"}, nil)
	id, _ := office.book("Addis Ababa", "Adama", driverID)
	if r := e.signIn(phone, pin).pod(api.SyncPOD{ShipmentId: id, RecipientName: "Almaz Desta"}); !r.Ok {
		t.Fatalf("the delivery: %+v", r)
	}
	h := held{
		id: uuid.MustParse(office.tenant()), load: uuid.MustParse(id), driver: uuid.MustParse(driverID), phone: phone,
		vehicle: uuid.MustParse(scalar[string](t, `SELECT id::text FROM vehicles WHERE tenant_id = $1`, office.tenant())),
	}
	exec(t, `UPDATE shipments SET vehicle_id = $2 WHERE id = $1`, h.load, h.vehicle)
	exec(t, `INSERT INTO shipment_documents (tenant_id, shipment_id, kind, name, storage_key, content_type, size_bytes)
		VALUES ($1, $2, 'waybill', 'Way bill.pdf', 'theirs.pdf', 'application/pdf', 5)`, h.id, h.load)
	exec(t, `INSERT INTO shipment_charges (tenant_id, shipment_id, description, amount_santim) VALUES ($1, $2, 'Transport', 1250000)`,
		h.id, h.load)
	return h
}

// TestExportOfAnotherCompany (FR-005, FR-041 AC-041.5): each of the queries behind the download
// of a company's data finds that company's rows, and none of another's, on a connection that
// sees every company's.
func TestExportOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us := uuid.MustParse(e.company("Asking Exports").tenant())
	them := e.holding("Asked Exports")
	q := store.New(pool)
	for company, want := range map[uuid.UUID]int{us: 0, them.id: 1} {
		found := func(what string, n int, err error) {
			t.Helper()
			if err != nil || n != want {
				t.Errorf("%s, by %v: %d, %v; want %d", what, company, n, err, want)
			}
		}
		loads, err := q.ExportShipments(everyone, company)
		found("loads", len(loads), err)
		deliveries, err := q.ExportDeliveries(everyone, company)
		found("deliveries", len(deliveries), err)
		vehicles, err := q.ExportVehicles(everyone, company)
		found("vehicles", len(vehicles), err)
		documents, err := q.ExportDocuments(everyone, company)
		found("documents", len(documents), err)
		charges, err := q.ExportCharges(everyone, company)
		found("charges", len(charges), err)
		people, err := q.ExportPeople(everyone, company) // its owner too
		found("people", len(people)-1, err)
		events, err := q.ExportEvents(everyone, company)
		found("history", min(len(events), 1), err)
	}

	size, err := q.HoldCompany(everyone, them.id)
	if want := (store.HoldCompanyRow{Name: "Asked Exports", Shipments: 1, People: 2, Vehicles: 1}); err != nil || size != want {
		t.Errorf("what goes with them: %+v, %v", size, err)
	}
	if _, err := q.HoldCompany(everyone, uuid.New()); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("a company that isn't there: %v", err)
	}
}

// TestForgettingAnotherCompany (FR-005, FR-041 AC-041.6): what each module removes of a person
// or a company, asked for with another company's ID, stays.
func TestForgettingAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us := uuid.MustParse(e.company("Asking Removals").tenant())
	them := e.holding("Asked Removals")
	db, loads, deliveries := everyRow{pool}, shipmentsapp.Service{}, &proofapp.Proofs{}
	texts, emails, operator := &notifyapp.Texts{}, &notifyapp.Emails{}, &billingapp.Operator{}
	exec(t, `UPDATE users SET is_active = false WHERE id = $1`, them.driver)
	exec(t, `INSERT INTO emails (tenant_id, to_address, subject, body, purpose, status)
		VALUES ($1, 'derartu@example.com', 'Hello', 'Hello', 'test', 'sent')`, them.id)
	exec(t, `INSERT INTO sms_messages (tenant_id, direction, phone, body, purpose, status)
		VALUES ($1, 'outbound', $2, 'Hello', 'test', 'sent')`, them.id, them.phone)
	exec(t, `INSERT INTO invoices (tenant_id, number, kind, status, plan, billing_cycle, customer_name, lines, subtotal_santim, vat_santim, total_santim, due_at)
		VALUES ($1, 'THEIRS-1', 'subscription', 'open', 'business', 'monthly', 'Asked Removals', '[]', 100, 15, 115, now())`, them.id)

	kept := func() string {
		return scalar[string](t, `SELECT concat_ws(' ',
			(SELECT full_name FROM users WHERE id = $2),
			(SELECT count(*) FROM shipment_events WHERE tenant_id = $1 AND actor_id = $2 AND actor_name = 'Derartu Tulu') > 0,
			(SELECT count(*) FROM emails WHERE tenant_id = $1 AND to_address = 'derartu@example.com'),
			(SELECT count(*) FROM sms_messages WHERE tenant_id = $1 AND phone = $3) > 0,
			(SELECT status FROM invoices WHERE number = 'THEIRS-1'))`, them.id, them.driver, them.phone)
	}
	// remove is everything that is removed of theirs, in company's name.
	remove := func(company uuid.UUID) (files, invoices []string, person error) {
		t.Helper()
		err := db.InTx(everyone, func(ctx context.Context, tx *database.Tx) error {
			if err := store.New(tx).AllowForgetting(ctx); err != nil {
				return err
			}
			documents, err := loads.Documents(ctx, tx, company)
			if err != nil {
				return err
			}
			pictures, err := deliveries.Pictures(ctx, tx, company)
			if err != nil {
				return err
			}
			files = slices.Concat(documents, pictures)
			if invoices, err = operator.CancelOpen(ctx, tx, company); err != nil {
				return err
			}
			if person = (identityapp.Users{}).Forget(ctx, tx, company, them.driver, "Former driver"); person != nil &&
				!errors.Is(person, identity.ErrNoUser) {
				return person
			}
			return errors.Join(
				loads.Rename(ctx, tx, company, them.driver, "Former driver"),
				texts.Forget(ctx, tx, company, them.phone), emails.Forget(ctx, tx, company, "derartu@example.com"),
			)
		})
		if err != nil {
			t.Fatal(err)
		}
		return files, invoices, person
	}

	was := kept()
	if was != "Derartu Tulu t 1 t open" {
		t.Fatalf("they have %q", was)
	}
	files, invoices, person := remove(us)
	if len(files) != 0 || len(invoices) != 0 || !errors.Is(person, identity.ErrNoUser) {
		t.Errorf("as ours: files %v, invoices %v, their driver %v", files, invoices, person)
	}
	if now := kept(); now != was {
		t.Errorf("they had %q and have %q", was, now)
	}
	files, invoices, person = remove(them.id)
	if len(files) != 2 || !slices.Contains(files, "theirs.pdf") || !slices.Equal(invoices, []string{"THEIRS-1"}) || person != nil {
		t.Errorf("as theirs: files %v, invoices %v, their driver %v", files, invoices, person)
	}
	if now := kept(); now != "Former driver f 0 f void" {
		t.Errorf("once removed they have %q", now)
	}
}

// TestReportsOfAnotherCompany (FR-005, FR-034): each of the figures of a report, and of a
// driver's and a vehicle's page, counts that company's loads and none of another's.
func TestReportsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us := uuid.MustParse(e.company("Asking Reports").tenant())
	them := e.holding("Asked Reports")
	db := everyRow{pool}
	q, carried := reports.New(pool), shipments.New(pool)
	from, to := time.Now().AddDate(0, 0, -1), time.Now().AddDate(0, 0, 1)
	for company, want := range map[uuid.UUID]int64{us: 0, them.id: 1} {
		counted := func(what string, n int64, err error) {
			t.Helper()
			if err != nil || n != want {
				t.Errorf("%s, by %v: %d, %v; want %d", what, company, n, err, want)
			}
		}
		sum, err := q.Summary(everyone, reports.SummaryParams{TenantID: company, DateFrom: from, DateTo: to, DriverID: &them.driver})
		counted("booked", sum.Created, err)
		counted("delivered", sum.Delivered, err)
		counted("with proof", sum.WithPod, err)
		days, err := q.DeliveriesPerDay(everyone, reports.DeliveriesPerDayParams{
			Tz: "Africa/Addis_Ababa", TenantID: company, DateFrom: from, DateTo: to, DriverID: &them.driver,
		})
		var delivered int64
		for _, d := range days {
			delivered += d.Delivered
		}
		counted("delivered, day by day", delivered, err)
		drivers, err := q.ListDrivers(everyone, reports.ListDriversParams{TenantID: company, DateFrom: from, DateTo: to, DriverID: &them.driver})
		counted("drivers", int64(len(drivers)), err)
		routes, err := q.ListRoutes(everyone, reports.ListRoutesParams{TenantID: company, DateFrom: from, DateTo: to, DriverID: &them.driver})
		counted("routes", int64(len(routes)), err)
		customers, err := q.ListCustomers(everyone, reports.ListCustomersParams{TenantID: company, DateFrom: from, DateTo: to, DriverID: &them.driver})
		counted("customers", int64(len(customers)), err)
		names, err := fleetapp.Fleet{}.DriverNames(everyone, db, company)
		counted("drivers to choose from", int64(len(names)), err)

		has, err := carried.CountCarriedByDriver(everyone, shipments.CountCarriedByDriverParams{
			DriverID: &them.driver, TenantID: company, DayBegan: from, MonthBegan: from,
		})
		counted("what the driver delivered", has.Total, err)
		counted("what they delivered today", has.Today, err)
		went, err := carried.SummariseDriver(everyone, shipments.SummariseDriverParams{DriverID: &them.driver, TenantID: company, Since: from})
		counted("how the driver did", went.Delivered, err)
		trips, err := carried.ListRecentShipmentsByVehicle(everyone, shipments.ListRecentShipmentsByVehicleParams{
			VehicleID: &them.vehicle, TenantID: company, Limit: 5,
		})
		counted("what the vehicle carried", int64(len(trips)), err)
	}

	exec(t, `UPDATE shipments SET status = 'cancelled', status_reason = 'other', status_changed_at = now() WHERE id = $1`, them.load)
	for company, want := range map[uuid.UUID]int{us: 0, them.id: 1} {
		why, err := q.ListCancellations(everyone, reports.ListCancellationsParams{TenantID: company, DateFrom: from, DateTo: to})
		if err != nil || len(why) != want {
			t.Errorf("cancelled, by %v: %+v, %v; want %d", company, why, err, want)
		}
	}
}

// TestDriversDayBeginsAtTheirMidnight (FR-034): what a driver delivered today and this month
// is counted from midnight in Addis Ababa, which comes three hours before UTC's.
func TestDriversDayBeginsAtTheirMidnight(t *testing.T) {
	e := newEnv(t)
	h := e.holding("Night Freight")
	addis, err := time.LoadLocation("Africa/Addis_Ababa")
	if err != nil {
		t.Fatal(err)
	}
	// It is two in the morning on New Year's Day, and still the old year in UTC.
	carried := shipmentsapp.NewCarried(everyRow{pool}, func() time.Time { return time.Date(2027, 1, 1, 2, 0, 0, 0, addis) })
	for _, tt := range []struct {
		delivered    time.Time
		today, month int64
	}{
		{time.Date(2027, 1, 1, 0, 30, 0, 0, addis), 1, 1},
		{time.Date(2026, 12, 31, 23, 30, 0, 0, addis), 0, 0},
	} {
		exec(t, `UPDATE shipments SET actual_delivery = $2 WHERE id = $1`, h.load, tt.delivered)
		got, err := carried.DriverRecord(everyone, h.id, h.driver, time.Now().AddDate(0, 0, -90))
		if err != nil || got.DeliveredToday != tt.today || got.DeliveredThisMonth != tt.month || got.DeliveredInAll != 1 {
			t.Errorf("delivered at %v: %+v, %v; want %d today, %d this month", tt.delivered, got, err, tt.today, tt.month)
		}
	}
}
