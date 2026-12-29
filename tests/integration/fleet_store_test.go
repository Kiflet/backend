//go:build integration

package integration

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
)

// TestFleetOfAnotherCompany (FR-005): each of the fleet module's queries, asked
// by one company about another's vehicle and driver, finds and changes
// nothing. The connection is one that sees every company's rows, so that it
// is the query that keeps them apart, and not only the wall in the database.
func TestFleetOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Freight"), e.company("Asked Freight")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	var v api.VehicleDetail
	theirs.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-A70001 AA"}, &v)
	id, _, _ := theirs.addDriver("Tirunesh Dibaba")
	driver := uuid.MustParse(id)
	theirs.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+id, fields{"vehicle_id": v.Id, "licence_expires_on": inDays(90)}, nil)

	ctx := t.Context()
	var conn database.Conn = pool
	var f fleetapp.Fleet
	profile := func() string {
		return scalar[string](t, `SELECT concat_ws(' ', vehicle_id, licence_expires_on, language, app_vibrate) FROM users WHERE id = $1`, driver)
	}

	if _, err := f.Vehicle(ctx, conn, us, v.Id); !errors.Is(err, fleet.ErrNoVehicle) {
		t.Errorf("their vehicle: %v, want %v", err, fleet.ErrNoVehicle)
	}
	if got, err := f.Vehicle(ctx, conn, them, v.Id); err != nil || got.Plate != "3-A70001 AA" {
		t.Errorf("asked by themselves: %+v, %v", got, err)
	}
	if got, err := f.InService(ctx, conn, us); err != nil || len(got) != 0 {
		t.Errorf("vehicles in service: %+v, %v", got, err)
	}
	if n, err := f.CountInService(ctx, conn, us); err != nil || n != 0 {
		t.Errorf("counted %d, %v", n, err)
	}
	if got, err := f.All(ctx, conn, us); err != nil || len(got) != 0 {
		t.Errorf("the vehicles page: %+v, %v", got, err)
	}
	if got, err := f.Plates(ctx, conn, us, []uuid.UUID{v.Id}); err != nil || len(got) != 0 {
		t.Errorf("plates: %v, %v", got, err)
	}
	if got, err := f.Drivers(ctx, conn, us, fleetapp.DriverFilter{}); err != nil || len(got) != 0 {
		t.Errorf("the drivers page: %+v, %v", got, err)
	}
	if got, err := f.Driver(ctx, conn, us, driver); !errors.Is(err, fleet.ErrNoDriver) {
		t.Errorf("one of their drivers: %+v, %v", got, err)
	}
	if got, err := f.Driver(ctx, conn, them, driver); err != nil || got.Vehicle == nil || got.Vehicle.Plate != "3-A70001 AA" {
		t.Errorf("asked by themselves: %+v, %v", got, err)
	}
	if got, err := identityapp.NewUsers(pool).Account(ctx, conn, us, driver); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("their driver's account: %+v, %v", got, err)
	}
	if got, err := f.DriversToAssign(ctx, conn, us); err != nil || len(got) != 0 {
		t.Errorf("drivers to give a load to: %+v, %v", got, err)
	}
	err := inTx{}.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if got, err := f.HoldDriver(ctx, tx, us, driver); !errors.Is(err, fleet.ErrNoDriver) {
			t.Errorf("their driver, held: %+v, %v", got, err)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}

	was := profile()
	for what, err := range map[string]error{
		"their profile":  store.New(conn).SetDriverProfile(ctx, store.SetDriverProfileParams{ID: driver, TenantID: us}),
		"their settings": f.SetDriverAppSettings(ctx, conn, us, driver, fleet.AppSettings{Language: new("am"), Vibrate: new(false)}),
	} {
		if err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	if now := profile(); now != was {
		t.Errorf("their driver's profile was %q and is %q", was, now)
	}

	// The office's side of it, through the API.
	ours.refused("a text to their driver", http.StatusNotFound, "not_found", "POST", "/api/v1/drivers/"+id+"/licence-reminder", nil, nil)
	for path, body := range map[string]fields{"/active": {"active": false}, "/reset": nil, "/anonymise": nil} {
		ours.refused("their driver"+path, http.StatusNotFound, "not_found", "POST", "/api/v1/drivers/"+id+path, nil, body)
	}
	ours.refused("their driver changed", http.StatusNotFound, "not_found", "PATCH", "/api/v1/drivers/"+id, nil, fields{"full_name": "Ours"})
	ours.refused("their driver's page", http.StatusNotFound, "not_found", "GET", "/api/v1/drivers/"+id, nil, nil)
	ours.refused("their vehicle taken out of service", http.StatusNotFound, "not_found", "PATCH", "/api/v1/vehicles/"+v.Id.String(), nil, fields{"in_service": false})
	if got := theirs.vehicle(v.Id); !got.InService || len(got.Drivers) != 1 {
		t.Errorf("their vehicle afterwards: %+v", got)
	}
}

// TestVehicleOutOfService (FR-005): it leaves only its own drivers without a
// usual vehicle, and the office is no longer reminded of its papers.
func TestVehicleOutOfService(t *testing.T) {
	e := newEnv(t)
	office := e.company("Retiring Freight")
	var old, kept api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-A70002 AA", "inspection_due_on": inDays(3)}, &old)
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", fields{"plate": "3-A70003 AA", "inspection_due_on": inDays(3)}, &kept)
	first, _, _ := office.addDriver("Haile Gebrselassie")
	second, _, _ := office.addDriver("Kenenisa Bekele")
	office.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+first, fields{"vehicle_id": old.Id}, nil)
	office.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+second, fields{"vehicle_id": kept.Id}, nil)
	if err := e.svc.Jobs.CheckPapers(everyone); err != nil {
		t.Fatal(err)
	}
	open := func(v uuid.UUID) int {
		return scalar[int](t, `SELECT count(*)::int FROM alerts WHERE vehicle_id = $1 AND acknowledged_at IS NULL`, v)
	}
	if a, b := open(old.Id), open(kept.Id); a != 1 || b != 1 {
		t.Fatalf("reminders: %d and %d, want one of each", a, b)
	}

	office.call(http.StatusOK, "PATCH", "/api/v1/vehicles/"+old.Id.String(), fields{"in_service": false}, nil)
	if a, b := open(old.Id), open(kept.Id); a != 0 || b != 1 {
		t.Errorf("reminders afterwards: %d and %d, want none and one", a, b)
	}
	if n := len(office.vehicle(old.Id).Drivers); n != 0 {
		t.Errorf("it still has %d drivers", n)
	}
	if n := len(office.vehicle(kept.Id).Drivers); n != 1 {
		t.Errorf("the other has %d drivers, want its own", n)
	}
}

// vehicle is a vehicle's page.
func (b *browser) vehicle(id uuid.UUID) (out api.VehicleDetail) {
	b.call(http.StatusOK, "GET", "/api/v1/vehicles/"+id.String(), nil, &out)
	return out
}
