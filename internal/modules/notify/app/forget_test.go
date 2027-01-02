package app

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
)

// TestForget: a company's messages to someone go, by its ID and where they were sent.
func TestForget(t *testing.T) {
	p, company, broken := databasetest.New(), uuid.New(), errors.New("the connection was lost")
	loads := []uuid.UUID{uuid.New()}
	texts, emails := &Texts{}, &Emails{}
	forget := map[string]func() error{
		"DeleteTextsOfLoads": func() error { return texts.ForgetLoads(t.Context(), p, loads) },
		"DeleteTextsTo":      func() error { return texts.Forget(t.Context(), p, company, "+251911000001") },
		"DeleteEmailsTo":     func() error { return emails.Forget(t.Context(), p, company, "abebe@example.com") },
	}
	for query, do := range forget {
		if err := do(); err != nil {
			t.Errorf("%s: %v", query, err)
		}
	}
	if got := databasetest.Last[[]uuid.UUID](t, p, "DeleteTextsOfLoads"); !slices.Equal(got, loads) {
		t.Errorf("deleted the texts of %v", got)
	}
	if got := databasetest.Last[store.DeleteTextsToParams](t, p, "DeleteTextsTo"); *got.TenantID != company ||
		got.Phone != "+251911000001" {
		t.Errorf("deleted the texts of %+v", got)
	}
	if got := databasetest.Last[store.DeleteEmailsToParams](t, p, "DeleteEmailsTo"); *got.TenantID != company ||
		got.Address != "abebe@example.com" {
		t.Errorf("deleted the email of %+v", got)
	}
	for query, do := range forget {
		p.Fails[query] = broken
		if err := do(); !errors.Is(err, broken) {
			t.Errorf("%s without a database: %v", query, err)
		}
	}
}

// TestWaiting: what waits to be sent, for the figures that the operators watch.
func TestWaiting(t *testing.T) {
	p, broken := databasetest.New(), errors.New("the connection was lost")
	p.Finds["CountWaitingTexts"] = []any{store.CountWaitingTextsRow{Waiting: 3, OldestSeconds: 90.5}}
	p.Finds["CountWaitingEmails"] = []any{store.CountWaitingEmailsRow{Waiting: 2, OldestSeconds: 1}}
	texts, emails := &Texts{q: store.New(p)}, &Emails{q: store.New(p)}
	if n, oldest, err := texts.Waiting(t.Context()); n != 3 || oldest != 90500*time.Millisecond || err != nil {
		t.Errorf("%d texts for %v, %v", n, oldest, err)
	}
	if n, oldest, err := emails.Waiting(t.Context()); n != 2 || oldest != time.Second || err != nil {
		t.Errorf("%d emails for %v, %v", n, oldest, err)
	}
	p.Fails["CountWaitingTexts"], p.Fails["CountWaitingEmails"] = broken, broken
	if _, _, err := texts.Waiting(t.Context()); !errors.Is(err, broken) {
		t.Errorf("texts without a database: %v", err)
	}
	if _, _, err := emails.Waiting(t.Context()); !errors.Is(err, broken) {
		t.Errorf("email without a database: %v", err)
	}
}
