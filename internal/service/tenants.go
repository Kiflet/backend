package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// Companies is what it needs of the tenancy module (tenancy/app.Companies).
type Companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// TenantService manages companies: settings, usage, and the platform
// operator's view across them.
type TenantService struct{ *core }

// Get loads a tenant.
func (s *TenantService) Get(ctx context.Context, id uuid.UUID) (db.Tenant, error) {
	return s.tenant(ctx, s.q, id)
}

// Usage is a company's consumption against its plan.
type Usage struct {
	Plan               model.Plan
	ActiveDrivers      int64
	MaxDrivers         int32
	Vehicles           int64
	Staff              int64
	ShipmentsThisMonth int64
	DeliveredThisMonth int64
	// SMSThisMonth counts the texts sent this calendar month that count
	// against SMSIncluded, the month's allowance: on a plan that started
	// this month, those since it started.
	SMSThisMonth int64
	SMSIncluded  int32
	TrialEnds    *time.Time
}

// DriverPlaces is how many active drivers a company has, how many its plan
// allows, and the plan's name.
func (s *TenantService) DriverPlaces(ctx context.Context, tenantID uuid.UUID) (used int64, allowed int32, plan string, err error) {
	t, err := s.Get(ctx, tenantID)
	if err != nil {
		return 0, 0, "", err
	}
	used, err = s.users.CountDrivers(ctx, s.q.Conn(), tenantID)
	return used, t.MaxDrivers, model.PlanName(t.Plan), err
}

// Usage reports a company's consumption this calendar month.
func (s *TenantService) Usage(ctx context.Context, tenantID uuid.UUID) (*Usage, error) {
	t, err := s.Get(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	now := s.now().In(s.cfg.Location)
	month := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, s.cfg.Location)
	u := &Usage{MaxDrivers: t.MaxDrivers, SMSIncluded: t.SmsMonthQuota, TrialEnds: t.TrialEndsAt}
	u.Plan, _ = model.PlanByCode(t.Plan)
	if u.Plan.Code == "" {
		u.Plan = model.Plan{Code: t.Plan, Name: t.Plan, MaxDrivers: t.MaxDrivers}
	}
	if u.ActiveDrivers, err = s.users.CountDrivers(ctx, s.q.Conn(), tenantID); err != nil {
		return nil, err
	}
	if u.Vehicles, err = s.fleet.CountInService(ctx, s.q.Conn(), tenantID); err != nil {
		return nil, err
	}
	if u.Staff, err = s.users.CountStaff(ctx, s.q.Conn(), tenantID); err != nil {
		return nil, err
	}
	if u.ShipmentsThisMonth, err = s.shipmentData.CountCreatedSince(ctx, s.q.Conn(), shipments.CreatedSince{TenantID: tenantID, CreatedAt: month}); err != nil {
		return nil, err
	}
	if u.DeliveredThisMonth, err = s.shipmentData.CountDeliveredSince(ctx, s.q.Conn(), shipments.DeliveredSince{TenantID: tenantID, ActualDelivery: database.OrNull(month)}); err != nil {
		return nil, err
	}
	// A trial's allowance covers the whole trial (TextAllowances), so its
	// meter counts from the start.
	since := month
	if t.Plan == model.PlanTrial {
		since = t.CreatedAt
	} else if t.SubscribedAt != nil && t.SubscribedAt.After(since) {
		since = *t.SubscribedAt
	}
	if u.SMSThisMonth, err = s.texts.PartsSentSince(ctx, s.q.Conn(), tenantID, since); err != nil {
		return nil, err
	}
	return u, nil
}

// All lists every company with activity figures, for the platform operator.
func (s *TenantService) All(ctx context.Context, p *Principal) ([]db.ListTenantsWithStatsRow, error) {
	if !p.IsPlatformAdmin() {
		return nil, ErrUnauthorized
	}
	return s.q.ListTenantsWithStats(ctx, nil)
}

// Company is one of them; the platform's own account isn't.
func (s *TenantService) Company(ctx context.Context, p *Principal, id uuid.UUID) (db.ListTenantsWithStatsRow, error) {
	if !p.IsPlatformAdmin() {
		return db.ListTenantsWithStatsRow{}, ErrUnauthorized
	}
	rows, err := s.q.ListTenantsWithStats(ctx, database.OrNull(id))
	if err != nil {
		return db.ListTenantsWithStatsRow{}, err
	}
	if len(rows) == 0 || id == uuid.Nil || id == p.TenantID {
		return db.ListTenantsWithStatsRow{}, notFound("Company not found.")
	}
	return rows[0], nil
}
