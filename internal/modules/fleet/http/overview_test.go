package http

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// atWork plays who is at work.
type atWork struct{ page app.CrewPage }

func (c atWork) Crew(_ context.Context, tenantID uuid.UUID) (app.CrewPage, error) {
	if tenantID != company {
		return app.CrewPage{}, errors.New("another company's")
	}
	return c.page, nil
}

func TestFillOverview(t *testing.T) {
	seen := today.Add(-2 * time.Hour)
	near := domain.ListedDriver{
		ID: uuid.New(), Name: "Abebe", Phone: new("0911223344"), Vehicle: &domain.UsualVehicle{ID: truck, Plate: "3-A1 AA"},
		App:      &domain.DriverApp{LastSyncAt: today.Add(-30 * 24 * time.Hour)},
		Position: &domain.DriverPosition{Lat: 8.59, Lng: 39.27, At: seen},
	}
	unseen := domain.ListedDriver{Name: "Bekele"}
	page := app.CrewPage{Vehicles: 2, Crew: domain.Crew{Active: 12, OnDuty: 11, Free: []domain.ListedDriver{near, unseen}}}
	for range 8 {
		page.Free = append(page.Free, unseen)
	}
	h := New(Deps{Crew: atWork{page}, Today: func() time.Time { return today }})

	out := api.Overview{Setup: &api.OverviewSetup{}}
	if err := h.FillOverview(t.Context(), &identity.Principal{TenantID: company}, &out); err != nil {
		t.Fatal(err)
	}
	if out.Figures.Drivers != 12 || out.Figures.OnDuty != 11 || !out.Setup.Driver || !out.Setup.Vehicle {
		t.Errorf("the figures: %+v, %+v", out.Figures, out.Setup)
	}
	if out.FreeDriverCount != 10 || len(out.FreeDrivers) != 8 {
		t.Errorf("%d of %d free drivers are named, want 8 of 10", len(out.FreeDrivers), out.FreeDriverCount)
	}
	d := out.FreeDrivers[0]
	if d.Id != near.ID || d.Name != "Abebe" || *d.Phone != "0911223344" || d.Connection.Code != "offline" || d.Vehicle.Plate != "3-A1 AA" {
		t.Errorf("a driver: %+v", d)
	}
	if d.Near == nil || *d.Near != "Adama" || *d.NearKm < 5.4 || *d.NearKm > 5.7 || !d.SeenAt.Equal(seen) {
		t.Errorf("was last seen: %+v", d)
	}
	if d := out.FreeDrivers[1]; d.Near != nil || d.NearKm != nil || d.SeenAt != nil || d.Vehicle != nil || d.Connection.Code != "never" {
		t.Errorf("a driver who was never seen: %+v", d)
	}

	if err := h.FillOverview(t.Context(), &identity.Principal{TenantID: uuid.New()}, &out); err == nil {
		t.Error("another company's crew was given")
	}
	h = New(Deps{Crew: atWork{}, Today: func() time.Time { return today }})
	out = api.Overview{Setup: &api.OverviewSetup{}}
	if err := h.FillOverview(t.Context(), &identity.Principal{TenantID: company}, &out); err != nil ||
		out.FreeDrivers == nil || out.Setup.Driver || out.Setup.Vehicle {
		t.Errorf("a new company: %+v, %v", out, err)
	}
}
