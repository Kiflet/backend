package app

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

func TestCrew(t *testing.T) {
	p := databasetest.New()
	p.Finds["ListDrivers"] = []any{
		store.ListDriversRow{ID: uuid.New(), FullName: "Abebe", IsActive: true, OnDuty: true},
		store.ListDriversRow{ID: uuid.New(), FullName: "Bekele", IsActive: true},
	}
	p.Finds["CountVehiclesByTenant"] = []any{int64(3)}
	drivers, company := NewDrivers(DriversDeps{DB: p, Today: func() time.Time { return now }}), uuid.New()

	got, err := drivers.Crew(t.Context(), company)
	if err != nil || got.Vehicles != 3 || got.Active != 2 || got.OnDuty != 1 || len(got.Free) != 1 {
		t.Errorf("the crew: %+v, %v", got, err)
	}
	if of := databasetest.Last[store.ListDriversParams](t, p, "ListDrivers"); of.TenantID != company {
		t.Errorf("asked for the drivers of %+v", of)
	}
	if of := databasetest.Last[uuid.UUID](t, p, "CountVehiclesByTenant"); of != company {
		t.Errorf("counted the vehicles of %s", of)
	}
	for _, query := range []string{"CountVehiclesByTenant", "ListDrivers"} {
		p.Fails[query] = errLost
		if _, err := drivers.Crew(t.Context(), company); !errors.Is(err, errLost) {
			t.Errorf("when %s fails: %v", query, err)
		}
	}
}

func TestDriverNames(t *testing.T) {
	p, company, id := databasetest.New(), uuid.New(), uuid.New()
	p.Finds["ListDriverNames"] = []any{store.ListDriverNamesRow{ID: id, FullName: "Abebe", IsActive: true}}
	got, err := Fleet{}.DriverNames(t.Context(), p, company)
	if err != nil || len(got) != 1 || got[0] != (fleet.DriverName{ID: id, Name: "Abebe", Active: true}) {
		t.Errorf("the names: %+v, %v", got, err)
	}
	if of := databasetest.Last[uuid.UUID](t, p, "ListDriverNames"); of != company {
		t.Errorf("asked for the names of %s", of)
	}
	p.Fails["ListDriverNames"] = errLost
	if _, err := (Fleet{}).DriverNames(t.Context(), p, company); !errors.Is(err, errLost) {
		t.Errorf("when they can't be read: %v", err)
	}
}
