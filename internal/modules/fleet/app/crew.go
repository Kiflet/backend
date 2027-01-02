package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet/domain"
)

// CrewPage is what the overview says of a company's fleet.
type CrewPage struct {
	domain.Crew
	// Vehicles are how many it has in service.
	Vehicles int64
}

// Crew is who of a company's drivers is at work, and who can take a load.
func (d *Drivers) Crew(ctx context.Context, tenantID uuid.UUID) (CrewPage, error) {
	drivers, err := d.fleet.Drivers(ctx, d.db, tenantID, DriverFilter{})
	if err != nil {
		return CrewPage{}, err
	}
	vehicles, err := d.fleet.CountInService(ctx, d.db, tenantID)
	if err != nil {
		return CrewPage{}, fmt.Errorf("count the vehicles: %w", err)
	}
	return CrewPage{Crew: domain.CrewOf(drivers, d.today()), Vehicles: vehicles}, nil
}
