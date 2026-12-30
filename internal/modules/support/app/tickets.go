// Package app is the support module's use cases, on Postgres.
package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/modules/support/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// errNoTicket is a ticket that isn't there, or is another company's.
var errNoTicket = apperror.NotFound("Ticket not found.")

// db is the database (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(context.Context, *database.Tx) error) error
}

// emails are sent by the notify module (notify/app.Emails).
type emails interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Email)
}

// Tickets are the companies' questions. Each side is emailed when the other writes.
type Tickets struct {
	db     db
	emails emails
	words  domain.Words
}

// NewTickets makes Tickets.
func NewTickets(on db, mail emails, words domain.Words) *Tickets {
	return &Tickets{db: on, emails: mail, words: words}
}

// Open starts a ticket for the company of whoever asks.
func (t *Tickets) Open(ctx context.Context, by identity.Actor, subject, body string) (uuid.UUID, error) {
	if by.IsPlatformAdmin() {
		return uuid.Nil, identity.ErrNotAllowed
	}
	subject, body, err := domain.Question(subject, body)
	if err != nil {
		return uuid.Nil, err
	}
	var id uuid.UUID
	err = t.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		id, err = store.New(tx).CreateTicket(ctx, store.CreateTicketParams{
			TenantID: by.TenantID, Subject: subject, OpenedBy: database.OrNull(by.UserID),
		})
		if err != nil {
			return fmt.Errorf("open a ticket: %w", err)
		}
		opened, err := find(ctx, tx, by, id)
		if err != nil {
			return err
		}
		if err := write(ctx, tx, by, opened, body); err != nil {
			return err
		}
		return t.tellOperators(ctx, tx, t.words.Asked(opened, by.Name, body, true))
	})
	return id, err
}

// Reply adds to a ticket, which then waits for the other side.
func (t *Tickets) Reply(ctx context.Context, by identity.Actor, id uuid.UUID, body string) error {
	body, err := domain.Body(body)
	if err != nil {
		return err
	}
	return t.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		found, err := find(ctx, tx, by, id)
		if err != nil {
			return err
		}
		if err := write(ctx, tx, by, found, body); err != nil {
			return err
		}
		if err := setStatus(ctx, tx, found, domain.After(by.IsPlatformAdmin())); err != nil {
			return err
		}
		if by.IsPlatformAdmin() {
			return t.tellCompany(ctx, tx, found, t.words.Answer(found, body))
		}
		return t.tellOperators(ctx, tx, t.words.Asked(found, by.Name, body, false))
	})
}

// Close ends a ticket; writing to it again reopens it.
func (t *Tickets) Close(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	return t.db.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		found, err := find(ctx, tx, by, id)
		if err != nil {
			return err
		}
		return setStatus(ctx, tx, found, domain.Closed)
	})
}

// write adds what someone wrote to a ticket.
func write(ctx context.Context, tx *database.Tx, by identity.Actor, t domain.Ticket, body string) error {
	err := store.New(tx).AddMessage(ctx, store.AddMessageParams{
		TicketID: t.ID, TenantID: t.TenantID, AuthorID: database.OrNull(by.UserID), AuthorName: by.Name,
		FromPlatform: by.IsPlatformAdmin(), Body: body,
	})
	if err != nil {
		return fmt.Errorf("write to a ticket: %w", err)
	}
	return nil
}

func setStatus(ctx context.Context, tx *database.Tx, t domain.Ticket, s domain.Status) error {
	err := store.New(tx).SetTicketStatus(ctx, store.SetTicketStatusParams{
		ID: t.ID, TenantID: t.TenantID, Status: string(s),
	})
	if err != nil {
		return fmt.Errorf("say whose turn a ticket is: %w", err)
	}
	return nil
}

// find is a ticket of the company of whoever asks, or any company's for the operator.
func find(ctx context.Context, conn database.Conn, by identity.Actor, id uuid.UUID) (domain.Ticket, error) {
	q := store.GetTicketParams{ID: id, TenantID: &by.TenantID}
	if by.IsPlatformAdmin() {
		q.TenantID = nil
	}
	r, err := store.New(conn).GetTicket(ctx, q)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return domain.Ticket{}, errNoTicket
	case err != nil:
		return domain.Ticket{}, fmt.Errorf("find a ticket: %w", err)
	}
	return domain.Ticket{
		ID: r.ID, TenantID: r.TenantID, Company: r.Company, Number: r.Number, Subject: r.Subject,
		Status: domain.Status(r.Status), CreatedAt: r.CreatedAt,
		OpenedBy: domain.Person{Name: r.OpenedByName, Email: r.OpenedByEmail},
	}, nil
}

// tellOperators emails the people running Kiflet.
func (t *Tickets) tellOperators(ctx context.Context, tx *database.Tx, e domain.Email) error {
	// They and their email are no company's.
	ctx = database.ForEveryCompany(ctx)
	operators, err := store.New(tx).ListOperators(ctx)
	if err != nil {
		return fmt.Errorf("the people running Kiflet: %w", err)
	}
	for _, o := range operators {
		t.send(ctx, tx, uuid.Nil, domain.Person{Name: o.FullName, Email: o.Email}, e)
	}
	return nil
}

// tellCompany emails whoever opened a ticket, or the company's admins once they have gone.
func (t *Tickets) tellCompany(ctx context.Context, tx *database.Tx, of domain.Ticket, e domain.Email) error {
	if of.OpenedBy.Email != "" {
		t.send(ctx, tx, of.TenantID, of.OpenedBy, e)
		return nil
	}
	admins, err := store.New(tx).ListAdmins(ctx, of.TenantID)
	if err != nil {
		return fmt.Errorf("a company's admins: %w", err)
	}
	for _, a := range admins {
		t.send(ctx, tx, of.TenantID, domain.Person{Name: a.FullName, Email: a.Email}, e)
	}
	return nil
}

func (t *Tickets) send(ctx context.Context, tx *database.Tx, tenantID uuid.UUID, to domain.Person, e domain.Email) {
	t.emails.Queue(ctx, tx, notify.Email{
		TenantID: tenantID, To: to.Email, Name: to.Name, Purpose: notify.EmailSupport,
		Subject: e.Subject, Paragraphs: e.Paragraphs,
	})
}

// Rename puts another name on what someone wrote, for a person whose details are removed.
func (*Tickets) Rename(ctx context.Context, conn database.Conn, tenantID, author uuid.UUID, name string) error {
	err := store.New(conn).RenameAuthor(ctx, store.RenameAuthorParams{
		TenantID: tenantID, AuthorID: &author, Name: name,
	})
	if err != nil {
		return fmt.Errorf("rename who wrote to a ticket: %w", err)
	}
	return nil
}
