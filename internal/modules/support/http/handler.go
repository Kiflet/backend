// Package http is the support module's operations of the API: a company's questions, and the
// operator's inbox of them all. Each reads its request, calls one use case and writes the
// answer; who may call it is internal/web's router's to check, and again the use case's.
package http

import (
	"context"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/support/app"
	"github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// tickets are the companies' questions (app.Tickets).
type tickets interface {
	Open(ctx context.Context, by identity.Actor, subject, body string) (uuid.UUID, error)
	Reply(ctx context.Context, by identity.Actor, id uuid.UUID, body string) error
	Close(ctx context.Context, by identity.Actor, id uuid.UUID) error
	Get(ctx context.Context, by identity.Actor, id uuid.UUID) (domain.Ticket, []domain.Message, error)
	Of(ctx context.Context, by identity.Actor, tenantID uuid.UUID) ([]domain.Listed, error)
	Inbox(ctx context.Context, by identity.Actor, tab domain.Status, page, length int) (app.InboxPage, error)
}

// Handler answers the operations.
type Handler struct {
	tickets tickets
	contact api.Support
}

// New makes a Handler. contact is how to reach Kiflet, and what the help pages name.
func New(t tickets, contact api.Support) *Handler { return &Handler{tickets: t, contact: contact} }

// GetSupport says how to reach Kiflet.
func (h *Handler) GetSupport(context.Context, api.GetSupportRequestObject) (api.GetSupportResponseObject, error) {
	return api.GetSupport200JSONResponse(h.contact), nil
}

// ListTickets is what the company asked.
func (h *Handler) ListTickets(
	ctx context.Context, _ api.ListTicketsRequestObject,
) (api.ListTicketsResponseObject, error) {
	list, err := h.Of(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	return api.ListTickets200JSONResponse{Tickets: list}, nil
}

// Of are a company's questions, for the operator's page of the company too.
func (h *Handler) Of(ctx context.Context, tenantID uuid.UUID) ([]api.TicketSummary, error) {
	list, err := h.tickets.Of(ctx, identity.ActorFrom(ctx), tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]api.TicketSummary, len(list))
	for i, t := range list {
		out[i] = summary(t)
	}
	return out, nil
}

// OpenTicket asks something new.
func (h *Handler) OpenTicket(
	ctx context.Context, r api.OpenTicketRequestObject,
) (api.OpenTicketResponseObject, error) {
	id, err := h.tickets.Open(ctx, identity.ActorFrom(ctx), r.Body.Subject, r.Body.Body)
	if err != nil {
		return nil, err
	}
	t, err := h.ticket(ctx, id)
	return api.OpenTicket201JSONResponse(t), err
}

// GetTicket is a question with what was written since.
func (h *Handler) GetTicket(ctx context.Context, r api.GetTicketRequestObject) (api.GetTicketResponseObject, error) {
	t, err := h.ticket(ctx, r.Id)
	return api.GetTicket200JSONResponse(t), err
}

// ReplyToTicket adds to it.
func (h *Handler) ReplyToTicket(
	ctx context.Context, r api.ReplyToTicketRequestObject,
) (api.ReplyToTicketResponseObject, error) {
	if err := h.tickets.Reply(ctx, identity.ActorFrom(ctx), r.Id, r.Body.Body); err != nil {
		return nil, err
	}
	t, err := h.ticket(ctx, r.Id)
	return api.ReplyToTicket200JSONResponse(t), err
}

// CloseTicket ends it.
func (h *Handler) CloseTicket(
	ctx context.Context, r api.CloseTicketRequestObject,
) (api.CloseTicketResponseObject, error) {
	if err := h.tickets.Close(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	t, err := h.ticket(ctx, r.Id)
	return api.CloseTicket200JSONResponse(t), err
}

// ListPlatformTickets is every company's questions, for the operator.
func (h *Handler) ListPlatformTickets(
	ctx context.Context, r api.ListPlatformTicketsRequestObject,
) (api.ListPlatformTicketsResponseObject, error) {
	tab, err := apihttp.Tab(r.Params.Tab, domain.Tabs)
	if err != nil {
		return nil, err
	}
	number, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	page, err := h.tickets.Inbox(ctx, identity.ActorFrom(ctx), tab, number, length)
	if err != nil {
		return nil, err
	}
	out := api.ListPlatformTickets200JSONResponse{
		Tabs: apihttp.Tabs(text.KindTicketTab, domain.Tabs, page.Count),
		Page: number, PerPage: length, Total: page.Count[tab],
		Tickets: make([]api.PlatformTicket, len(page.Tickets)),
	}
	for i, t := range page.Tickets {
		out.Tickets[i] = api.PlatformTicket{
			Company: api.CompanyRef{Id: &t.TenantID, Name: t.Company}, Ticket: summary(t),
		}
	}
	return out, nil
}

// ticket is a question as either side sees it.
func (h *Handler) ticket(ctx context.Context, id uuid.UUID) (api.Ticket, error) {
	t, said, err := h.tickets.Get(ctx, identity.ActorFrom(ctx), id)
	if err != nil {
		return api.Ticket{}, err
	}
	out := api.Ticket{
		Id: t.ID, Number: t.Number, Subject: t.Subject, Status: apihttp.Code(text.KindTicket, t.Status),
		Company: t.Company, OpenedBy: t.OpenedBy.Name, CreatedAt: t.CreatedAt.UTC(),
		Messages: make([]api.TicketMessage, len(said)), Actions: []string{"reply"},
	}
	if t.Status != domain.Closed {
		out.Actions = append(out.Actions, "close")
	}
	for i, m := range said {
		out.Messages[i] = api.TicketMessage{Author: m.Author, FromKiflet: m.FromOperator, Body: m.Body, At: m.At.UTC()}
	}
	return out, nil
}

func summary(t domain.Listed) api.TicketSummary {
	return api.TicketSummary{
		Id: t.ID, Number: t.Number, Subject: t.Subject, Status: apihttp.Code(text.KindTicket, t.Status),
		OpenedBy: t.OpenedBy.Name, Messages: t.Messages, CreatedAt: t.CreatedAt.UTC(), UpdatedAt: t.UpdatedAt.UTC(),
	}
}
