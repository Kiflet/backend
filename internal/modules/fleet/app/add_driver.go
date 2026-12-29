package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// DriverDetails are what the office gives of a driver, not checked yet.
type DriverDetails struct {
	Name  string
	Phone string
	// VehicleID is their usual vehicle; empty for none.
	VehicleID string
	// LicenceUntil is the last day their licence holds (2026-12-02); empty
	// when it isn't recorded.
	LicenceUntil string
}

// check is how the driver is reached and the day their licence runs out, or an
// error that names every field at fault as the API calls it. email is kept as it
// is: the office doesn't give a driver's.
func (in DriverDetails) check(email string) (identity.Contact, *time.Time, error) {
	var bad apperror.Problems
	contact, err := identity.Details{Name: in.Name, Phone: in.Phone, Email: email}.CheckDriver()
	bad.AddErr(err)
	licence, err := domain.ParseDay("licence_expires_on", "the licence runs out", in.LicenceUntil)
	bad.AddErr(err)
	return contact, licence, bad.Err()
}

// vehicle is the company's vehicle with an ID as it was given.
func (d *Drivers) vehicle(ctx context.Context, conn database.Conn, tenantID uuid.UUID, id string) (*uuid.UUID, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	noSuch := apperror.Invalid("vehicle_id", "Choose a vehicle.")
	parsed, err := uuid.Parse(id)
	if err != nil {
		return nil, noSuch
	}
	v, err := d.fleet.Vehicle(ctx, conn, tenantID, parsed)
	if errors.Is(err, fleet.ErrNoVehicle) {
		return nil, noSuch
	}
	if err != nil {
		return nil, err
	}
	return &v.ID, nil
}

// Add adds a driver with a PIN to sign in with once, which is texted to them
// with the link to the app.
func (d *Drivers) Add(ctx context.Context, by identity.Actor, in DriverDetails) (identity.Added, error) {
	if !by.CanManageFleet() {
		return identity.Added{}, identity.ErrNotAllowed
	}
	contact, licence, err := in.check("")
	if err != nil {
		return identity.Added{}, err
	}
	var added identity.Added
	err = d.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		if err := d.places.RequirePlace(ctx, tx, by.TenantID); err != nil {
			return err
		}
		vehicle, err := d.vehicle(ctx, tx, by.TenantID, in.VehicleID)
		if err != nil {
			return err
		}
		company, err := d.companies.Get(ctx, tx, by.TenantID)
		if err != nil {
			return err
		}
		added, err = d.accounts.Open(ctx, tx, identity.NewAccount{
			Contact: contact, TenantID: by.TenantID, Role: identity.RoleDriver,
		})
		if err != nil {
			return err
		}
		if vehicle != nil || licence != nil {
			if err := setProfile(ctx, tx, by.TenantID, added.ID, vehicle, licence); err != nil {
				return err
			}
		}
		d.texts.Queue(ctx, tx, notify.Text{
			TenantID: by.TenantID, Phone: *contact.Phone, Purpose: notify.Credential,
			Body: fmt.Sprintf("%s added you as a driver. On your phone open %s/driver and sign in with %s and PIN %s.",
				company.Name, d.site, *contact.Phone, added.Value),
		})
		added.Texted = true
		d.audit.Write(ctx, tx, audit.Entry{
			Action: "driver_created", EntityType: audit.OnPerson, EntityID: added.ID,
			NewValue: map[string]string{"name": contact.Name, "phone": *contact.Phone},
		}.By(by))
		return nil
	})
	if err != nil {
		return identity.Added{}, err
	}
	return added, nil
}
