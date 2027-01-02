//go:build integration

package integration

import (
	"testing"

	supportapp "github.com/kiflet/backend/internal/modules/support/app"
	"github.com/kiflet/backend/internal/modules/support/domain"
	"github.com/kiflet/backend/internal/modules/support/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// TestTicketsOfAnotherCompany (FR-005, FR-049): a company's questions, asked for or changed as
// if they were another company's, are never seen or touched, on a connection that sees every
// company's rows.
func TestTicketsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us, them := adminOf(t, e.company("Curious Freight")), adminOf(t, e.company("Private Freight"))
	db := everyRow{pool}
	q := store.New(db)
	tickets := supportapp.NewTickets(db, unheard{}, domain.Words{})
	theirs, err := tickets.Open(everyone, them, "Plates", "How do I change one?")
	if err != nil {
		t.Fatal(err)
	}

	missing := func(what string, err error) {
		t.Helper()
		if !apperror.IsNotFound(err) {
			t.Errorf("theirs %s as ours: %v", what, err)
		}
	}
	_, _, err = tickets.Get(everyone, us, theirs)
	missing("read", err)
	missing("written to", tickets.Reply(everyone, us, theirs, "Hello"))
	missing("closed", tickets.Close(everyone, us, theirs))
	if list, err := tickets.Of(everyone, us, us.TenantID); err != nil || len(list) != 0 {
		t.Errorf("our questions: %+v, %v", list, err)
	}
	if said, err := q.ListMessages(everyone, store.ListMessagesParams{TicketID: theirs, TenantID: us.TenantID}); err != nil || len(said) != 0 {
		t.Errorf("what they wrote, as ours: %+v, %v", said, err)
	}

	// What changes a row by its ID, given another company's.
	if err := q.SetTicketStatus(everyone, store.SetTicketStatusParams{ID: theirs, TenantID: us.TenantID, Status: "closed"}); err != nil {
		t.Fatal(err)
	}
	if err := tickets.Rename(everyone, db, us.TenantID, them.UserID, "Someone else"); err != nil {
		t.Fatal(err)
	}
	admins, err := q.ListAdmins(everyone, us.TenantID)
	if err != nil || len(admins) != 1 || admins[0].FullName != "Owner of Curious Freight" {
		t.Errorf("our admins: %+v, %v", admins, err)
	}
	found, said, err := tickets.Get(everyone, them, theirs)
	if err != nil || found.Status != domain.Open || len(said) != 1 || said[0].Author != them.Name {
		t.Errorf("their question after that: %+v, %+v, %v", found, said, err)
	}
	if err := tickets.Rename(everyone, db, them.TenantID, them.UserID, "Former staff member"); err != nil {
		t.Fatal(err)
	}
	if _, said, err = tickets.Get(everyone, them, theirs); err != nil || said[0].Author != "Former staff member" {
		t.Errorf("their words once renamed: %+v, %v", said, err)
	}
}
