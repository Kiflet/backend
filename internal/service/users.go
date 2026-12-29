package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net/mail"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	fleetdomain "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/pkg/hash"
)

// UserService manages drivers and office staff (FR-004).
type UserService struct{ *core }

// Diagnostics is a report one of the company's drivers sent from their app,
// as the app wrote it.
func (s *UserService) Diagnostics(ctx context.Context, tenantID, driverID, id uuid.UUID) (json.RawMessage, error) {
	return s.devices.Diagnostics(ctx, tenantID, driverID, id)
}

// PersonInput is the add/edit form for a driver or staff member.
type PersonInput struct {
	FullName  string
	Phone     string
	Email     string
	Role      string // staff only
	VehicleID string // drivers only
	// LicenceExpires is the last day a driver's licence is valid, as
	// 2026-12-02; empty when not recorded. Drivers only.
	LicenceExpires string
}

type validPerson struct {
	name  string
	phone *string
	email *string
}

// InputOfPerson is a person's details as their form holds them, for a
// change to some of them.
func InputOfPerson(u db.User) PersonInput {
	in := PersonInput{FullName: u.FullName, Phone: deref(u.Phone), Email: deref(u.Email), Role: u.Role}
	if u.VehicleID != nil {
		in.VehicleID = u.VehicleID.String()
	}
	if u.LicenceExpiresOn != nil {
		in.LicenceExpires = u.LicenceExpiresOn.Format(time.DateOnly)
	}
	return in
}

// validateDriver is validatePerson with the driver's licence.
func validateDriver(in PersonInput) (validPerson, *time.Time, error) {
	var bad apperror.Problems
	v, err := validatePerson(in, true)
	bad.AddErr(err)
	licence, err := fleetdomain.ParseDay("licence_expires_on", "the licence runs out", in.LicenceExpires)
	bad.AddErr(err)
	return v, licence, bad.Err()
}

// validateStaff is validatePerson for office staff, who sign in with
// either an email address or a phone number. Their role is checked unless
// it is the one they have: the operator's own isn't one to choose.
func validateStaff(in PersonInput, has string) (validPerson, error) {
	var bad apperror.Problems
	v, err := validatePerson(in, false)
	bad.AddErr(err)
	if strings.TrimSpace(in.Email) == "" && strings.TrimSpace(in.Phone) == "" {
		bad.Add("email", "Enter an email address or phone number to sign in with.")
	}
	if in.Role != has && !contains(model.StaffRoles, in.Role) {
		bad.Add("role", "Choose a role.")
	}
	return v, bad.Err()
}

// validatePerson checks the fields, answering with every one at fault.
func validatePerson(in PersonInput, phoneRequired bool) (validPerson, error) {
	var v validPerson
	var bad apperror.Problems
	v.name = strings.Join(strings.Fields(in.FullName), " ")
	switch {
	case v.name == "":
		bad.Add("full_name", "Enter the full name.")
	case utf8.RuneCountInString(v.name) > 120:
		bad.Add("full_name", "That name is too long.")
	}
	if strings.TrimSpace(in.Phone) != "" || phoneRequired {
		if p, err := phone.Normalize(in.Phone); err != nil {
			bad.Add("phone", err.Error())
		} else {
			v.phone = &p
		}
	}
	if e := strings.TrimSpace(in.Email); e != "" {
		addr, err := mail.ParseAddress(e)
		if err != nil || addr.Address != e || !strings.Contains(e, ".") {
			bad.Add("email", "Enter a valid email address.")
		} else {
			e = strings.ToLower(e)
			v.email = &e
		}
	}
	return v, bad.Err()
}

// duplicateUser turns a unique-index failure into a message about the field.
// Phone numbers and email addresses are unique across companies, so when
// the clash is with an account at another company the message says so
// (without naming it): searching this company's own list would never find
// it. The lookup runs outside the caller's transaction, which the failure
// has aborted.
func (c *core) duplicateUser(ctx context.Context, tenantID uuid.UUID, v validPerson, err error) error {
	con, ok := isUniqueViolation(err)
	if !ok {
		return err
	}
	field, what := "phone", "phone number"
	var holder db.User
	lerr := pgx.ErrNoRows
	if strings.Contains(con, "email") {
		field, what = "email", "email address"
		if v.email != nil {
			holder, lerr = c.userByEmail(ctx, c.q, *v.email)
		}
	} else if v.phone != nil {
		holder, lerr = c.userByPhone(ctx, c.q, v.phone)
	}
	if lerr == nil && holder.TenantID != tenantID {
		return invalid(field, fmt.Sprintf("This %s is already used by an account at another company on %s. "+
			"A %s can belong to only one account, so use a different one.", what, c.cfg.AppName, what))
	}
	return invalid(field, "Someone is already registered with this "+what+".")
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
	return s.staff(ctx, s.q, tenantID)
}

// Drivers lists a tenant's drivers with their load and device status.
func (s *UserService) Drivers(ctx context.Context, tenantID uuid.UUID, activeOnly bool, query string) ([]db.ListDriversWithStatusRow, error) {
	return s.q.ListDriversWithStatus(ctx, db.ListDriversWithStatusParams{
		TenantID: tenantID, ActiveOnly: activeOnly, Query: toText(escapeLike(strings.TrimSpace(query))),
	})
}

// NewAccount is a created account and its one-time credential.
type NewAccount struct {
	User db.User
	// Credential is the initial PIN or password, shown once.
	Credential string
	// Texted reports whether the credential was sent to the user by SMS.
	Texted bool
}

// CreateDriver adds a driver with a generated PIN, texted to them with the
// link to the app.
func (s *UserService) CreateDriver(ctx context.Context, p *Principal, in PersonInput, ci ClientInfo) (*NewAccount, error) {
	if !p.CanManageFleet() {
		return nil, ErrUnauthorized
	}
	v, licence, err := validateDriver(in)
	if err != nil {
		return nil, err
	}
	out := &NewAccount{}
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
		pin := identityapp.TemporaryPIN()
		h, err := hash.PIN(pin)
		if err != nil {
			return err
		}
		u, err := s.createUser(ctx, q, identity.NewUser{
			TenantID: p.TenantID, Role: model.RoleDriver, FullName: v.name, Phone: v.phone, Email: v.email,
			PinHash: &h, PasswordResetRequired: true, VehicleID: database.OrNull(vehicle),
		})
		if err != nil {
			return s.duplicateUser(ctx, p.TenantID, v, err)
		}
		if licence != nil {
			if err := s.fleet.SetDriverLicence(ctx, q.Conn(), p.TenantID, u.ID, licence); err != nil {
				return err
			}
			u.LicenceExpiresOn = licence
		}
		out.User, out.Credential = u, pin
		s.texts.Queue(ctx, tx, notify.Text{
			TenantID: p.TenantID, Phone: *v.phone, Purpose: notify.Credential,
			Body: fmt.Sprintf("%s added you as a driver. On your phone open %s/driver and sign in with %s and PIN %s.",
				tenant.Name, s.cfg.BaseURL, *v.phone, pin),
		})
		out.Texted = true
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "driver_created", "user", u.ID, nil,
			map[string]any{"name": u.FullName, "phone": deref(u.Phone)})
		return nil
	})
	return out, err
}

// personForEdit is someone about to be edited, locked until q's
// transaction ends and at a version ctx expects. Someone of the other kind,
// staff for a driver, isn't found.
func (s *UserService) personForEdit(ctx context.Context, q *db.Queries, tenantID, id uuid.UUID, driver bool) (db.User, error) {
	u, err := s.users.GetForUpdate(ctx, q.Conn(), tenantID, id)
	switch {
	case isNoRows(err) || err == nil && (u.Role == model.RoleDriver) != driver:
		if driver {
			return db.User{}, notFound("Driver not found.")
		}
		return db.User{}, notFound("Staff member not found.")
	case err != nil:
		return db.User{}, err
	case u.AnonymisedAt != nil:
		return db.User{}, errAnonymised
	}
	return db.User(u), CheckVersion(ctx, u.Version)
}

// UpdateDriver edits a driver's profile, usual vehicle and licence: change
// is given the details as they are, held so that nobody else changes them
// meanwhile, and says what they become.
func (s *UserService) UpdateDriver(ctx context.Context, p *Principal, id uuid.UUID, change func(*PersonInput), ci ClientInfo) (db.User, error) {
	if !p.CanManageFleet() {
		return db.User{}, ErrUnauthorized
	}
	var out db.User
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.personForEdit(ctx, q, p.TenantID, id, true)
		if err != nil {
			return err
		}
		in := InputOfPerson(cur)
		change(&in)
		v, licence, err := validateDriver(in)
		if err != nil {
			return err
		}
		vehicle, err := s.ownVehicle(ctx, q, p.TenantID, in.VehicleID)
		if err != nil {
			return err
		}
		out, err = s.updateProfile(ctx, q, identity.Profile{ID: id, TenantID: p.TenantID, FullName: v.name, Phone: v.phone, Email: v.email})
		if err != nil {
			return s.duplicateUser(ctx, p.TenantID, v, err)
		}
		if emailChanged(cur, out) {
			if err := s.access.AskToConfirm(ctx, tx, identity.User(out), "Your "+s.cfg.AppName+" account at "+p.TenantName+" now uses this email address."); err != nil {
				return err
			}
		}
		if err := s.fleet.SetDriverVehicle(ctx, q.Conn(), p.TenantID, id, vehicle); err != nil {
			return err
		}
		out.VehicleID = database.OrNull(vehicle)
		if !deref(cur.LicenceExpiresOn).Equal(deref(licence)) {
			if err := s.fleet.SetDriverLicence(ctx, q.Conn(), p.TenantID, id, licence); err != nil {
				return err
			}
			if err := (ForFleet{s.core}).PaperRenewed(ctx, q.Conn(), p.TenantID, fleetdomain.Licence, id); err != nil {
				return err
			}
		}
		out.LicenceExpiresOn = licence
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "driver_updated", "user", id,
			map[string]any{"name": cur.FullName, "phone": deref(cur.Phone), "licence": fleetdomain.FormatDay(cur.LicenceExpiresOn)},
			map[string]any{"name": out.FullName, "phone": deref(out.Phone), "licence": fleetdomain.FormatDay(licence)})
		return nil
	})
	return out, err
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

// CreateStaff adds an office account with a temporary password.
func (s *UserService) CreateStaff(ctx context.Context, p *Principal, in PersonInput, ci ClientInfo) (*NewAccount, error) {
	if !p.CanManageCompany() {
		return nil, ErrUnauthorized
	}
	v, err := validateStaff(in, "")
	if err != nil {
		return nil, err
	}
	out := &NewAccount{}
	err = s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		tenant, err := s.tenant(ctx, q, p.TenantID)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, tenant); err != nil {
			return err
		}
		pw := identityapp.TemporaryPassword()
		h, err := hash.Password(pw)
		if err != nil {
			return err
		}
		u, err := s.createUser(ctx, q, identity.NewUser{
			TenantID: p.TenantID, Role: in.Role, FullName: v.name, Phone: v.phone, Email: v.email,
			PasswordHash: &h, PasswordResetRequired: true,
		})
		if err != nil {
			return s.duplicateUser(ctx, p.TenantID, v, err)
		}
		out.User, out.Credential = u, pw
		if v.phone != nil {
			login := *v.phone
			if v.email != nil {
				login = *v.email
			}
			s.texts.Queue(ctx, tx, notify.Text{
				TenantID: p.TenantID, Phone: *v.phone, Purpose: notify.Credential,
				Body: fmt.Sprintf("%s: your dashboard account is ready. Sign in at %s/login as %s with temporary password %s.",
					p.TenantName, s.cfg.BaseURL, login, pw),
			})
			out.Texted = true
		}
		// G101 below: sentences about a password, not passwords.
		password := p.Name + " will give you a temporary password for your first sign-in."
		if out.Texted {
			password = "We've texted a temporary password for your first sign-in to your phone." //nolint:gosec // G101
		}
		intro := fmt.Sprintf("%s added you to %s on %s. Sign in at %s/login with this email address. %s",
			p.Name, p.TenantName, s.cfg.AppName, s.cfg.BaseURL, password)
		if err := s.access.AskToConfirm(ctx, tx, identity.User(u), intro); err != nil {
			return err
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "staff_created", "user", u.ID, nil,
			map[string]any{"name": u.FullName, "role": u.Role})
		return nil
	})
	return out, err
}

// UpdateStaff edits an office account, including its role: change is given
// the details as they are, as UpdateDriver's is. A role someone may not
// change stays as it is.
func (s *UserService) UpdateStaff(ctx context.Context, p *Principal, id uuid.UUID, change func(*PersonInput), ci ClientInfo) (db.User, error) {
	if !p.CanManageCompany() && id != p.UserID {
		return db.User{}, ErrUnauthorized
	}
	var out db.User
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.personForEdit(ctx, q, p.TenantID, id, false)
		if err != nil {
			return err
		}
		in := InputOfPerson(cur)
		change(&in)
		if in.Role == "" || !p.CanManageCompany() {
			in.Role = cur.Role
		}
		v, err := validateStaff(in, cur.Role)
		if err != nil {
			return err
		}
		out, err = s.updateProfile(ctx, q, identity.Profile{ID: id, TenantID: p.TenantID, FullName: v.name, Phone: v.phone, Email: v.email})
		if err != nil {
			return s.duplicateUser(ctx, p.TenantID, v, err)
		}
		if emailChanged(cur, out) {
			if err := s.access.AskToConfirm(ctx, tx, identity.User(out), "Your "+s.cfg.AppName+" account at "+p.TenantName+" now uses this email address."); err != nil {
				return err
			}
		}
		if in.Role != cur.Role {
			if id == p.UserID {
				return invalid("role", "You can't change your own role.")
			}
			if cur.Role == model.RoleAdmin {
				if err := s.ensureAnotherAdmin(ctx, q, p.TenantID, id); err != nil {
					return err
				}
			}
			if err := s.users.SetRole(ctx, q.Conn(), p.TenantID, id, in.Role); err != nil {
				return err
			}
			out.Role = in.Role
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "staff_updated", "user", id,
			map[string]any{"name": cur.FullName, "role": cur.Role}, map[string]any{"name": out.FullName, "role": out.Role})
		return nil
	})
	return out, err
}

func (s *UserService) ensureAnotherAdmin(ctx context.Context, q *db.Queries, tenantID, except uuid.UUID) error {
	staff, err := s.staff(ctx, q, tenantID)
	if err != nil {
		return err
	}
	for _, u := range staff {
		if u.ID != except && u.Role == model.RoleAdmin && u.IsActive {
			return nil
		}
	}
	return conflict("The company needs at least one active admin.")
}

// SetActive deactivates or reactivates an account. A deactivated person is
// signed out everywhere at once.
func (s *UserService) SetActive(ctx context.Context, p *Principal, id uuid.UUID, active bool, ci ClientInfo) error {
	if id == p.UserID {
		return invalid("", "You can't deactivate your own account.")
	}
	return s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		u, err := s.Get(ctx, p.TenantID, id)
		if err != nil {
			return err
		}
		if u.Role == model.RoleDriver && !p.CanManageFleet() || u.Role != model.RoleDriver && !p.CanManageCompany() {
			return ErrUnauthorized
		}
		if u.IsActive == active {
			return nil
		}
		if active && u.AnonymisedAt != nil {
			return errAnonymised
		}
		if !active {
			if u.Role == model.RoleDriver {
				n, err := s.shipmentData.CountActiveForDriver(ctx, q.Conn(), shipments.DriverCount{DriverID: database.OrNull(id), TenantID: p.TenantID})
				if err != nil {
					return err
				}
				if n > 0 {
					return conflict(fmt.Sprintf("%s has %d active shipments. Reassign them first.", u.FullName, n))
				}
			}
			if u.Role == model.RoleAdmin {
				if err := s.ensureAnotherAdmin(ctx, q, p.TenantID, id); err != nil {
					return err
				}
			}
		} else {
			tenant, err := q.GetTenantForUpdate(ctx, p.TenantID)
			if err != nil {
				return err
			}
			if err := s.requireWritable(ctx, q, tenant); err != nil {
				return err
			}
			if u.Role == model.RoleDriver {
				if err := s.checkDriverQuota(ctx, q, tenant); err != nil {
					return err
				}
			}
		}
		if err := s.users.SetActive(ctx, q.Conn(), p.TenantID, id, active); err != nil {
			return err
		}
		if !active {
			if err := s.sessions.EndAll(ctx, q.Conn(), id); err != nil {
				return err
			}
			// Someone who has left needs no reminder about their licence.
			if err := (ForFleet{s.core}).PaperRenewed(ctx, q.Conn(), p.TenantID, fleetdomain.Licence, id); err != nil {
				return err
			}
		}
		action := audit.Action("user_deactivated")
		if active {
			action = "user_reactivated"
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), action, "user", id, nil, map[string]any{"name": u.FullName})
		return nil
	})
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

// emailChanged reports whether an edit gave an account a new address that
// now needs confirming.
func emailChanged(before, after db.User) bool {
	return after.Email != nil && after.EmailVerifiedAt == nil && (before.Email == nil || *before.Email != *after.Email)
}
