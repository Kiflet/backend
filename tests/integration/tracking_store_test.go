//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	tenancyapp "github.com/kiflet/backend/internal/modules/tenancy/app"
	trackingapp "github.com/kiflet/backend/internal/modules/tracking/app"
)

// TestPositionsOfAnotherCompany (FR-028, FR-030): where a load's truck was and where a
// driver is, asked for as if they were another company's, are never seen, on a
// connection that sees every company's rows.
func TestPositionsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Tracks"), e.company("Asked Tracks")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, _, _ := theirs.addDriver("Tirunesh Dibaba")
	id, _ := theirs.book("Addis Ababa", "Adama", driverID)
	exec(t, `UPDATE shipments SET status = 'in_transit', created_at = now() - INTERVAL '3 hours', picked_up_at = now() - INTERVAL '2 hours' WHERE id = $1`, id)
	e.position(id, 9.0, 38.76, time.Hour)
	e.position(id, 8.75, 38.98, time.Minute)

	driver, load := uuid.MustParse(driverID), uuid.MustParse(id)
	left := time.Now().Add(-2 * time.Hour)
	trips := trackingapp.NewTrips(everyRow{pool}, time.Now)
	where := trackingapp.NewMap(everyRow{pool}, tenancyapp.NewCompanies(tenancyapp.CompaniesDeps{DB: everyRow{pool}}))
	for _, c := range []struct {
		name    string
		company uuid.UUID
		seen    int // positions of the trip
	}{{"their own", them, 2}, {"as ours", us, 0}} {
		// By the load and by its driver: each alone would find the truck.
		for what, sh := range map[string]shipments.Shipment{
			"the load":   {ID: load, TenantID: c.company, Status: shipments.StatusInTransit, CreatedAt: left, PickedUpAt: &left},
			"its driver": {ID: uuid.New(), TenantID: c.company, DriverID: &driver, Status: shipments.StatusInTransit, CreatedAt: left, PickedUpAt: &left},
		} {
			trail, _, err := trips.Trail(everyone, sh)
			if err != nil || len(trail) != c.seen {
				t.Errorf("%s, %s: %d positions, %v", c.name, what, len(trail), err)
			}
			if last, err := trips.LastFix(everyone, sh); err != nil || (last != nil) != (c.seen > 0) || (last != nil && last.Lat != 8.75) {
				t.Errorf("%s, %s: last at %+v, %v", c.name, what, last, err)
			}
		}
		if at, err := where.LastPosition(everyone, c.company, driver); err != nil || (at != nil) != (c.seen > 0) {
			t.Errorf("%s: the driver is at %+v, %v", c.name, at, err)
		}
		fleet, err := where.Fleet(everyone, c.company)
		if err != nil || (len(fleet.Drivers) == 1) != (c.seen > 0) || (len(fleet.Loads) == 1) != (c.seen > 0) {
			t.Errorf("%s: a map of %d drivers and %d loads, %v", c.name, len(fleet.Drivers), len(fleet.Loads), err)
		}
	}
}
