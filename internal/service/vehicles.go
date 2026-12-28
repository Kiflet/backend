package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/fleet"
	fleetdomain "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/database"
)

// The vehicle types and form are the fleet module's (fleet/domain).
var (
	VehicleTypes     = fleetdomain.VehicleTypes
	VehicleTypeLabel = fleetdomain.VehicleTypeLabel
)

// VehicleService manages the fleet (FR-005).
type VehicleService struct{ *core }

// VehicleInput is the add/edit vehicle form.
type VehicleInput = fleet.VehicleForm

// List returns every vehicle with its drivers and current load.
func (s *VehicleService) List(ctx context.Context, tenantID uuid.UUID) ([]db.ListVehiclesWithDriversRow, error) {
	return s.q.ListVehiclesWithDrivers(ctx, tenantID)
}

// Active returns vehicles in service, for pickers.
func (s *VehicleService) Active(ctx context.Context, tenantID uuid.UUID) ([]db.Vehicle, error) {
	return s.activeVehicles(ctx, s.q, tenantID)
}

// Count is how many vehicles the company has, in service or not.
func (s *VehicleService) Count(ctx context.Context, tenantID uuid.UUID) (int64, error) {
	return s.fleet.CountVehicles(ctx, s.q.Conn(), tenantID)
}

// Get loads one vehicle.
func (s *VehicleService) Get(ctx context.Context, tenantID, id uuid.UUID) (db.Vehicle, error) {
	return s.vehicle(ctx, s.q, tenantID, id)
}

// Recent lists a vehicle's latest shipments.
func (s *VehicleService) Recent(ctx context.Context, tenantID, id uuid.UUID) ([]db.ListRecentShipmentsByVehicleRow, error) {
	return s.q.ListRecentShipmentsByVehicle(ctx, db.ListRecentShipmentsByVehicleParams{VehicleID: database.OrNull(id), TenantID: tenantID, Limit: 20})
}

// Drivers are the drivers whose usual vehicle it is, active first.
func (s *VehicleService) Drivers(ctx context.Context, tenantID, id uuid.UUID) ([]fleet.VehicleDriver, error) {
	return s.fleet.VehicleDrivers(ctx, s.q.Conn(), tenantID, id)
}

// InputOfVehicle is a vehicle as its form holds it, for a change to some of
// it.
func InputOfVehicle(v db.Vehicle) VehicleInput {
	return VehicleInput{
		PlateNumber: v.PlateNumber, VehicleType: deref(v.VehicleType), CapacityKg: numericOr(v.CapacityKg), Active: v.IsActive,
		InsuranceExpires: formDay(v.InsuranceExpiresOn), InspectionDue: formDay(v.InspectionDueOn),
	}
}

// formDay is a date as a form holds it (2026-12-02); empty for none.
func formDay(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.Format(time.DateOnly)
}

// Create registers a vehicle.
func (s *VehicleService) Create(ctx context.Context, p *Principal, in VehicleInput, ci ClientInfo) (db.Vehicle, error) {
	if !p.CanManageFleet() {
		return db.Vehicle{}, ErrUnauthorized
	}
	vehicle, err := in.Clean()
	if err != nil {
		return db.Vehicle{}, err
	}
	tenant, err := s.tenant(ctx, s.q, p.TenantID)
	if err != nil {
		return db.Vehicle{}, err
	}
	if err := s.requireWritable(ctx, s.q, tenant); err != nil {
		return db.Vehicle{}, err
	}
	created, err := s.fleet.CreateVehicle(ctx, s.q.Conn(), p.TenantID, vehicle)
	if err != nil {
		return db.Vehicle{}, err
	}
	v := db.Vehicle(created)
	s.audit(ctx, s.q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "vehicle_created", "vehicle", v.ID, nil, map[string]any{"plate": v.PlateNumber})
	return v, nil
}

// Update edits a vehicle: change is given it as it is, held so that nobody
// else changes it meanwhile, and says what it becomes. Taking it out of
// service unlinks it from drivers who had it as their usual truck.
func (s *VehicleService) Update(ctx context.Context, p *Principal, id uuid.UUID, change func(*VehicleInput), ci ClientInfo) (db.Vehicle, error) {
	if !p.CanManageFleet() {
		return db.Vehicle{}, ErrUnauthorized
	}
	var out db.Vehicle
	err := s.tx(ctx, func(q *db.Queries, after *afterCommit) error {
		held, err := s.fleet.VehicleForUpdate(ctx, q.Conn(), p.TenantID, id)
		if err != nil {
			return err
		}
		if err := CheckVersion(ctx, held.Version); err != nil {
			return err
		}
		in := InputOfVehicle(db.Vehicle(held))
		change(&in)
		vehicle, err := in.Clean()
		if err != nil {
			return err
		}
		was, now, err := s.fleet.UpdateVehicle(ctx, q.Conn(), p.TenantID, id, vehicle)
		if err != nil {
			return err
		}
		cur := db.Vehicle(was)
		out = db.Vehicle(now)
		for _, c := range []struct {
			alert    string
			was, now *time.Time
		}{{AlertInsuranceDue, cur.InsuranceExpiresOn, out.InsuranceExpiresOn}, {AlertInspectionDue, cur.InspectionDueOn, out.InspectionDueOn}} {
			if !sameDay(c.was, c.now) || (cur.IsActive && !in.Active) {
				if err := s.papersRenewed(ctx, q, p.TenantID, c.alert, uuid.Nil, id); err != nil {
					return err
				}
			}
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "vehicle_updated", "vehicle", id,
			map[string]any{"plate": cur.PlateNumber, "active": cur.IsActive, "insurance": FormatDay(cur.InsuranceExpiresOn), "inspection": FormatDay(cur.InspectionDueOn)},
			map[string]any{"plate": out.PlateNumber, "active": out.IsActive, "insurance": FormatDay(out.InsuranceExpiresOn), "inspection": FormatDay(out.InspectionDueOn)})
		return nil
	})
	return out, err
}
