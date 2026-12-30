package http

import (
	"context"

	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// mostFree is how many drivers without a load the overview names.
const mostFree = 8

// FillOverview says who is at work, and who can take a load.
func (h *Handler) FillOverview(ctx context.Context, caller *identity.Principal, out *api.Overview) error {
	crew, err := h.crew.Crew(ctx, caller.TenantID)
	if err != nil {
		return err
	}
	out.Figures.Drivers, out.Figures.OnDuty = crew.Active, crew.OnDuty
	out.Setup.Driver, out.Setup.Vehicle = crew.Active > 0, crew.Vehicles > 0
	out.FreeDriverCount = len(crew.Free)
	out.FreeDrivers = make([]api.FreeDriver, min(len(crew.Free), mostFree))
	for i := range out.FreeDrivers {
		out.FreeDrivers[i] = h.freeDriver(crew.Free[i])
	}
	return nil
}

func (h *Handler) freeDriver(d domain.ListedDriver) api.FreeDriver {
	out := api.FreeDriver{
		Id: d.ID, Name: d.Name, Phone: d.Phone, Connection: h.connection(d.LastSyncAt()), Vehicle: vehicleOf(d),
	}
	if seen := d.LastSeen(h.today()); seen != nil {
		const km = 1000
		out.Near, out.NearKm, out.SeenAt = &seen.Town, new(seen.Meters/km), new(seen.At.UTC())
	}
	return out
}
