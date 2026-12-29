// Package tenancy is the tenancy module (docs/architecture.md, section 4): the
// companies, their profile and settings. It owns tenants, but for the columns
// about a company's plan and what it owes, which are billing's.
//
// Its use cases are in app; whoever calls one declares the interface it needs.
package tenancy

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/tenancy/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// ErrNoCompany is a company that isn't there.
var ErrNoCompany = apperror.NotFound("Company not found.")

// Settings are a company's profile and when its customers and drivers are
// texted.
type Settings = domain.Settings

// Company is a trucking company that uses Kiflet, or Kiflet's own account,
// which its operator signs in to.
type Company struct {
	ID      uuid.UUID
	Version int32
	// Active is false once the operator has suspended it.
	Active    bool
	CreatedAt time.Time
	// Plan is the code of its plan, which billing changes.
	Plan string
	Settings
}

// NewCompany is a company signing up, on the plan given.
type NewCompany struct {
	Name         string
	ContactPhone string
	ContactEmail string
	City         string
	Plan         string
	MaxDrivers   int32
	TrialEndsAt  time.Time
}
