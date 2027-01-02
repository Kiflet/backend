// Package identity is the identity module (docs/architecture.md, section 4):
// who is calling, with what role, through which session. It owns users,
// sessions, the codes sent by SMS, the links sent by email and sign-ups that
// wait for their code.
//
// Its use cases are in app; whoever calls one declares the interface it needs.
package identity

import (
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// Principal is the authenticated caller of a request, with what the
// request needs to know of their company.
type Principal struct {
	SessionID  uuid.UUID
	UserID     uuid.UUID
	TenantID   uuid.UUID
	Role       string
	Name       string
	Phone      string
	Email      string
	TenantName string
	TenantPlan string
	TrialEnds  *time.Time
	// SubscriptionEnds is when the company's plan ends, if its renewal was
	// turned off.
	SubscriptionEnds *time.Time
	// DebtNumber and DebtDue are the company's oldest unpaid renewal or
	// usage invoice, if any: read-only mode follows from them.
	DebtNumber string
	DebtDue    *time.Time
	// MustChangeCredential is set after an admin reset or on first login
	// with an issued credential. The caller may do nothing else until it is
	// changed.
	MustChangeCredential bool
	// EmailVerified reports whether Email has been confirmed by a link.
	EmailVerified bool
}

// IsDriver reports whether a driver is calling.
func (p *Principal) IsDriver() bool { return p.Role == domain.RoleDriver }

// CanManageFleet reports whether they may change the vehicles and the drivers.
func (p *Principal) CanManageFleet() bool { return domain.CanManageFleet(p.Role) }

// CanManageCompany reports whether they may change the company: its team, its
// settings and its plan.
func (p *Principal) CanManageCompany() bool { return domain.CanManageCompany(p.Role) }

// IsPlatformAdmin reports whether they are the platform's operator.
func (p *Principal) IsPlatformAdmin() bool { return p.Role == domain.RolePlatformAdmin }

// Actor builds the record of who did something, for history and audit.
func (p *Principal) Actor(source, ip, userAgent string) Actor {
	return Actor{
		UserID: p.UserID, TenantID: p.TenantID, Name: p.Name, Role: p.Role,
		Source: source, IP: ip, UserAgent: userAgent,
	}
}

// Actor is who performed an action and through what channel.
type Actor struct {
	UserID uuid.UUID
	// KeyID is the API key that acted, when one did.
	KeyID     uuid.UUID
	TenantID  uuid.UUID
	Name      string
	Role      string
	Source    string
	IP        string
	UserAgent string
}

// IsDriver reports whether a driver acted.
func (a Actor) IsDriver() bool { return a.Role == domain.RoleDriver }

// CanManageFleet reports whether whoever acted may change the vehicles and
// the drivers.
func (a Actor) CanManageFleet() bool { return domain.CanManageFleet(a.Role) }

// CanManageCompany reports whether whoever acted may change the company: its
// team, its settings and its plan.
func (a Actor) CanManageCompany() bool { return domain.CanManageCompany(a.Role) }

// IsPlatformAdmin reports whether the platform's operator acted.
func (a Actor) IsPlatformAdmin() bool { return a.Role == domain.RolePlatformAdmin }

// CompanyRoles are the roles that see a company's billing, and its live updates.
var CompanyRoles = domain.CompanyRoles

// Where an action came from, matching the shipment_events check
// constraint.
const (
	SourceDashboard = "dashboard"
	SourceApp       = "app"
	SourceSMS       = "sms"
	SourceSystem    = "system"
	SourceCustomer  = "customer"
	SourceAPI       = "api"
)

// SystemActor is the platform acting on its own, such as a scheduled
// check.
func SystemActor(tenantID uuid.UUID) Actor {
	return Actor{TenantID: tenantID, Name: "System", Source: SourceSystem}
}

// ClientInfo is where a request came from.
type ClientInfo struct {
	IP        string
	UserAgent string
	// DeviceID is the driver app's own name for the phone.
	DeviceID string
}

// ErrNotAllowed is an action that the caller's role doesn't allow.
var ErrNotAllowed = apperror.Forbidden("You do not have permission to do that.")
