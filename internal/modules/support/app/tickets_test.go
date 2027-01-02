package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/modules/support/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
	company = uuid.New()
	ticket  = uuid.New()
	almaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	kebede  = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Kebede", Role: "platform_admin"}
)

// played plays Postgres and the notify module.
type played struct {
	*databasetest.Postgres

	emailed []notify.Email
}

func (p *played) Queue(_ context.Context, _ *database.Tx, m notify.Email) {
	p.emailed = append(p.emailed, m)
}

// newPlayed has a ticket that Almaz opened, and two people running Kiflet.
func newPlayed() *played {
	p := &played{Postgres: databasetest.New()}
	p.Finds = map[string][]any{
		"CreateTicket": {ticket},
		"GetTicket": {store.GetTicketRow{
			ID: ticket, TenantID: company, Company: "Abay Freight", Number: 1007, Subject: "Plates", Status: "open",
			CreatedAt: now, OpenedByName: "Almaz", OpenedByEmail: "almaz@abay.et",
		}},
		"ListOperators": {
			store.ListOperatorsRow{FullName: "Kebede", Email: "kebede@kiflet.example"},
			store.ListOperatorsRow{FullName: "Sara", Email: "sara@kiflet.example"},
		},
	}
	return p
}

func (p *played) tickets() *Tickets {
	return NewTickets(p, p, domain.Words{Product: "Kiflet", Site: "https://kiflet.example"})
}

// to are whom the emails went to, in order.
func (p *played) to() []string {
	var out []string
	for _, e := range p.emailed {
		out = append(out, e.Name+" <"+e.To+">")
	}
	return out
}

var operators = []string{"Kebede <kebede@kiflet.example>", "Sara <sara@kiflet.example>"}

func TestOpen(t *testing.T) {
	p := newPlayed()
	id, err := p.tickets().Open(t.Context(), almaz, " Plates ", " How do I change one? ")
	if err != nil || id != ticket || !p.Committed {
		t.Fatalf("%v, %v, kept %v", id, err, p.Committed)
	}
	same(t, "the ticket", databasetest.Last[store.CreateTicketParams](t, p.Postgres, "CreateTicket"),
		store.CreateTicketParams{TenantID: company, Subject: "Plates", OpenedBy: &almaz.UserID})
	same(t, "the question", databasetest.Last[store.AddMessageParams](t, p.Postgres, "AddMessage"), store.AddMessageParams{
		TicketID: ticket, TenantID: company, AuthorID: &almaz.UserID, AuthorName: "Almaz", Body: "How do I change one?",
	})
	same(t, "who is told", p.to(), operators)
	same(t, "an email", p.emailed[0], notify.Email{
		To: "kebede@kiflet.example", Name: "Kebede", Purpose: notify.EmailSupport, Subject: "[#1007] Plates — Abay Freight",
		Paragraphs: []string{
			"Almaz of Abay Freight opened ticket #1007:", "> How do I change one?",
			"Answer it at https://kiflet.example/app/platform/support/" + ticket.String(),
		},
	})

	p = newPlayed()
	if _, err := p.tickets().Open(t.Context(), kebede, "Plates", "How?"); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("the operator asking: %v", err)
	}
	if _, err := p.tickets().Open(t.Context(), almaz, "", "How?"); !invalid(err) {
		t.Errorf("without a subject: %v", err)
	}
	if len(p.Ran) != 0 {
		t.Errorf("refused, and still ran %v", p.Ran)
	}
	failing(t, func(p *played) error {
		_, err := p.tickets().Open(t.Context(), almaz, "Plates", "How?")
		return err
	}, "CreateTicket", "GetTicket", "AddMessage", "ListOperators", databasetest.End)
}

func TestReply(t *testing.T) {
	p := newPlayed()
	if err := p.tickets().Reply(t.Context(), almaz, ticket, " And its colour? "); err != nil || !p.Committed {
		t.Fatalf("%v, kept %v", err, p.Committed)
	}
	same(t, "the company's ticket", databasetest.Last[store.GetTicketParams](t, p.Postgres, "GetTicket"),
		store.GetTicketParams{ID: ticket, TenantID: &company})
	same(t, "what was written", databasetest.Last[store.AddMessageParams](t, p.Postgres, "AddMessage").Body, "And its colour?")
	same(t, "whose turn it is", databasetest.Last[store.SetTicketStatusParams](t, p.Postgres, "SetTicketStatus"),
		store.SetTicketStatusParams{ID: ticket, TenantID: company, Status: "open"})
	same(t, "who is told", p.to(), operators)
	same(t, "of what", p.emailed[0].Paragraphs[0], "Almaz of Abay Freight replied to ticket #1007:")

	p = newPlayed()
	if err := p.tickets().Reply(t.Context(), kebede, ticket, "On its page."); err != nil {
		t.Fatal(err)
	}
	same(t, "any company's ticket", databasetest.Last[store.GetTicketParams](t, p.Postgres, "GetTicket"),
		store.GetTicketParams{ID: ticket})
	same(t, "the answer", databasetest.Last[store.AddMessageParams](t, p.Postgres, "AddMessage"), store.AddMessageParams{
		TicketID: ticket, TenantID: company, AuthorID: &kebede.UserID, AuthorName: "Kebede", FromPlatform: true,
		Body: "On its page.",
	})
	same(t, "whose turn it is after", databasetest.Last[store.SetTicketStatusParams](t, p.Postgres, "SetTicketStatus").Status,
		"answered")
	same(t, "the asker is told", p.to(), []string{"Almaz <almaz@abay.et>"})
	same(t, "as the company's email", p.emailed[0].TenantID, company)

	if err := p.tickets().Reply(t.Context(), almaz, ticket, " "); !invalid(err) {
		t.Errorf("an empty reply: %v", err)
	}
	failing(t, func(p *played) error { return p.tickets().Reply(t.Context(), almaz, ticket, "And?") },
		"GetTicket", "AddMessage", "SetTicketStatus", "ListOperators", databasetest.End)
}

// Once whoever asked has gone, the answer goes to the company's admins.
func TestReplyToSomeoneWhoLeft(t *testing.T) {
	left := func() *played {
		p := newPlayed()
		p.Finds["GetTicket"] = []any{store.GetTicketRow{ID: ticket, TenantID: company, Number: 1007}}
		p.Finds["ListAdmins"] = []any{
			store.ListAdminsRow{FullName: "Hana", Email: "hana@abay.et"}, store.ListAdminsRow{FullName: "Dawit", Email: "dawit@abay.et"},
		}
		return p
	}
	p := left()
	if err := p.tickets().Reply(t.Context(), kebede, ticket, "On its page."); err != nil {
		t.Fatal(err)
	}
	same(t, "whose admins", databasetest.Last[uuid.UUID](t, p.Postgres, "ListAdmins"), company)
	same(t, "who is told", p.to(), []string{"Hana <hana@abay.et>", "Dawit <dawit@abay.et>"})

	p = left()
	p.Fails["ListAdmins"] = errDown
	if err := p.tickets().Reply(t.Context(), kebede, ticket, "On its page."); !errors.Is(err, errDown) || p.Committed {
		t.Errorf("without the admins: %v, kept %v", err, p.Committed)
	}
}

func TestClose(t *testing.T) {
	p := newPlayed()
	if err := p.tickets().Close(t.Context(), almaz, ticket); err != nil || !p.Committed {
		t.Fatalf("%v, kept %v", err, p.Committed)
	}
	same(t, "the status", databasetest.Last[store.SetTicketStatusParams](t, p.Postgres, "SetTicketStatus"),
		store.SetTicketStatusParams{ID: ticket, TenantID: company, Status: "closed"})
	if len(p.emailed) != 0 {
		t.Errorf("closing it emailed %v", p.to())
	}
	failing(t, func(p *played) error { return p.tickets().Close(t.Context(), almaz, ticket) },
		"GetTicket", "SetTicketStatus", databasetest.End)
}

func TestGet(t *testing.T) {
	p := newPlayed()
	p.Finds["ListMessages"] = []any{
		store.ListMessagesRow{AuthorName: "Almaz", Body: "How?", CreatedAt: now},
		store.ListMessagesRow{AuthorName: "Kebede", FromPlatform: true, Body: "On its page.", CreatedAt: now.Add(time.Hour)},
	}
	got, said, err := p.tickets().Get(t.Context(), kebede, ticket)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the ticket", got, domain.Ticket{
		ID: ticket, TenantID: company, Company: "Abay Freight", Number: 1007, Subject: "Plates", Status: domain.Open,
		CreatedAt: now, OpenedBy: domain.Person{Name: "Almaz", Email: "almaz@abay.et"},
	})
	same(t, "what was written", said, []domain.Message{
		{Author: "Almaz", Body: "How?", At: now},
		{Author: "Kebede", FromOperator: true, Body: "On its page.", At: now.Add(time.Hour)},
	})
	same(t, "whose messages", databasetest.Last[store.ListMessagesParams](t, p.Postgres, "ListMessages"),
		store.ListMessagesParams{TicketID: ticket, TenantID: company})

	p.Finds["GetTicket"] = nil
	if _, _, err := p.tickets().Get(t.Context(), almaz, ticket); !apperror.IsNotFound(err) {
		t.Errorf("another company's: %v", err)
	}
	failing(t, func(p *played) error {
		_, _, err := p.tickets().Get(t.Context(), almaz, ticket)
		return err
	}, "GetTicket", "ListMessages")
}

func TestOf(t *testing.T) {
	p := newPlayed()
	p.Finds["ListTickets"] = []any{store.ListTicketsRow{
		ID: ticket, TenantID: company, Number: 1007, Subject: "Plates", Status: "closed", CreatedAt: now,
		UpdatedAt: now.Add(time.Hour), OpenedByName: "Almaz", Messages: 3,
	}}
	for who, by := range map[string]identity.Actor{"the company": almaz, "the operator": kebede} {
		got, err := p.tickets().Of(t.Context(), by, company)
		if err != nil {
			t.Fatal(err)
		}
		same(t, who, got, []domain.Listed{{
			Ticket: domain.Ticket{
				ID: ticket, TenantID: company, Number: 1007, Subject: "Plates", Status: domain.Closed, CreatedAt: now,
				OpenedBy: domain.Person{Name: "Almaz"},
			},
			Messages: 3, UpdatedAt: now.Add(time.Hour),
		}})
	}
	for who, by := range map[string]identity.Actor{
		"another company": {TenantID: uuid.New(), Role: "admin"}, "the operator's own": {TenantID: company, Role: "platform_admin"},
	} {
		if got, err := p.tickets().Of(t.Context(), by, company); !errors.Is(err, identity.ErrNotAllowed) || got != nil {
			t.Errorf("%s: %v, %v", who, got, err)
		}
	}
	failing(t, func(p *played) error {
		_, err := p.tickets().Of(t.Context(), almaz, company)
		return err
	}, "ListTickets")
}

func TestInbox(t *testing.T) {
	p := newPlayed()
	p.Finds["CountTickets"] = []any{
		store.CountTicketsRow{Status: "open", Tickets: 2}, store.CountTicketsRow{Status: "closed", Tickets: 5},
	}
	p.Finds["ListInbox"] = []any{store.ListInboxRow{
		ID: ticket, TenantID: company, Company: "Abay Freight", Number: 1007, Subject: "Plates", Status: "open",
		CreatedAt: now, UpdatedAt: now, OpenedByName: "Almaz", Messages: 1,
	}}
	got, err := p.tickets().Inbox(t.Context(), kebede, domain.Open, 3, 20)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the page", got, InboxPage{
		Count: map[domain.Status]int{domain.Open: 2, domain.Closed: 5, domain.All: 7},
		Tickets: []domain.Listed{{
			Ticket: domain.Ticket{
				ID: ticket, TenantID: company, Company: "Abay Freight", Number: 1007, Subject: "Plates", Status: domain.Open,
				CreatedAt: now, OpenedBy: domain.Person{Name: "Almaz"},
			},
			Messages: 1, UpdatedAt: now,
		}},
	})
	same(t, "one tab", databasetest.Last[store.ListInboxParams](t, p.Postgres, "ListInbox"),
		store.ListInboxParams{Status: new("open"), MaxRows: 20, Skip: 40})
	if _, err := p.tickets().Inbox(t.Context(), kebede, domain.All, 1, 20); err != nil {
		t.Fatal(err)
	}
	same(t, "every ticket", databasetest.Last[store.ListInboxParams](t, p.Postgres, "ListInbox"), store.ListInboxParams{MaxRows: 20})
	if _, err := p.tickets().Inbox(t.Context(), almaz, domain.Open, 1, 20); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("a company reading it: %v", err)
	}
	failing(t, func(p *played) error {
		_, err := p.tickets().Inbox(t.Context(), kebede, domain.All, 1, 20)
		return err
	}, "CountTickets", "ListInbox")
}

func TestWaiting(t *testing.T) {
	p := newPlayed()
	p.Finds["CountWaiting"] = []any{int64(4)}
	if n, err := p.tickets().Waiting(t.Context()); err != nil || n != 4 {
		t.Errorf("%d, %v", n, err)
	}
	failing(t, func(p *played) error {
		_, err := p.tickets().Waiting(t.Context())
		return err
	}, "CountWaiting")
}

func TestRename(t *testing.T) {
	p := newPlayed()
	if err := p.tickets().Rename(t.Context(), p, company, almaz.UserID, "Former staff member"); err != nil {
		t.Fatal(err)
	}
	same(t, "whose words", databasetest.Last[store.RenameAuthorParams](t, p.Postgres, "RenameAuthor"),
		store.RenameAuthorParams{TenantID: company, AuthorID: &almaz.UserID, Name: "Former staff member"})
	failing(t, func(p *played) error {
		return p.tickets().Rename(t.Context(), p, company, almaz.UserID, "Former staff member")
	}, "RenameAuthor")
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
}

func invalid(err error) bool {
	e, ok := apperror.As(err)
	return ok && e.Kind == apperror.KindInvalid
}

// failing does something with each query failing in turn: it says so, and keeps nothing.
func failing(t *testing.T, do func(p *played) error, queries ...string) {
	t.Helper()
	for _, q := range queries {
		p := newPlayed()
		p.Fails[q] = errDown
		if err := do(p); !errors.Is(err, errDown) || p.Committed {
			t.Errorf("without %s: %v, kept %v", q, err, p.Committed)
		}
	}
}
