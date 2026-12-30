package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/support/app"
	"github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var (
	now     = time.Date(2026, 12, 30, 12, 0, 0, 0, time.FixedZone("EAT", 3*60*60))
	company = uuid.New()
	ticket  = uuid.New()
	almaz   = identity.Principal{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin"}
)

// played plays the use cases, which refuse everything once told to.
type played struct {
	status domain.Status
	refuse error
	asked  []any
}

func (p *played) did(what ...any) error { p.asked = append(p.asked, what...); return p.refuse }

func (p *played) Open(_ context.Context, by identity.Actor, subject, body string) (uuid.UUID, error) {
	return ticket, p.did(by.Name, subject, body)
}

func (p *played) Reply(_ context.Context, by identity.Actor, id uuid.UUID, body string) error {
	p.status = domain.Open
	return p.did(by.Name, id, body)
}

func (p *played) Close(_ context.Context, by identity.Actor, id uuid.UUID) error {
	p.status = domain.Closed
	return p.did(by.Name, id)
}

func (p *played) Get(context.Context, identity.Actor, uuid.UUID) (domain.Ticket, []domain.Message, error) {
	return p.ticket(), []domain.Message{
		{Author: "Almaz", Body: "How?", At: now}, {Author: "Kebede", FromOperator: true, Body: "Like this.", At: now},
	}, p.refuse
}

func (p *played) ticket() domain.Ticket {
	return domain.Ticket{
		ID: ticket, TenantID: company, Company: "Abay Freight", Number: 1007, Subject: "Plates", Status: p.status,
		CreatedAt: now, OpenedBy: domain.Person{Name: "Almaz"},
	}
}

func (p *played) Of(_ context.Context, by identity.Actor, tenantID uuid.UUID) ([]domain.Listed, error) {
	return []domain.Listed{{Ticket: p.ticket(), Messages: 2, UpdatedAt: now}}, p.did(by.Name, tenantID)
}

func (p *played) Inbox(
	_ context.Context, by identity.Actor, tab domain.Status, page, length int,
) (app.InboxPage, error) {
	return app.InboxPage{
		Tickets: []domain.Listed{{Ticket: p.ticket(), Messages: 2, UpdatedAt: now}},
		Count:   map[domain.Status]int{domain.Open: 1, domain.All: 6},
	}, p.did(by.Name, tab, page, length)
}

var contact = api.Support{Phone: "0911000000", Hours: "Mon to Sat", DriverAppUrl: "https://kiflet.example/driver"}

// ask answers one request to an operation.
func ask(t *testing.T, p *played, op func(*api.ServerInterfaceWrapper) http.HandlerFunc, query, body string) *httptest.ResponseRecorder {
	t.Helper()
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(p, contact)}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := httptest.NewRequest(http.MethodPost, "/?"+query, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.SetPathValue("id", ticket.String())
	ctx := identity.WithPrincipal(r.Context(), &almaz)
	w := httptest.NewRecorder()
	op(ops)(w, r.WithContext(identity.WithActor(ctx, almaz.Actor("dashboard", "", ""))))
	return w
}

// answers checks what an operation says, and asks of the use cases.
func answers[T any](
	t *testing.T, p *played, op func(*api.ServerInterfaceWrapper) http.HandlerFunc, query, body string,
	status int, want T, asked ...any,
) {
	t.Helper()
	w := ask(t, p, op, query, body)
	var got T
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != status || !reflect.DeepEqual(got, want) {
		t.Errorf("%d %s, %v; want %d %+v", w.Code, w.Body, err, status, want)
	}
	if !reflect.DeepEqual(p.asked, asked) {
		t.Errorf("asked %v, want %v", p.asked, asked)
	}
	p.asked = nil
}

func code(code, label string) api.CodeLabel { return api.CodeLabel{Code: code, Label: label} }

func TestATicket(t *testing.T) {
	p := &played{status: domain.Open}
	at := now.UTC()
	want := api.Ticket{
		Id: ticket, Number: 1007, Subject: "Plates", Status: code("open", "Waiting for an answer"), Company: "Abay Freight",
		OpenedBy: "Almaz", CreatedAt: at, Actions: []string{"reply", "close"}, Messages: []api.TicketMessage{
			{Author: "Almaz", Body: "How?", At: at}, {Author: "Kebede", FromKiflet: true, Body: "Like this.", At: at},
		},
	}
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.OpenTicket },
		"", `{"subject": "Plates", "body": "How?"}`, http.StatusCreated, want, "Almaz", "Plates", "How?")
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.GetTicket },
		"", "", http.StatusOK, want)
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ReplyToTicket },
		"", `{"body": "And?"}`, http.StatusOK, want, "Almaz", ticket, "And?")
	want.Status, want.Actions = code("closed", "Closed"), []string{"reply"}
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.CloseTicket },
		"", "", http.StatusOK, want, "Almaz", ticket)
}

func TestLists(t *testing.T) {
	p := &played{status: domain.Answered}
	listed := api.TicketSummary{
		Id: ticket, Number: 1007, Subject: "Plates", Status: code("answered", "Answered"), OpenedBy: "Almaz", Messages: 2,
		CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
	}
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ListTickets },
		"", "", http.StatusOK, api.Tickets{Tickets: []api.TicketSummary{listed}}, "Almaz", company)
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ListPlatformTickets },
		"tab=all&page=2&per_page=20", "", http.StatusOK, api.PlatformTickets{
			Page: 2, PerPage: 20, Total: 6, Tabs: []api.Tab{
				{Code: "open", Label: "Waiting for an answer", Count: 1}, {Code: "answered", Label: "Answered"},
				{Code: "closed", Label: "Closed"}, {Code: "all", Label: "All", Count: 6},
			},
			Tickets: []api.PlatformTicket{{Company: api.CompanyRef{Id: &company, Name: "Abay Freight"}, Ticket: listed}},
		}, "Almaz", domain.All, 2, 20)
	answers(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.GetSupport },
		"", "", http.StatusOK, contact)
	if w := ask(t, p, func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ListPlatformTickets },
		"tab=lost", ""); w.Code != http.StatusBadRequest || len(p.asked) != 0 {
		t.Errorf("a tab there isn't: %d %s, asked %v", w.Code, w.Body, p.asked)
	}
}

func TestRefused(t *testing.T) {
	for name, op := range map[string]func(*api.ServerInterfaceWrapper) http.HandlerFunc{
		"open":  func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.OpenTicket },
		"get":   func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.GetTicket },
		"reply": func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ReplyToTicket },
		"close": func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.CloseTicket },
		"list":  func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ListTickets },
		"inbox": func(o *api.ServerInterfaceWrapper) http.HandlerFunc { return o.ListPlatformTickets },
	} {
		p := &played{refuse: apperror.NotFound("Ticket not found.")}
		if w := ask(t, p, op, "", `{"subject": "Plates", "body": "How?"}`); w.Code != http.StatusNotFound ||
			!strings.Contains(w.Body.String(), "Ticket not found.") {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}
