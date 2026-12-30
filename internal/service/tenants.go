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
