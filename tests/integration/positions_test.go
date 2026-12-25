//go:build integration

package integration

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/service"
)

// TestPositionsInBatches (FR-025, FR-026): a tracking worker writes many
// phones' syncs together. Each company's go to it, the newest of each driver
// is kept, and a sync that can't be written fails alone: the others are in,
// and trying them all again adds nothing.
func TestPositionsInBatches(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	tracking := e.svc.Tracking

	type truck struct{ tenant, driver, shipment pgtype.UUID }
	var trucks []truck
	for _, name := range []string{"First Batch Freight", "Second Batch Freight"} {
		office := e.company(name)
		driverID, _, _ := office.addDriver("Driver of " + name)
		shipmentID, _ := office.book("Addis Ababa", "Adama", driverID)
		trucks = append(trucks, truck{
			scalar[pgtype.UUID](t, `SELECT tenant_id FROM shipments WHERE id = $1`, shipmentID),
			scalar[pgtype.UUID](t, `SELECT $1::uuid`, driverID), scalar[pgtype.UUID](t, `SELECT $1::uuid`, shipmentID),
		})
	}
	start := time.Now().Add(-100 * time.Hour).Truncate(time.Second)
	fixes := func(tr truck, from, n int) service.PositionBatch {
		b := service.PositionBatch{TenantID: tr.tenant, DriverID: tr.driver, DriverName: "Driver", DeviceID: "phone-" + tr.driver.String()}
		for i := from; i < from+n; i++ {
			speed := float64(i % 90)
			b.Pings = append(b.Pings, service.Ping{
				ClientID: uuid.NewString(), ShipmentID: tr.shipment, Lat: 9 - float64(i)*0.0001, Lng: 38.75,
				Speed: &speed, RecordedAt: start.Add(time.Duration(i) * time.Minute),
			})
		}
		return b
	}
	stored := func(tr truck) int64 {
		return scalar[int64](t, `SELECT count(*) FROM tracking_events WHERE tenant_id = $1 AND driver_id = $2 AND shipment_id = $3`, tr.tenant, tr.driver, tr.shipment)
	}
	newest := func(tr truck) time.Time {
		return scalar[time.Time](t, `SELECT recorded_at FROM driver_positions WHERE tenant_id = $1 AND driver_id = $2`, tr.tenant, tr.driver)
	}

	// The later sync first, as when a queue hands them out of order; and one
	// whose load has been deleted since.
	gone := fixes(truck{trucks[0].tenant, trucks[0].driver, pgtype.UUID{Bytes: uuid.New(), Valid: true}}, 900, 1)
	syncs := []service.PositionBatch{fixes(trucks[0], 20, 10), fixes(trucks[1], 0, 5), gone, fixes(trucks[0], 0, 20)}
	check := func(what string) {
		t.Helper()
		errs := tracking.StorePositions(ctx, syncs)
		for i, err := range errs {
			if (err != nil) != (i == 2) {
				t.Errorf("%s: sync %d: %v", what, i, err)
			}
		}
		if a, b := stored(trucks[0]), stored(trucks[1]); a != 30 || b != 5 {
			t.Errorf("%s: %d and %d positions, want 30 and 5", what, a, b)
		}
		if a, b := newest(trucks[0]), newest(trucks[1]); !a.Equal(start.Add(29*time.Minute)) || !b.Equal(start.Add(4*time.Minute)) {
			t.Errorf("%s: newest at %s and %s", what, a, b)
		}
	}
	check("first")
	check("again")

	// One phone with more than a statement holds, in a transaction of its own.
	many := fixes(trucks[1], 5, 5500)
	for i, err := range tracking.StorePositions(ctx, []service.PositionBatch{fixes(trucks[0], 30, 1), many, fixes(trucks[0], 31, 1)}) {
		if err != nil {
			t.Errorf("sync %d: %v", i, err)
		}
	}
	if a, b := stored(trucks[0]), stored(trucks[1]); a != 32 || b != 5505 {
		t.Errorf("%d and %d positions, want 32 and 5505", a, b)
	}

	// Workers given the same syncs, in different orders, don't deadlock.
	var wg sync.WaitGroup
	same := []service.PositionBatch{fixes(trucks[0], 40, 200), fixes(trucks[1], 6000, 200)}
	for range 4 {
		for _, order := range [][]service.PositionBatch{{same[0], same[1]}, {same[1], same[0]}} {
			wg.Go(func() {
				for i, err := range tracking.StorePositions(ctx, order) {
					if err != nil {
						t.Errorf("at once, sync %d: %v", i, err)
					}
				}
			})
		}
	}
	wg.Wait()
	if a, b := stored(trucks[0]), stored(trucks[1]); a != 232 || b != 5705 {
		t.Errorf("%d and %d positions, want 232 and 5705", a, b)
	}

	// When the database is what fails, every sync is to be tried again.
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	for i, err := range tracking.StorePositions(stopped, syncs[:2]) {
		if err == nil {
			t.Errorf("sync %d counted as stored without the database", i)
		}
	}
}
