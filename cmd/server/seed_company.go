package main

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	billing "github.com/kiflet/backend/internal/modules/billing/domain"
	fleetapp "github.com/kiflet/backend/internal/modules/fleet/app"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/pkg/hash"
)

// company makes the platform operator's own account, then the demo company with
// its administrator, its plan and its dispatcher.
func (s *seeder) company(ctx context.Context) error {
	operator, err := s.operator(ctx)
	if err != nil {
		return err
	}
	res, err := s.app.SignUp.Register(ctx, identitydomain.SignUp{
		Company: "Abay Freight PLC", City: "Addis Ababa", Password: demoPassword,
		Admin: identitydomain.Details{Name: "Selam Tesfaye", Email: "demo@kiflet.et", Phone: "0911000002"},
	}, seedClient)
	if err != nil {
		return fmt.Errorf("demo tenant: %w", err)
	}
	s.office = res.Principal.Actor(identity.SourceDashboard, seedClient.IP, seedClient.UserAgent)
	company := s.office.TenantID
	if err := s.exec(ctx, `UPDATE tenants SET contact_phone = '0911000002', tin = '0012345678' WHERE id = $1`,
		company); err != nil {
		return err
	}
	if err := s.plan(ctx, res.Principal, operator); err != nil {
		return err
	}
	if err := s.dispatcher(ctx); err != nil {
		return err
	}
	// Nobody needs the setup's emails: the demo addresses are confirmed, and
	// the first invoice is paid.
	return s.exec(ctx, `DELETE FROM emails
		WHERE tenant_id = $1 AND purpose IN ('email_verification', 'invoice', 'receipt')`, company)
}

// operator makes the account of the platform's operator.
func (s *seeder) operator(ctx context.Context) (identity.Actor, error) {
	res, err := s.app.SignUp.Register(ctx, identitydomain.SignUp{
		Company: "Kiflet Platform", City: "Addis Ababa", Password: adminPassword,
		Admin: identitydomain.Details{Name: "Platform Admin", Email: "admin@kiflet.et", Phone: "0911000001"},
	}, seedClient)
	if err != nil {
		return identity.Actor{}, fmt.Errorf("platform tenant: %w", err)
	}
	operator := res.Principal
	operator.Role = identitydomain.RolePlatformAdmin
	if err := s.exec(ctx, `UPDATE users SET role = $2 WHERE id = $1`, operator.UserID, operator.Role); err != nil {
		return identity.Actor{}, err
	}
	// The platform's own account never pays: Enterprise limits, no period.
	if err := s.exec(ctx, `UPDATE tenants
		SET plan = 'enterprise', max_drivers = 500, sms_quota = 10000, sms_month_quota = 10000, trial_ends_at = NULL
		WHERE id = $1`, operator.TenantID); err != nil {
		return identity.Actor{}, err
	}
	return operator.Actor(identity.SourceDashboard, seedClient.IP, seedClient.UserAgent), nil
}

// plan pays for the Business plan the way a customer does: the company chooses
// the plan, and the platform's operator records its bank transfer. Its trial is
// over, so the paid month starts now.
func (s *seeder) plan(ctx context.Context, admin *identity.Principal, operator identity.Actor) error {
	invoice, err := s.app.Plans.ChoosePlan(ctx, admin, billing.Business, billing.Monthly, seedClient)
	if err != nil {
		return fmt.Errorf("demo plan: %w", err)
	}
	if err := s.exec(ctx, `UPDATE tenants SET trial_ends_at = NOW() - INTERVAL '1 minute' WHERE id = $1`,
		admin.TenantID); err != nil {
		return err
	}
	if err := s.app.Operator.MarkPaid(ctx, operator, invoice, "CBE-DEMO-0001", "Demo data"); err != nil {
		return fmt.Errorf("demo payment: %w", err)
	}
	return nil
}

// dispatcher invites one, who has chosen a password and confirmed their address.
func (s *seeder) dispatcher(ctx context.Context) error {
	invited, err := s.app.Team.Invite(ctx, s.office, identitydomain.Details{
		Name: "Dawit Bekele", Email: "dispatch@kiflet.et", Phone: "0911000003", Role: identitydomain.RoleDispatcher,
	})
	if err != nil {
		return fmt.Errorf("dispatcher: %w", err)
	}
	password, err := hash.Password(demoPassword)
	if err != nil {
		return err
	}
	if err := identityapp.NewUsers(s.pool).SetPassword(ctx, s.pool, invited.ID, password); err != nil {
		return err
	}
	return s.exec(ctx, `UPDATE users SET email_verified_at = NOW() WHERE id = $1`, invited.ID)
}

// fleet adds the vehicles, and a driver for each.
func (s *seeder) fleet(ctx context.Context) error {
	vehicles, err := s.vehicles(ctx)
	if err != nil {
		return err
	}
	pin, err := hash.PIN(demoPIN)
	if err != nil {
		return err
	}
	for i, d := range []struct {
		name, phone string
		licence     int
	}{
		{"Abebe Kebede", "0912345601", 900}, {"Tigist Haile", "0912345602", 420}, {"Mulugeta Alemu", "0912345603", 610},
		{"Hana Girma", "0912345604", 1100}, {"Yonas Tadesse", "0912345605", 14},
	} {
		added, err := s.app.Drivers.Add(ctx, s.office, fleetapp.DriverDetails{
			Name: d.name, Phone: d.phone, VehicleID: vehicles[i].String(), LicenceUntil: s.inDays(d.licence),
		})
		if err != nil {
			return fmt.Errorf("driver %s: %w", d.name, err)
		}
		if err := identityapp.NewUsers(s.pool).SetPIN(ctx, s.pool, added.ID, pin); err != nil {
			return err
		}
		s.drivers = append(s.drivers, added.Account)
	}
	return nil
}

// vehicles adds the trucks. One of their papers runs out soon.
func (s *seeder) vehicles(ctx context.Context) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	for _, v := range []struct {
		plate, kind         string
		capacityKg          float64
		insured, inspection int
	}{
		{"3-A12345 AA", "heavy_truck", 25000, 210, 120},
		{"3-B54321 AA", "trailer", 40000, 95, 260},
		{"2-C77881 OR", "medium_truck", 12000, 300, 75},
		{"3-A99012 AA", "light_truck", 6000, 150, 190},
		{"3-B33210 AA", "refrigerated", 8000, 240, 6},
	} {
		added, err := s.app.Vehicles.Create(ctx, s.office, fleet.Details{
			Plate: v.plate, Type: v.kind, CapacityKg: v.capacityKg, InService: true,
			InsuredUntil: s.inDays(v.insured), InspectionDue: s.inDays(v.inspection),
		})
		if err != nil {
			return nil, fmt.Errorf("vehicle %s: %w", v.plate, err)
		}
		ids = append(ids, added.ID)
	}
	return ids, nil
}

// inDays is the date so many days from now, as a paper's last day is given.
func (s *seeder) inDays(days int) string { return s.now.AddDate(0, 0, days).Format(time.DateOnly) }
