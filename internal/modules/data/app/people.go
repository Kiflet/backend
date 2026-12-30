package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/data/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// people are the companies' people (identity/app.Users).
type people interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error)
	Forget(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID, name string) error
}

// sessions are who is signed in (identity/app.Sessions).
type sessions interface {
	EndAll(ctx context.Context, conn database.Conn, userID uuid.UUID) error
}

// Named keeps people's names with what they did (shipments/app.Service, support/app.Tickets).
type Named interface {
	Rename(ctx context.Context, conn database.Conn, tenantID, who uuid.UUID, name string) error
}

// Phones know of drivers' phones (driversync/app.Phones, notify/app.Pushes).
type Phones interface {
	Forget(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error
}

// messages are what was sent to people's phones or addresses (notify/app.Texts, Emails).
type messages interface {
	Forget(ctx context.Context, conn database.Conn, tenantID uuid.UUID, to string) error
}

// People removes what identifies people who left their company (AC-041.6).
type People struct{ PeopleDeps }

// PeopleDeps are what People needs.
type PeopleDeps struct {
	DB       db
	Accounts people
	Sessions sessions
	// Names are kept by the loads' history and the questions to Kiflet.
	Names []Named
	// Phones are known to the driver app's sync and to the pushes.
	Phones        []Phones
	Texts, Emails messages
	Audit         auditLog
}

// NewPeople makes People.
func NewPeople(d PeopleDeps) *People { return &People{d} }

// AnonymisePerson removes what identifies someone who has left: their name, phone, email and
// sign-in, and what was sent to them. Their loads, deliveries and history stay, under what
// domain.Former calls them, and so does what the audit log says that they did.
func (p *People) AnonymisePerson(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	if !by.CanManageCompany() || by.IsPlatformAdmin() {
		return identity.ErrNotAllowed
	}
	if id == by.UserID {
		return apperror.Invalid("", "You can't remove your own details.")
	}
	return forgetting(ctx, p.DB, func(ctx context.Context, tx *database.Tx) error {
		who, err := p.Accounts.Get(ctx, tx, by.TenantID, id)
		if err != nil {
			return err
		}
		if who.AnonymisedAt != nil {
			return apperror.Conflict("This person's details were already removed.")
		}
		if who.IsActive {
			return apperror.Conflict("Deactivate " + who.FullName + " first.")
		}
		if err := p.forget(ctx, tx, who); err != nil {
			return err
		}
		p.Audit.Write(ctx, tx, audit.Entry{
			Action: "user_anonymised", EntityType: audit.OnPerson, EntityID: id,
			NewValue: map[string]string{"role": who.Role},
		}.By(by))
		return nil
	})
}

// forget has each module remove what it keeps of someone.
func (p *People) forget(ctx context.Context, tx *database.Tx, who identity.User) error {
	name := domain.Former(identity.IsDriver(who))
	if err := p.Accounts.Forget(ctx, tx, who.TenantID, who.ID, name); err != nil {
		return err
	}
	for _, m := range p.Names {
		if err := m.Rename(ctx, tx, who.TenantID, who.ID, name); err != nil {
			return err
		}
	}
	for _, m := range p.Phones {
		if err := m.Forget(ctx, tx, who.TenantID, who.ID); err != nil {
			return err
		}
	}
	if who.Phone != nil {
		if err := p.Texts.Forget(ctx, tx, who.TenantID, *who.Phone); err != nil {
			return err
		}
	}
	if who.Email != nil {
		if err := p.Emails.Forget(ctx, tx, who.TenantID, *who.Email); err != nil {
			return err
		}
	}
	return p.Sessions.EndAll(ctx, tx, who.ID)
}
