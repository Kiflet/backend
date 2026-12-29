package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// standing says whether a company may add to its account (billing's).
type standing interface {
	// RequireWritable refuses a company that hasn't paid.
	RequireWritable(ctx context.Context, conn database.Conn, tenantID uuid.UUID) error
}

// Team is a company's office staff, and what its admins do about them
// (FR-004).
type Team struct {
	db        db
	accounts  *Accounts
	access    *Access
	companies companies
	standing  standing
	audit     auditLog
	texts     texts
	names     Names
}

// TeamDeps are what Team needs.
type TeamDeps struct {
	DB        db
	Accounts  *Accounts
	Access    *Access
	Companies companies
	Standing  standing
	Audit     auditLog
	Texts     texts
	Names     Names
}

// NewTeam makes Team.
func NewTeam(d TeamDeps) *Team {
	return &Team{
		db: d.DB, accounts: d.Accounts, access: d.Access, companies: d.Companies, standing: d.Standing,
		audit: d.Audit, texts: d.Texts, names: d.Names,
	}
}

// TeamList is who is in a company's office, by the group each is in.
type TeamList map[domain.TeamGroup][]identity.Account

// List is a company's team, or those a search finds.
func (t *Team) List(ctx context.Context, company uuid.UUID, search string) (TeamList, error) {
	rows, err := staff(ctx, t.db, company)
	if err != nil {
		return nil, err
	}
	out := TeamList{}
	for _, u := range rows {
		m := accountOf(u)
		if !m.Matches(search) {
			continue
		}
		g := domain.GroupMember(m.Active, m.MustChoose, m.LastSignIn != nil)
		out[g] = append(out[g], m)
	}
	return out, nil
}

// Member is someone in a company's office. A driver isn't.
func (t *Team) Member(ctx context.Context, company, id uuid.UUID) (identity.Account, error) {
	u, err := personByID(ctx, t.db, company, id)
	if err != nil {
		return identity.Account{}, err
	}
	if u.Role == domain.RoleDriver {
		return identity.Account{}, identity.ErrNoUser
	}
	return accountOf(u), nil
}

// keepAnAdmin refuses a change that would leave a company without anyone to
// manage it: except is who would no longer.
func keepAnAdmin(ctx context.Context, tx *database.Tx, company, except uuid.UUID) error {
	rows, err := staff(ctx, tx, company)
	if err != nil {
		return err
	}
	for _, u := range rows {
		if u.ID != except && u.Role == domain.RoleAdmin && u.IsActive {
			return nil
		}
	}
	return apperror.Conflict("The company needs at least one active admin.")
}
