package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	fleetdomain "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// UserService manages drivers (FR-004).
type UserService struct{ *core }

// Diagnostics is a report one of the company's drivers sent from their app,
// as the app wrote it.
func (s *UserService) Diagnostics(ctx context.Context, tenantID, driverID, id uuid.UUID) (json.RawMessage, error) {
	return s.devices.Diagnostics(ctx, tenantID, driverID, id)
}

// DriverInput is the add/edit form for a driver.
type DriverInput struct {
	FullName  string
	Phone     string
	Email     string
	VehicleID string
	// LicenceExpires is the last day their licence is valid, as 2026-12-02;
	// empty when not recorded.
	LicenceExpires string
}

// inputOf is a driver's details as their form holds them, for a change to some
// of them.
func inputOf(u db.User) DriverInput {
	in := DriverInput{FullName: u.FullName, Phone: deref(u.Phone), Email: deref(u.Email)}
	if u.VehicleID != nil {
		in.VehicleID = u.VehicleID.String()
	}
	if u.LicenceExpiresOn != nil {
		in.LicenceExpires = u.LicenceExpiresOn.Format(time.DateOnly)
	}
	return in
}

// validate checks the form, answering with every field at fault.
func (in DriverInput) validate() (identity.Contact, *time.Time, error) {
	var bad apperror.Problems
	c, err := identitydomain.Details{Name: in.FullName, Phone: in.Phone, Email: in.Email}.CheckDriver()
	bad.AddErr(err)
	licence, err := fleetdomain.ParseDay("licence_expires_on", "the licence runs out", in.LicenceExpires)
	bad.AddErr(err)
	return c, licence, bad.Err()
}

// Get loads a user of a tenant.
func (s *UserService) Get(ctx context.Context, tenantID, id uuid.UUID) (db.User, error) {
	u, err := s.user(ctx, s.q, tenantID, id)
	if isNoRows(err) {
		return u, notFound("Person not found.")
	}
	return u, err
}

// Staff lists the office accounts of a tenant.
func (s *UserService) Staff(ctx context.Context, tenantID uuid.UUID) ([]db.User, error) {
	us, err := s.users.Staff(ctx, s.q.Conn(), tenantID)
	out := make([]db.User, len(us))
	for i, u := range us {
		out[i] = db.User(u)
	}
	return out, err
}

// Drivers lists a tenant's drivers with their load and device status.
func (s *UserService) Drivers(ctx context.Context, tenantID uuid.UUID, activeOnly bool, query string) ([]db.ListDriversWithStatusRow, error) {
	return s.q.ListDriversWithStatus(ctx, db.ListDriversWithStatusParams{
		TenantID: tenantID, ActiveOnly: activeOnly, Query: toText(escapeLike(strings.TrimSpace(query))),
	})
}

// CreateDriver adds a driver with a generated PIN, texted to them with the
// link to the app.
func (s *UserService) CreateDriver(ctx context.Context, p *Principal, in DriverInput, ci ClientInfo) (identity.Added, error) {
	var out identity.Added
	if !p.CanManageFleet() {
		return out, ErrUnauthorized
	}
	contact, licence, err := in.validate()
	if err != nil {
		return out, err
	}
	err = s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		// Locked, so two drivers added at once can't both take the last place.
		tenant, err := q.GetTenantForUpdate(ctx, p.TenantID)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, tenant); err != nil {
			return err
		}
		if err := s.checkDriverQuota(ctx, q, tenant); err != nil {
			return err
		}
		vehicle, err := s.ownVehicle(ctx, q, p.TenantID, in.VehicleID)
		if err != nil {
			return err
		}
		out, err = s.accounts.Open(ctx, tx, identity.NewAccount{
			Contact: contact, TenantID: p.TenantID, Role: model.RoleDriver, VehicleID: database.OrNull(vehicle),
		})
		if err != nil {
			return err
		}
		if licence != nil {
			if err := s.fleet.SetDriverLicence(ctx, q.Conn(), p.TenantID, out.ID, licence); err != nil {
				return err
			}
		}
		s.texts.Queue(ctx, tx, notify.Text{
			TenantID: p.TenantID, Phone: *out.Phone, Purpose: notify.Credential,
			Body: fmt.Sprintf("%s added you as a driver. On your phone open %s/driver and sign in with %s and PIN %s.",
				tenant.Name, s.cfg.BaseURL, *out.Phone, out.Value),
		})
		out.Texted = true
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "driver_created", "user", out.ID, nil,
			map[string]any{"name": out.Name, "phone": deref(out.Phone)})
		return nil
	})
	return out, err
}

// holdDriver is a driver about to be edited, locked until tx ends and at a
// version ctx expects.
func (s *UserService) holdDriver(ctx context.Context, tx *database.Tx, tenantID, id uuid.UUID) (identity.Account, error) {
	was, err := s.accounts.Hold(ctx, tx, tenantID, id)
	switch {
	case isNoRows(err) || err == nil && !was.IsDriver():
		return was, notFound("Driver not found.")
	case err != nil:
		return was, err
	case was.DetailsRemovedAt != nil:
		return was, identity.ErrAnonymised
	}
	return was, CheckVersion(ctx, was.Version)
}

// UpdateDriver edits a driver's profile, usual vehicle and licence: change
// is given the details as they are, held so that nobody else changes them
// meanwhile, and says what they become.
func (s *UserService) UpdateDriver(ctx context.Context, p *Principal, id uuid.UUID, change func(*DriverInput), ci ClientInfo) error {
	if !p.CanManageFleet() {
		return ErrUnauthorized
	}
	return s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		was, err := s.holdDriver(ctx, tx, p.TenantID, id)
		if err != nil {
			return err
		}
		cur, err := s.user(ctx, q, p.TenantID, id)
		if err != nil {
			return err
		}
		in := inputOf(cur)
		change(&in)
		contact, licence, err := in.validate()
		if err != nil {
			return err
		}
		vehicle, err := s.ownVehicle(ctx, q, p.TenantID, in.VehicleID)
		if err != nil {
			return err
		}
		is, err := s.accounts.Save(ctx, tx, was, contact)
		if err != nil {
			return err
		}
		if err := s.fleet.SetDriverVehicle(ctx, q.Conn(), p.TenantID, id, vehicle); err != nil {
			return err
		}
		if !deref(cur.LicenceExpiresOn).Equal(deref(licence)) {
			if err := s.fleet.SetDriverLicence(ctx, q.Conn(), p.TenantID, id, licence); err != nil {
				return err
			}
			if err := (ForFleet{s.core}).PaperRenewed(ctx, q.Conn(), p.TenantID, fleetdomain.Licence, id); err != nil {
				return err
			}
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "driver_updated", "user", id,
			map[string]any{"name": was.Name, "phone": deref(was.Phone), "licence": fleetdomain.FormatDay(cur.LicenceExpiresOn)},
			map[string]any{"name": is.Name, "phone": deref(is.Phone), "licence": fleetdomain.FormatDay(licence)})
		return nil
	})
}

func (s *UserService) ownVehicle(ctx context.Context, q *db.Queries, tenantID uuid.UUID, vehicleID string) (uuid.UUID, error) {
	if strings.TrimSpace(vehicleID) == "" {
		return uuid.Nil, nil
	}
	id, err := parseUUID(vehicleID)
	if err != nil {
		return uuid.Nil, invalid("vehicle_id", "Choose a vehicle.")
	}
	v, err := s.fleet.Vehicle(ctx, q.Conn(), tenantID, id)
	if err != nil {
		return uuid.Nil, invalid("vehicle_id", "Choose a vehicle.")
	}
	return v.ID, nil
}

func (c *core) checkDriverQuota(ctx context.Context, q *db.Queries, t db.Tenant) error {
	n, err := c.users.CountDrivers(ctx, q.Conn(), t.ID)
	if err != nil {
		return err
	}
	if n >= int64(t.MaxDrivers) {
		return limitReached(fmt.Sprintf("Your %s plan allows %d active drivers. Deactivate one, or move to a bigger plan on the Billing page.",
			model.PlanName(t.Plan), t.MaxDrivers))
	}
	return nil
}

// SetActive deactivates a driver's account, or lets them back in. A driver
// deactivated is signed out everywhere at once.
func (s *UserService) SetActive(ctx context.Context, p *Principal, id uuid.UUID, active bool, ci ClientInfo) error {
	if !p.CanManageFleet() {
		return ErrUnauthorized
	}
	return s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		d, err := s.accounts.Hold(ctx, tx, p.TenantID, id)
		if err != nil {
			return err
		}
		if !d.IsDriver() {
			return identity.ErrNoUser
		}
		if d.Active == active {
			return nil
		}
		if err := s.maySetActive(ctx, q, d, active); err != nil {
			return err
		}
		if err := s.accounts.SetActive(ctx, tx, p.TenantID, id, active); err != nil {
			return err
		}
		action := audit.Action("user_reactivated")
		if !active {
			action = "user_deactivated"
			// Someone who has left needs no reminder about their licence.
			if err := (ForFleet{s.core}).PaperRenewed(ctx, q.Conn(), p.TenantID, fleetdomain.Licence, id); err != nil {
				return err
			}
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), action, "user", id, nil, map[string]any{"name": d.Name})
		return nil
	})
}

// maySetActive refuses to deactivate a driver with loads, and to let one back
// in whose details were removed or for whom the plan has no place.
func (s *UserService) maySetActive(ctx context.Context, q *db.Queries, d identity.Account, active bool) error {
	if !active {
		n, err := s.shipmentData.CountActiveForDriver(ctx, q.Conn(), shipments.DriverCount{DriverID: &d.ID, TenantID: d.TenantID})
		if err != nil {
			return err
		}
		if n > 0 {
			return conflict(fmt.Sprintf("%s has %d active shipments. Reassign them first.", d.Name, n))
		}
		return nil
	}
	if d.DetailsRemovedAt != nil {
		return identity.ErrAnonymised
	}
	tenant, err := q.GetTenantForUpdate(ctx, d.TenantID)
	if err != nil {
		return err
	}
	if err := s.requireWritable(ctx, q, tenant); err != nil {
		return err
	}
	return s.checkDriverQuota(ctx, q, tenant)
}

// DriverDetail is the driver page.
type DriverDetail struct {
	Driver db.User
	// Status is the driver's line on the drivers page: whether they are
	// on duty, how many shipments they carry.
	Status      db.ListDriversWithStatusRow
	Vehicle     *fleet.Vehicle
	Counts      db.GetDriverDeliveryCountsRow
	Performance db.GetDriverPerformanceRow
	Recent      []shipments.Shipment
	Location    *db.GetLatestDriverLocationRow
	Device      *db.SyncMetadatum
	// Phones are the phones they have used, the latest first, and Reports
	// what they sent from the app's Help.
	Phones  []driversync.Device
	Reports []driversync.Diagnostics
}

// Driver assembles the driver page: workload, record over 30 days, recent
// shipments, last position and device state.
func (s *UserService) Driver(ctx context.Context, tenantID, id uuid.UUID) (*DriverDetail, error) {
	u, err := s.Get(ctx, tenantID, id)
	if err != nil {
		return nil, err
	}
	if u.Role != model.RoleDriver {
		return nil, notFound("Driver not found.")
	}
	d := &DriverDetail{Driver: u}
	if u.VehicleID != nil {
		if v, err := s.fleet.Vehicle(ctx, s.q.Conn(), tenantID, *u.VehicleID); err == nil {
			d.Vehicle = &v
		}
	}
	if d.Counts, err = s.q.GetDriverDeliveryCounts(ctx, db.GetDriverDeliveryCountsParams{DriverID: database.OrNull(id), TenantID: tenantID}); err != nil {
		return nil, err
	}
	if d.Performance, err = s.q.GetDriverPerformance(ctx, db.GetDriverPerformanceParams{
		DriverID: database.OrNull(id), TenantID: tenantID, Since: s.now().Add(-30 * 24 * time.Hour),
	}); err != nil {
		return nil, err
	}
	if d.Recent, err = s.shipmentData.RecentForDriver(ctx, s.q.Conn(), shipments.DriverRecent{DriverID: database.OrNull(id), TenantID: tenantID, Limit: 20}); err != nil {
		return nil, err
	}
	if loc, err := s.q.GetLatestDriverLocation(ctx, db.GetLatestDriverLocationParams{TenantID: tenantID, DriverID: id}); err == nil {
		d.Location = &loc
	}
	if m, err := s.q.GetSyncMetadata(ctx, id); err == nil {
		d.Device = &m
	}
	if d.Phones, err = s.devices.List(ctx, tenantID, id); err != nil {
		return nil, err
	}
	if d.Reports, err = s.devices.ListDiagnostics(ctx, tenantID, id); err != nil {
		return nil, err
	}
	rows, err := s.q.ListDriversWithStatus(ctx, db.ListDriversWithStatusParams{TenantID: tenantID, DriverID: database.OrNull(id)})
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		d.Status = rows[0]
	}
	return d, nil
}
