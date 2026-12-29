package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

// DriverChange is a change to a driver.
type DriverChange struct {
	ID uuid.UUID
	// Expected are the versions it may be made to.
	Expected versions.Expected
	// Apply is given their details as they are, held so that nobody else
	// changes them meanwhile, and makes them what they become.
	Apply func(*DriverDetails)
}

// Change changes a driver's details, usual vehicle and licence. A licence with
// a new date is renewed: the office is no longer reminded of the old one.
func (d *Drivers) Change(ctx context.Context, by identity.Actor, c DriverChange) error {
	if !by.CanManageFleet() {
		return identity.ErrNotAllowed
	}
	return d.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		was, err := d.hold(ctx, tx, by.TenantID, c.ID)
		if err != nil {
			return err
		}
		if err := expected(c.Expected, was); err != nil {
			return err
		}
		before, err := d.fleet.Driver(ctx, tx, by.TenantID, c.ID)
		if err != nil {
			return err
		}
		in := detailsOf(before)
		c.Apply(&in)
		contact, licence, err := in.check(valueOf(was.Email))
		if err != nil {
			return err
		}
		vehicle, err := d.vehicle(ctx, tx, by.TenantID, in.VehicleID)
		if err != nil {
			return err
		}
		is, err := d.accounts.Save(ctx, tx, was, contact)
		if err != nil {
			return err
		}
		if err := setProfile(ctx, tx, by.TenantID, c.ID, vehicle, licence); err != nil {
			return err
		}
		if !valueOf(before.LicenceUntil).Equal(valueOf(licence)) {
			if err := d.licenceSettled(ctx, tx, by.TenantID, c.ID); err != nil {
				return err
			}
		}
		d.audit.Write(ctx, tx, audit.Entry{
			Action: "driver_updated", EntityType: audit.OnPerson, EntityID: c.ID,
			OldValue: auditedDriver{was.Name, valueOf(was.Phone), domain.FormatDay(before.LicenceUntil)},
			NewValue: auditedDriver{is.Name, valueOf(is.Phone), domain.FormatDay(licence)},
		}.By(by))
		return nil
	})
}

// licenceSettled takes back what the office was told of a driver's licence.
func (d *Drivers) licenceSettled(ctx context.Context, tx *database.Tx, tenantID, id uuid.UUID) error {
	if err := d.alerts.PaperRenewed(ctx, tx, tenantID, domain.Licence, id); err != nil {
		return fmt.Errorf("take back the alerts about a driver's licence: %w", err)
	}
	return nil
}

// detailsOf are a driver's as the office would give them, for a change to some
// of them.
func detailsOf(d domain.ListedDriver) DriverDetails {
	out := DriverDetails{Name: d.Name, Phone: valueOf(d.Phone), LicenceUntil: domain.DateOnly(d.LicenceUntil)}
	if d.Vehicle != nil {
		out.VehicleID = d.Vehicle.ID.String()
	}
	return out
}

// auditedDriver is a driver as the audit log keeps them.
type auditedDriver struct {
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	Licence string `json:"licence"`
}
