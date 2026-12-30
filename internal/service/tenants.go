package service

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// Companies is what it needs of the tenancy module (tenancy/app.Companies).
type Companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// TenantService is the platform operator's view of the companies.
type TenantService struct{ *core }

// Get loads a tenant.
func (s *TenantService) Get(ctx context.Context, id uuid.UUID) (db.Tenant, error) {
	return s.tenant(ctx, s.q, id)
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
