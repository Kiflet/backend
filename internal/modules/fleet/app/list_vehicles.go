package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet/domain"
)

// List is the vehicles page: one tab of it, narrowed by a search.
func (v *Vehicles) List(
	ctx context.Context, tenantID uuid.UUID, tab domain.Tab, search string,
) (domain.VehicleList, error) {
	all, err := v.fleet.All(ctx, v.db, tenantID)
	if err != nil {
		return domain.VehicleList{}, err
	}
	return domain.List(all, tab, search, v.today()), nil
}
