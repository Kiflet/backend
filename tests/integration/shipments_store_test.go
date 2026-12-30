//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	driversyncapp "github.com/kiflet/backend/internal/modules/driversync/app"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	proofapp "github.com/kiflet/backend/internal/modules/proof/app"
	"github.com/kiflet/backend/internal/modules/shipments"
	shipmentsapp "github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	trackingapp "github.com/kiflet/backend/internal/modules/tracking/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/storage"
)

// TestShipmentsOfAnotherCompany (FR-005): each of the queries behind booking,
// changing and assigning loads, asked by one company about another's, finds and
// changes nothing. The connection is one that sees every company's rows, so that
// it is the query that keeps them apart, and not only the wall in the database.
func TestShipmentsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Cargo"), e.company("Asked Cargo")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	var v api.VehicleDetail
	theirs.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-A71001 AA"}, &v)
	driverID, _, _ := theirs.addDriver("Derartu Tulu")
	driver := uuid.MustParse(driverID)
	theirs.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+driverID, fields{"vehicle_id": v.Id}, nil)
	id, number := theirs.book("Addis Ababa", "Adama", driverID)
	load := uuid.MustParse(id)

	ctx, q := t.Context(), store.New(pool)
	loads := shipmentsapp.New(events.New(false, nil, slog.New(slog.DiscardHandler)))
	kept := func() string {
		return scalar[string](t, `SELECT concat_ws(' ', status, version, driver_id, vehicle_id, customer_name, destination_city)
			FROM shipments WHERE id = $1`, load)
	}

	for what, find := range map[string]func(company uuid.UUID) (shipments.Shipment, error){
		"by its ID":     func(company uuid.UUID) (shipments.Shipment, error) { return loads.Get(ctx, pool, company, load) },
		"by its number": func(company uuid.UUID) (shipments.Shipment, error) { return loads.ByNumber(ctx, pool, company, number) },
		"to change it": func(company uuid.UUID) (shipments.Shipment, error) {
			return loads.GetForUpdate(ctx, pool, company, load)
		},
	} {
		if got, err := find(us); !errors.Is(err, shipments.ErrNoShipment) {
			t.Errorf("their load, %s: %+v, %v", what, got.TrackingNumber, err)
		}
		if got, err := find(them); err != nil || got.ID != load {
			t.Errorf("asked by themselves, %s: %+v, %v", what, got.TrackingNumber, err)
		}
	}

	// What their driver and their vehicle have now.
	for company, want := range map[uuid.UUID]int64{us: 0, them: 1} {
		n, err := q.CountActiveShipmentsByDriver(ctx, store.CountActiveShipmentsByDriverParams{DriverID: &driver, TenantID: company})
		if err != nil || n != want {
			t.Errorf("their driver's loads: %d, %v; want %d", n, err, want)
		}
	}
	aboard := func(company, driver uuid.UUID, but *uuid.UUID) store.GetVehicleLoadRow {
		t.Helper()
		row, err := q.GetVehicleLoad(ctx, store.GetVehicleLoadParams{TenantID: company, VehicleID: &v.Id, DriverID: driver, But: but})
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	if got := aboard(us, uuid.New(), nil); got != (store.GetVehicleLoadRow{}) {
		t.Errorf("aboard their vehicle: %+v", got)
	}
	if got := aboard(them, uuid.New(), nil); got.WeightKg == 0 || got.OtherDriver != "Derartu Tulu" {
		t.Errorf("asked by themselves: %+v", got)
	}
	if got := aboard(them, driver, nil); got.WeightKg == 0 || got.OtherDriver != "" {
		t.Errorf("for the same driver: %+v", got)
	}
	if got := aboard(them, driver, &load); got.WeightKg != 0 {
		t.Errorf("but for the load itself: %+v", got)
	}

	// How long their trips take.
	exec(t, `UPDATE shipments SET status = 'delivered', picked_up_at = now() - interval '3 hours', actual_delivery = now() WHERE id = $1`, load)
	for company, want := range map[uuid.UUID]int{us: 0, them: 1} {
		hours, err := q.RouteTransitHours(ctx, store.RouteTransitHoursParams{
			TenantID: company, OriginCity: new("Addis Ababa"), DestinationCity: new("Adama"),
		})
		if err != nil || len(hours) != want {
			t.Errorf("trips on their route: %v, %v; want %d", hours, err, want)
		}
	}

	was := kept()
	_, assigned := q.SetShipmentAssignment(ctx, store.SetShipmentAssignmentParams{ID: load, TenantID: us, Status: domain.StatusPending})
	_, moved := q.SetShipmentStatus(ctx, store.SetShipmentStatusParams{ID: load, TenantID: us, Status: domain.StatusCancelled})
	_, edited := q.UpdateShipmentDetails(ctx, store.UpdateShipmentDetailsParams{
		ID: load, TenantID: us, Priority: domain.PriorityNormal, CustomerName: "Ours", CustomerPhone: "0911223344",
	})
	for what, err := range map[string]error{"assigned": assigned, "moved": moved, "edited": edited} {
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("their load, %s: %v", what, err)
		}
	}
	if now := kept(); now != was {
		t.Errorf("their load was %q and is %q", was, now)
	}

	// The office's side of it, through the API.
	for _, ref := range []string{id, number} {
		for path, body := range map[string]fields{"/assign": {"driver_id": nil}, "/reopen": nil} {
			ours.refused("their load"+path, http.StatusNotFound, "not_found", "POST", "/api/v1/shipments/"+ref+path, nil, body)
		}
		ours.refused("their load changed", http.StatusNotFound, "not_found", "PATCH", "/api/v1/shipments/"+ref, nil, fields{"instructions": "Ours"})
	}
	ours.refused("a driver for their load", http.StatusNotFound, "not_found", "GET", "/api/v1/shipments/options?shipment="+id, nil, nil)
}

// TestMovesOfAnotherCompany (FR-005): the same for the queries behind a load's
// status, when it is expected, the link to confirm it, and what was heard of it
// from its driver's phone and texts.
func TestMovesOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Moves"), e.company("Asked Moves")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, phone, pin := theirs.addDriver("Derartu Tulu")
	driver := uuid.MustParse(driverID)
	id, _ := theirs.book("Addis Ababa", "Adama", driverID)
	load := uuid.MustParse(id)
	moved := clientID()
	e.signIn(phone, pin).status(moved, id, "in_transit")
	theirs.call(http.StatusOK, "POST", "/api/v1/sms/simulate", fields{"from": phone, "body": "3"}, nil)

	ctx, q := t.Context(), store.New(pool)
	before := time.Now().Add(-time.Hour)
	for company, there := range map[uuid.UUID]bool{us: false, them: true} {
		_, err := q.WasClientEventRefused(ctx, store.WasClientEventRefusedParams{TenantID: company, ShipmentID: load, ClientID: moved})
		if found := err == nil; found != there || !found && !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("what their driver's app sent: found %v, %v; want %v", found, err, there)
		}
		_, err = q.GetTextOfMove(ctx, store.GetTextOfMoveParams{
			TenantID: company, ShipmentID: load, DriverID: driver, Status: domain.StatusArrived, MadeAt: before,
		})
		if found := err == nil; found != there || !found && !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("what their driver texted: found %v, %v; want %v", found, err, there)
		}
		texted, err := q.OnlyTextedSince(ctx, store.OnlyTextedSinceParams{
			TenantID: company, ShipmentID: load, DriverID: driver,
			Since: scalar[time.Time](t, `SELECT occurred_at FROM shipment_events WHERE client_id = $1`, moved),
		})
		if err != nil || texted != there {
			t.Errorf("only by text since: %v, %v; want %v", texted, err, there)
		}
	}

	kept := func() string {
		return scalar[string](t, `SELECT concat_ws(' ', status, version, status_reason, status_changed_at, estimated_delivery, confirm_token)
			FROM shipments WHERE id = $1`, load)
	}
	was, at := kept(), time.Now()
	_, explained := q.SetShipmentStatusDetail(ctx, store.SetShipmentStatusDetailParams{ID: load, TenantID: us, StatusReason: new("weather")})
	_, dated := q.SetShipmentMoveTime(ctx, store.SetShipmentMoveTimeParams{
		ID: load, TenantID: us, Status: domain.StatusArrived, MadeAt: &before, IsLast: true,
	})
	_, expected := q.SetShipmentETA(ctx, store.SetShipmentETAParams{ID: load, TenantID: us, EstimatedDelivery: &at})
	for what, err := range map[string]error{"explained": explained, "dated": dated, "expected": expected} {
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Errorf("their load, %s: %v", what, err)
		}
	}
	if err := q.SetShipmentConfirmToken(ctx, store.SetShipmentConfirmTokenParams{ID: load, TenantID: us, ConfirmToken: new("ours")}); err != nil {
		t.Error(err)
	}
	if now := kept(); now != was {
		t.Errorf("their load was %q and is %q", was, now)
	}

	for path, body := range map[string]fields{
		"/status": {"status": "in_transit"}, "/cancel": {"reason": "other"}, "/notes": {"to": "office", "text": "Ours"},
	} {
		ours.refused("their load"+path, http.StatusNotFound, "not_found", "POST", "/api/v1/shipments/"+id+path, nil, body)
	}
}

// everyRow is the database without the wall between companies, nor a copy.
type everyRow struct{ *pgxpool.Pool }

func (everyRow) FromCopy(ctx context.Context, read func(context.Context) error) error {
	return read(ctx)
}

func (e everyRow) InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error {
	tx, err := e.Begin(ctx)
	if err != nil {
		return err
	}
	return database.Run(ctx, tx, fn)
}

// TestBoardOfAnotherCompany (FR-005): the list of loads, however it is narrowed,
// and the views saved of it, hold nothing of another company's; nor does one
// person's hold what a colleague saved.
func TestBoardOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Board"), e.company("Asked Board")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, _, _ := theirs.addDriver("Derartu Tulu")
	_, number := theirs.book("Addis Ababa", "Adama", driverID)

	ctx := t.Context()
	board := shipmentsapp.NewBoard(shipmentsapp.BoardDeps{
		DB: everyRow{pool}, Loads: shipmentsapp.New(events.New(false, nil, slog.New(slog.DiscardHandler))), Fleet: fleetapp.Fleet{},
	})
	for _, f := range []shipmentsapp.Filter{
		{}, {DriverID: uuid.MustParse(driverID)}, {Search: number}, {Search: "Derartu"}, {Origin: "Addis Ababa", Sort: "driver"},
	} {
		for company, want := range map[uuid.UUID]int{us: 0, them: 1} {
			found, total, err := board.List(ctx, company, f, 1, 10)
			if err != nil || len(found) != want || total != want {
				t.Errorf("%+v: found %d of %d, %v; want %d", f, len(found), total, err, want)
			}
			every := 0
			for l, err := range board.Every(ctx, company, f) {
				if err != nil || l.TrackingNumber != number || l.Driver != "Derartu Tulu" {
					t.Errorf("%+v, in a file: %+v, %v", f, l, err)
				}
				every++
			}
			if every != want {
				t.Errorf("%+v: %d in a file, want %d", f, every, want)
			}
		}
	}
	if counts, err := board.Counts(ctx, us); err != nil || len(counts) != 0 {
		t.Errorf("counted %v, %v", counts, err)
	}
	if names, err := board.Names(ctx, us); err != nil || len(names.Drivers) != 0 || len(names.Vehicles) != 0 {
		t.Errorf("to look by: %+v, %v", names, err)
	}

	person := func(company uuid.UUID) identity.Actor {
		return identity.Actor{TenantID: company, UserID: scalar[uuid.UUID](t, `SELECT id FROM users WHERE tenant_id = $1 AND role = 'admin'`, company)}
	}
	views := shipmentsapp.NewViews(pool)
	mine, err := views.Save(ctx, person(them), "Late", "tab=attention")
	if err != nil {
		t.Fatal(err)
	}
	colleague := identity.Actor{TenantID: them, UserID: uuid.MustParse(driverID)}
	for who, by := range map[string]identity.Actor{
		"another company's": person(us), "a colleague": colleague, "themselves elsewhere": {TenantID: us, UserID: person(them).UserID},
	} {
		if got, err := views.List(ctx, by); err != nil || len(got) != 0 {
			t.Errorf("%s lists %+v, %v", who, got, err)
		}
		if known, ok := apperror.As(views.Remove(ctx, by, mine.ID)); !ok || known.Kind != apperror.KindNotFound {
			t.Errorf("%s removes it: %v", who, known)
		}
	}
	if got, err := views.List(ctx, person(them)); err != nil || len(got) != 1 || got[0] != mine {
		t.Errorf("their own: %+v, %v", got, err)
	}
}

// paid is a company that may take on work.
type paid struct{}

func (paid) RequireWritable(context.Context, database.Conn, uuid.UUID) error { return nil }

// TestPageOfAnotherCompany (FR-010): what a load's page is gathered from, asked for
// as if the load were another company's, holds nothing of it: its history, who and
// what carries it, where it was seen and the proofs of its delivery.
func TestPageOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Page"), e.company("Asked Page")
	var truck api.VehicleDetail
	theirs.call(http.StatusCreated, "POST", "/api/v1/vehicles", map[string]any{"plate": "3-A 77001", "type": "trailer"}, &truck)
	driverID, phone, pin := theirs.addDriver("Derartu Tulu")
	id, _ := theirs.book("Addis Ababa", "Adama", "")
	theirs.call(http.StatusOK, "POST", shipmentsPath+"/"+id+"/assign", map[string]any{"driver_id": driverID, "vehicle_id": truck.Id}, nil)
	app := e.signIn(phone, pin)
	app.status(clientID(), id, "in_transit")
	exec(t, `UPDATE shipments SET created_at = now() - INTERVAL '3 hours', picked_up_at = now() - INTERVAL '1 hour' WHERE id = $1`, id)
	e.position(id, 8.75, 38.98, time.Minute)
	for _, recipient := range []string{"Almaz Desta", "Hana Girma"} { // the second is held
		app.pod(service.SyncPOD{ClientID: clientID(), ShipmentID: id, RecipientName: recipient, Photos: []string{signaturePNG}})
	}

	users, loads := identityapp.NewUsers(pool), shipmentsapp.New(events.New(false, nil, slog.New(slog.DiscardHandler)))
	page := shipmentsapp.NewPage(shipmentsapp.PageDeps{
		DB: everyRow{pool}, People: users, Phones: driversyncapp.New(everyRow{pool}, nil), Fleet: fleetapp.Fleet{},
		Papers:     shipmentsapp.NewPapers(shipmentsapp.PapersDeps{DB: everyRow{pool}, Loads: loads}),
		Deliveries: proofapp.NewProofs(proofapp.ProofsDeps{DB: everyRow{pool}}), Trail: trackingapp.NewTrips(everyRow{pool}, time.Now),
	})
	load, err := loads.Get(everyone, pool, uuid.MustParse(theirs.tenant()), uuid.MustParse(id))
	if err != nil {
		t.Fatal(err)
	}
	whole, err := page.Whole(everyone, load)
	if err != nil || whole.Driver == nil || whole.Vehicle == nil || len(whole.History) < 4 || whole.Seen == nil || whole.Proof == nil || len(whole.ToReview) != 1 {
		t.Errorf("their own: %+v, %v", whole, err)
	}
	if names, err := page.DriverNames(everyone, load.TenantID); err != nil || len(names) != 1 {
		t.Errorf("their drivers: %v, %v", names, err)
	}

	load.TenantID = uuid.MustParse(ours.tenant())
	whole, err = page.Whole(everyone, load)
	if err != nil || whole.Driver != nil || whole.Vehicle != nil || len(whole.History) != 0 || whole.Seen != nil || whole.Proof != nil || len(whole.ToReview) != 0 {
		t.Errorf("as ours: %+v, %v", whole, err)
	}
	if names, err := page.DriverNames(everyone, load.TenantID); err != nil || len(names) != 0 {
		t.Errorf("our drivers: %v, %v", names, err)
	}
}

// TestPapersOfAnotherCompany (FR-010): the documents and charges of a load, asked
// for by another company or as another load's, can't be found, read or removed, and
// none can be added.
func TestPapersOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Papers"), e.company("Asked Papers")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	id, _ := theirs.book("Addis Ababa", "Adama", "")
	second, _ := theirs.book("Addis Ababa", "Mojo", "")
	load, other := uuid.MustParse(id), uuid.MustParse(second)

	ctx, files := t.Context(), t.TempDir()
	disk, err := storage.NewLocalStorage(files)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.DiscardHandler)
	papers := shipmentsapp.NewPapers(shipmentsapp.PapersDeps{
		DB: everyRow{pool}, Loads: shipmentsapp.New(events.New(false, nil, log)), Standing: paid{},
		Files: disk, Audit: auditapp.NewLog(log), Log: log,
	})
	clerk := identity.Actor{TenantID: them, Name: "Almaz"}
	added, err := papers.AddDocument(ctx, clerk, shipmentsapp.Upload{Load: load, Kind: "customs", Content: pdf})
	if err != nil {
		t.Fatal(err)
	}
	if err := papers.AddCharge(ctx, clerk, load, "Freight", 900_000); err != nil {
		t.Fatal(err)
	}
	charges, _, err := papers.Charges(ctx, them, load)
	if err != nil || len(charges) != 1 {
		t.Fatalf("their charges: %+v, %v", charges, err)
	}

	for who, asked := range map[string]struct{ company, load uuid.UUID }{
		"another company": {us, load}, "as another load's": {them, other},
	} {
		by := identity.Actor{TenantID: asked.company, Name: "Bekele"}
		if got, err := papers.Documents(ctx, asked.company, asked.load); err != nil || len(got) != 0 {
			t.Errorf("%s lists %+v, %v", who, got, err)
		}
		if got, sum, err := papers.Charges(ctx, asked.company, asked.load); err != nil || len(got) != 0 || sum != 0 {
			t.Errorf("%s lists the charges %+v, %v", who, got, err)
		}
		_, _, opened := papers.OpenDocument(ctx, asked.company, asked.load, added.ID)
		for what, err := range map[string]error{
			"opens it": opened, "removes it": papers.RemoveDocument(ctx, by, asked.load, added.ID),
			"removes the charge": papers.RemoveCharge(ctx, by, asked.load, charges[0].ID),
		} {
			if known, ok := apperror.As(err); !ok || known.Kind != apperror.KindNotFound {
				t.Errorf("%s %s: %v", who, what, err)
			}
		}
	}
	stranger := identity.Actor{TenantID: us, Name: "Bekele"}
	if _, err := papers.AddDocument(ctx, stranger, shipmentsapp.Upload{Load: load, Kind: "other", Content: pdf}); !errors.Is(err, shipments.ErrNoShipment) {
		t.Errorf("another company adds a document: %v", err)
	}
	if err := papers.AddCharge(ctx, stranger, load, "Freight", 1); !errors.Is(err, shipments.ErrNoShipment) {
		t.Errorf("another company adds a charge: %v", err)
	}
	if kept, err := papers.Documents(ctx, them, load); err != nil || len(kept) != 1 || kept[0] != added {
		t.Errorf("their own: %+v, %v", kept, err)
	}
	if left := storedFiles(t, files); len(left) != 1 {
		t.Errorf("in storage: %v", left)
	}
}
