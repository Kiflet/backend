package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// Assign gives a load to a driver, or hands it to another one.
func (d *Dispatch) Assign(
	ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, crew Crew,
) (shipments.Shipment, error) {
	var now shipments.Shipment
	err := d.dispatch(ctx, by, func(ctx context.Context, c dispatching) error {
		was, err := c.hold(ctx, id, expected)
		if err != nil {
			return err
		}
		if !domain.CanAssign(was.Status) {
			return apperror.Conflict(fmt.Sprintf("A %s shipment can't be reassigned.", statusInText(was)))
		}
		// A company that hasn't paid takes on no new work, but the work under way
		// goes on: a load that has a driver can still change hands.
		if was.Status == domain.StatusPending {
			if err := c.requireWritable(ctx); err != nil {
				return err
			}
		}
		driver, vehicle, err := c.choose(ctx, crew, loadOf(was))
		if err != nil {
			return err
		}
		now, err = c.give(ctx, was, driver, vehicle)
		return err
	})
	return now, err
}

// give gives a load to a driver who can take it. Nothing happens to one that
// they have already, in the same vehicle.
func (c dispatching) give(
	ctx context.Context, was shipments.Shipment, driver fleet.Driver, vehicle *fleet.Vehicle,
) (shipments.Shipment, error) {
	had := database.OrZero(was.DriverID)
	if had == driver.ID && database.OrZero(was.VehicleID) == database.OrZero(idOf(vehicle)) {
		return was, nil
	}
	status := was.Status
	if status == domain.StatusPending {
		status = domain.StatusAssigned
	}
	now, err := c.setCrew(ctx, store.SetShipmentAssignmentParams{
		ID: was.ID, DriverID: &driver.ID, VehicleID: idOf(vehicle), Status: status,
	})
	if err != nil {
		return shipments.Shipment{}, err
	}
	happened := shipments.Change{
		Type: "assigned", From: was.Status, To: status, DriverID: driver.ID,
		Public: was.Status == domain.StatusPending, NewDriver: had != driver.ID,
	}
	if had != driver.ID {
		happened.PreviousDriverID = had
	}
	if vehicle != nil {
		happened.Details = map[string]any{"vehicle": vehicle.Plate}
	}
	return now, c.record(ctx, now, happened)
}

// Unassign takes the driver off a load that hasn't left yet.
func (d *Dispatch) Unassign(
	ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected,
) (shipments.Shipment, error) {
	var now shipments.Shipment
	err := d.dispatch(ctx, by, func(ctx context.Context, c dispatching) error {
		was, err := c.hold(ctx, id, expected)
		if err != nil {
			return err
		}
		if was.DriverID == nil {
			now = was
			return nil
		}
		if !domain.CanUnassign(was.Status) {
			return apperror.Conflict("The shipment is already on the road. Reassign it to another driver instead.")
		}
		now, err = c.setCrew(ctx, store.SetShipmentAssignmentParams{ID: id, Status: domain.StatusPending})
		if err != nil {
			return err
		}
		return c.record(ctx, now, shipments.Change{
			Type: "unassigned", From: was.Status, To: domain.StatusPending, PreviousDriverID: *was.DriverID,
		})
	})
	return now, err
}

// setCrew changes who carries a load, and with that its status.
func (c dispatching) setCrew(ctx context.Context, arg store.SetShipmentAssignmentParams) (shipments.Shipment, error) {
	arg.TenantID = c.company.ID
	sh, err := store.New(c.tx).SetShipmentAssignment(ctx, arg)
	if err != nil {
		return shipments.Shipment{}, fmt.Errorf("change who carries a load: %w", err)
	}
	return sh, nil
}

// maxAtOnce is how many loads one person may assign at a time.
const maxAtOnce = 50

// Assigned is what became of one load of several given to a driver.
type Assigned struct {
	ID uuid.UUID
	// TrackingNumber is empty for a load that isn't there.
	TrackingNumber string
	// Refused is why it wasn't assigned; nil when it was.
	Refused *apperror.Error
}

// AssignMany gives several loads to one driver (FR-007 AC-007.1). Each is
// assigned by itself, so that one which can't be leaves the others assigned: the
// last ones, for instance, when the driver has as many as the company allows.
func (d *Dispatch) AssignMany(
	ctx context.Context, by identity.Actor, ids []uuid.UUID, crew Crew,
) ([]Assigned, error) {
	switch {
	case len(ids) == 0:
		return nil, apperror.Invalid("shipment_ids", "Tick the shipments to assign.")
	case len(ids) > maxAtOnce:
		return nil, apperror.Invalid("shipment_ids", fmt.Sprintf("Assign at most %d shipments at a time.", maxAtOnce))
	case crew.DriverID == "":
		return nil, errNoSuchDriver
	}
	out := make([]Assigned, len(ids))
	for i, id := range ids {
		one, err := d.assignOne(ctx, by, id, crew)
		if err != nil {
			return nil, err
		}
		out[i] = one
	}
	return out, nil
}

func (d *Dispatch) assignOne(ctx context.Context, by identity.Actor, id uuid.UUID, crew Crew) (Assigned, error) {
	sh, err := d.Assign(ctx, by, id, nil, crew)
	if err == nil {
		return Assigned{ID: id, TrackingNumber: sh.TrackingNumber}, nil
	}
	refused, ok := apperror.As(err)
	if !ok {
		return Assigned{}, err
	}
	sh, err = d.Load(ctx, by.TenantID, id)
	if err != nil && !errors.Is(err, shipments.ErrNoShipment) {
		return Assigned{}, err
	}
	return Assigned{ID: id, TrackingNumber: sh.TrackingNumber, Refused: refused}, nil
}

func loadOf(sh shipments.Shipment) load {
	l := load{id: sh.ID, weightKg: database.OrZero(sh.CargoWeight)}
	if domain.IsActiveStatus(sh.Status) {
		l.driver = database.OrZero(sh.DriverID)
	}
	return l
}

// statusInText is a load's status within a sentence.
func statusInText(sh shipments.Shipment) string {
	return strings.ToLower(domain.StatusLabel(sh.Status))
}
