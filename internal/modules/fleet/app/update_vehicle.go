package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/fleet/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// VehicleChange is a change to a vehicle.
type VehicleChange struct {
	ID uuid.UUID
	// Expected are the versions it may be made to.
	Expected versions.Expected
	// Apply is given the vehicle as it is, held so that nobody else changes it
	// meanwhile, and makes it what it becomes.
	Apply func(*domain.Details)
}

// Update changes a vehicle. Taking it out of service takes it from the drivers
// whose usual vehicle it was.
func (v *Vehicles) Update(ctx context.Context, by identity.Actor, c VehicleChange) error {
	if !by.CanManageFleet() {
		return identity.ErrNotAllowed
	}
	return v.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		was, err := hold(ctx, tx, by.TenantID, c.ID)
		if err != nil {
			return err
		}
		if err := c.Expected.Check(was.Version); err != nil {
			return err
		}
		details := was.Details()
		c.Apply(&details)
		now, err := details.Check()
		if err != nil {
			return err
		}
		if err := save(ctx, tx, by.TenantID, c.ID, now); err != nil {
			return err
		}
		if err := v.settle(ctx, tx, by.TenantID, was, now); err != nil {
			return err
		}
		v.audit.Write(ctx, tx, audit.Entry{
			Action: "vehicle_updated", EntityType: "vehicle", EntityID: c.ID,
			OldValue: auditedOf(was.Vehicle), NewValue: auditedOf(now),
		}.By(by))
		return nil
	})
}

// hold is a vehicle about to be changed, held until the transaction ends.
func hold(ctx context.Context, tx *database.Tx, tenantID, id uuid.UUID) (fleet.Vehicle, error) {
	row, err := store.New(tx).GetVehicleForUpdate(ctx, store.GetVehicleForUpdateParams{ID: id, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return fleet.Vehicle{}, fleet.ErrNoVehicle
	}
	if err != nil {
		return fleet.Vehicle{}, fmt.Errorf("hold a vehicle: %w", err)
	}
	return vehicleOf(row), nil
}

func save(ctx context.Context, tx *database.Tx, tenantID, id uuid.UUID, v domain.Vehicle) error {
	_, err := store.New(tx).UpdateVehicle(ctx, store.UpdateVehicleParams{
		ID: id, TenantID: tenantID,
		PlateNumber:        v.Plate,
		VehicleType:        recorded(string(v.Type)),
		CapacityKg:         recorded(v.CapacityKg),
		IsActive:           v.InService,
		InsuranceExpiresOn: v.InsuredUntil,
		InspectionDueOn:    v.InspectionDue,
	})
	if err != nil {
		return fmt.Errorf("change a vehicle: %w", plateTaken(err))
	}
	return nil
}

// settle does what follows from a change: a vehicle taken out of service has
// no drivers and needs no papers, and a paper with a new date is renewed.
func (v *Vehicles) settle(
	ctx context.Context, tx *database.Tx, tenantID uuid.UUID, was fleet.Vehicle, now domain.Vehicle,
) error {
	retired := was.InService && !now.InService
	if retired {
		err := store.New(tx).ClearVehicleFromDrivers(ctx, store.ClearVehicleFromDriversParams{
			TenantID: tenantID, VehicleID: &was.ID,
		})
		if err != nil {
			return fmt.Errorf("take a vehicle from its drivers: %w", err)
		}
	}
	for _, p := range []struct {
		paper    domain.Paper
		was, now *time.Time
	}{
		{domain.Insurance, was.InsuredUntil, now.InsuredUntil},
		{domain.Inspection, was.InspectionDue, now.InspectionDue},
	} {
		if !retired && valueOf(p.was).Equal(valueOf(p.now)) {
			continue
		}
		if err := v.alerts.PaperRenewed(ctx, tx, tenantID, p.paper, was.ID); err != nil {
			return fmt.Errorf("take back the alerts about a vehicle's %s: %w", p.paper, err)
		}
	}
	return nil
}

// audited is a vehicle as the audit log keeps it.
type audited struct {
	Plate      string `json:"plate"`
	Active     bool   `json:"active"`
	Insurance  string `json:"insurance"`
	Inspection string `json:"inspection"`
}

func auditedOf(v domain.Vehicle) audited {
	return audited{
		Plate: v.Plate, Active: v.InService,
		Insurance: domain.FormatDay(v.InsuredUntil), Inspection: domain.FormatDay(v.InspectionDue),
	}
}
