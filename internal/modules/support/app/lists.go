package app

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/modules/support/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// Get is a ticket with what was written, the oldest first: one of the company of whoever
// asks, or any company's for the operator.
func (t *Tickets) Get(ctx context.Context, by identity.Actor, id uuid.UUID) (domain.Ticket, []domain.Message, error) {
	found, err := find(ctx, t.db, by, id)
	if err != nil {
		return domain.Ticket{}, nil, err
	}
	rows, err := store.New(t.db).ListMessages(ctx, store.ListMessagesParams{TicketID: id, TenantID: found.TenantID})
	if err != nil {
		return domain.Ticket{}, nil, fmt.Errorf("what was written to a ticket: %w", err)
	}
	said := make([]domain.Message, len(rows))
	for i, r := range rows {
		said[i] = domain.Message{Author: r.AuthorName, FromOperator: r.FromPlatform, Body: r.Body, At: r.CreatedAt}
	}
	return found, said, nil
}

// Of are a company's tickets, the closed ones last: one's own company's, or any for the
// operator.
func (t *Tickets) Of(ctx context.Context, by identity.Actor, tenantID uuid.UUID) ([]domain.Listed, error) {
	if by.IsPlatformAdmin() == (tenantID == by.TenantID) {
		return nil, identity.ErrNotAllowed
	}
	rows, err := store.New(t.db).ListTickets(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("a company's tickets: %w", err)
	}
	out := make([]domain.Listed, len(rows))
	for i, r := range rows {
		out[i] = domain.Listed{
			Ticket: domain.Ticket{
				ID: r.ID, TenantID: r.TenantID, Number: r.Number, Subject: r.Subject, Status: domain.Status(r.Status),
				CreatedAt: r.CreatedAt, OpenedBy: domain.Person{Name: r.OpenedByName},
			},
			Messages: int(r.Messages), UpdatedAt: r.UpdatedAt,
		}
	}
	return out, nil
}

// InboxPage is a page of the operator's inbox, with how many tickets each tab has.
type InboxPage struct {
	Tickets []domain.Listed
	Count   map[domain.Status]int
}

// Inbox is a page of one tab of every company's tickets, those that wait for the operator
// first.
func (t *Tickets) Inbox(
	ctx context.Context, by identity.Actor, tab domain.Status, page, length int,
) (InboxPage, error) {
	if !by.IsPlatformAdmin() {
		return InboxPage{}, identity.ErrNotAllowed
	}
	q := store.New(t.db)
	counts, err := q.CountTickets(ctx)
	if err != nil {
		return InboxPage{}, fmt.Errorf("count the tickets: %w", err)
	}
	out := InboxPage{Count: map[domain.Status]int{}}
	for _, c := range counts {
		out.Count[domain.Status(c.Status)] = int(c.Tickets)
		out.Count[domain.All] += int(c.Tickets)
	}
	var asked store.ListInboxParams
	asked.MaxRows, asked.Skip = database.Page(page, length)
	if tab != domain.All {
		asked.Status = new(string(tab))
	}
	rows, err := q.ListInbox(ctx, asked)
	if err != nil {
		return InboxPage{}, fmt.Errorf("the operator's inbox: %w", err)
	}
	for _, r := range rows {
		out.Tickets = append(out.Tickets, domain.Listed{
			Ticket: domain.Ticket{
				ID: r.ID, TenantID: r.TenantID, Company: r.Company, Number: r.Number, Subject: r.Subject,
				Status: domain.Status(r.Status), CreatedAt: r.CreatedAt, OpenedBy: domain.Person{Name: r.OpenedByName},
			},
			Messages: int(r.Messages), UpdatedAt: r.UpdatedAt,
		})
	}
	return out, nil
}

// Waiting is how many tickets wait for the operator.
func (t *Tickets) Waiting(ctx context.Context) (int, error) {
	n, err := store.New(t.db).CountWaiting(ctx)
	if err != nil {
		return 0, fmt.Errorf("count the tickets that wait: %w", err)
	}
	return int(n), nil
}
