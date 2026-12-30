//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	"github.com/kiflet/backend/internal/modules/identity"
	integrationsapp "github.com/kiflet/backend/internal/modules/integrations/app"
	integrationsdomain "github.com/kiflet/backend/internal/modules/integrations/domain"
	integrationsstore "github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/versions"
	"github.com/kiflet/backend/internal/platform/work"
)

// adminOf is someone of a company's office who may change its settings.
func adminOf(t *testing.T, c *browser) identity.Actor {
	t.Helper()
	return identity.Actor{
		TenantID: uuid.MustParse(c.tenant()), UserID: scalar[uuid.UUID](t, `SELECT id FROM users WHERE phone = $1`, c.phone),
		Name: "Almaz", Role: "admin",
	}
}

// TestKeysOfAnotherCompany (FR-046 AC-046.2): a company's keys are neither listed, counted
// nor revoked as another's, on a connection that sees every company's rows.
func TestKeysOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	us, them := adminOf(t, e.company("Asking Keys")), adminOf(t, e.company("Asked Keys"))
	log := slog.New(slog.DiscardHandler)
	keys := integrationsapp.NewKeys(integrationsapp.KeysDeps{
		DB: everyRow{pool}, Companies: heldCompanies{}, Audit: auditapp.NewLog(log), Log: log,
	})
	var theirs integrationsdomain.Key
	var secret string
	for range integrationsdomain.MostKeys {
		var err error
		if secret, theirs, err = keys.Create(everyone, them, "Warehouse"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := keys.Create(everyone, them, "One more"); !errors.Is(err, integrationsdomain.ErrTooManyKeys) {
		t.Errorf("their eleventh: %v", err)
	}
	if list, err := keys.List(everyone, us.TenantID); err != nil || len(list) != 0 {
		t.Errorf("ours are %+v, %v", list, err)
	}
	if _, _, err := keys.Create(everyone, us, "Ours"); err != nil {
		t.Errorf("our first: %v", err)
	}
	if err := keys.Revoke(everyone, us, theirs.ID); !errors.Is(err, integrationsdomain.ErrNoKey) {
		t.Errorf("theirs revoked as ours: %v", err)
	}
	if who, err := keys.Authenticate(everyone, secret, identity.ClientInfo{}); err != nil || who.TenantID != them.TenantID {
		t.Errorf("theirs acts as %+v, %v", who, err)
	}

	// Revoked by their own, it opens nothing, and comes after those that work.
	if err := keys.Revoke(everyone, them, theirs.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := keys.Authenticate(everyone, secret, identity.ClientInfo{}); !errors.Is(err, integrationsdomain.ErrBadKey) {
		t.Errorf("a revoked key: %v", err)
	}
	list, err := keys.List(everyone, them.TenantID)
	if err != nil || len(list) != integrationsdomain.MostKeys {
		t.Fatalf("theirs are %+v, %v", list, err)
	}
	if last := list[len(list)-1]; last.ID != theirs.ID || last.RevokedAt == nil || last.LastUsedAt == nil {
		t.Errorf("the last is %+v", last)
	}
}

// TestWebhooksOfAnotherCompany (FR-047 AC-047.2): a company's webhooks and what they were
// sent are neither seen, changed nor written to as another's, on a connection that sees
// every company's rows.
func TestWebhooksOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Webhooks"), e.company("Asked Webhooks")
	us, them := adminOf(t, ours), adminOf(t, theirs)
	load, _ := theirs.book("Addis Ababa", "Adama", "")
	db, log := everyRow{pool}, slog.New(slog.DiscardHandler)
	hooks := integrationsapp.NewWebhooks(integrationsapp.WebhooksDeps{
		DB: db, Companies: heldCompanies{}, Audit: auditapp.NewLog(log), Work: work.New(nil, nil, log), Log: log,
		Product: "Kiflet", Site: "https://kiflet.example", Now: time.Now,
	})
	const address = "https://erp.example.com/hooks"
	id, err := hooks.Create(everyone, them, address, []string{integrationsdomain.Delivered})
	if err != nil {
		t.Fatal(err)
	}
	// Paused, so that the app that is running sends none of its messages.
	if err := hooks.Pause(everyone, them, id); err != nil {
		t.Fatal(err)
	}
	if err := hooks.SendTest(everyone, them, id); err != nil {
		t.Fatal(err)
	}
	was, err := hooks.Get(everyone, them.TenantID, id)
	if err != nil {
		t.Fatal(err)
	}

	if list, err := hooks.List(everyone, us.TenantID); err != nil || len(list) != 0 {
		t.Errorf("ours are %+v, %v", list, err)
	}
	moved := "https://ours.example.com/hooks"
	for what, do := range map[string]func() error{
		"read": func() error { _, err := hooks.Get(everyone, us.TenantID, id); return err },
		"changed": func() error {
			return hooks.Update(everyone, us, id, versions.Parse(""), integrationsapp.Change{URL: &moved})
		},
		"resumed": func() error { return hooks.Resume(everyone, us, id) },
		"rolled":  func() error { _, err := hooks.RollSecret(everyone, us, id); return err },
		"removed": func() error { return hooks.Delete(everyone, us, id) },
		"tested":  func() error { return hooks.SendTest(everyone, us, id) },
	} {
		if err := do(); !errors.Is(err, integrationsdomain.ErrNoWebhook) {
			t.Errorf("theirs %s as ours: %v", what, err)
		}
	}
	if now, err := hooks.Get(everyone, them.TenantID, id); err != nil || !reflect.DeepEqual(now, was) {
		t.Errorf("theirs was %+v and is %+v, %v", was, now, err)
	}

	// What happens to a load of ours is no news to their webhook.
	delivered := func(company uuid.UUID) {
		t.Helper()
		change := events.Event{Type: "shipment.status_changed", Payload: shipments.Changed{
			Shipment: shipments.Shipment{ID: uuid.MustParse(load), TenantID: company},
			Change:   shipments.Change{Type: "status_changed", From: "arrived", To: "delivered"}, OccurredAt: time.Now(),
		}}
		if err := db.InTx(everyone, func(ctx context.Context, tx *database.Tx) error { return hooks.Follow(ctx, tx, change) }); err != nil {
			t.Fatal(err)
		}
	}
	delivered(us.TenantID)
	sent := func() []integrationsdomain.Message {
		t.Helper()
		page, err := hooks.Messages(everyone, them.TenantID, id, 1, 10)
		if err != nil {
			t.Fatal(err)
		}
		return page.Messages
	}
	if got := sent(); len(got) != 1 || got[0].Event != integrationsdomain.Test || got[0].State != integrationsdomain.Paused || got[0].Load != nil {
		t.Errorf("theirs was sent %+v", got)
	}
	delivered(them.TenantID)
	got := sent()
	if len(got) != 2 || got[0].Event != integrationsdomain.Delivered || got[0].Load == nil || got[0].Load.TrackingNumber == "" {
		t.Fatalf("theirs was sent %+v", got)
	}

	// The messages themselves, as ours.
	message := got[0].ID
	exec(t, `UPDATE webhook_deliveries SET status = 'failed' WHERE id = $1`, message)
	if err := hooks.SendAgain(everyone, us, id, message); !errors.Is(err, integrationsdomain.ErrNoMessage) {
		t.Errorf("theirs sent again as ours: %v", err)
	}
	q := integrationsstore.New(db)
	if rows, err := q.ListMessages(everyone, integrationsstore.ListMessagesParams{EndpointID: id, TenantID: us.TenantID, RowLimit: 10}); err != nil || len(rows) != 0 {
		t.Errorf("theirs listed as ours: %+v, %v", rows, err)
	}
	if to, err := q.GetTarget(everyone, integrationsstore.GetTargetParams{ID: id, TenantID: us.TenantID}); err == nil {
		t.Errorf("where theirs goes, read as ours: %+v", to)
	}
	if err := errors.Join(
		q.MarkMessageDelivered(everyone, integrationsstore.MarkMessageDeliveredParams{ID: message, TenantID: us.TenantID}),
		q.RetryMessage(everyone, integrationsstore.RetryMessageParams{ID: message, TenantID: us.TenantID, NextAttemptAt: time.Now()}),
		q.MarkMessageFailed(everyone, integrationsstore.MarkMessageFailedParams{ID: message, TenantID: us.TenantID, LastError: new("ours")}),
	); err != nil {
		t.Fatal(err)
	}
	if got := sent()[0]; got.State != integrationsdomain.Failed || got.Error != nil {
		t.Errorf("theirs, marked as ours, is %+v", got)
	}

	// Theirs goes again, and what is past keeping goes, whoever's it is.
	if err := hooks.SendAgain(everyone, them, id, message); err != nil || sent()[0].State != integrationsdomain.Paused {
		t.Errorf("sent again: %v", err)
	}
	exec(t, `UPDATE webhook_deliveries SET created_at = now() - INTERVAL '31 days' WHERE id = $1`, message)
	if err := hooks.DeleteOld(everyone); err != nil {
		t.Fatal(err)
	}
	if got := sent(); len(got) != 1 || got[0].ID == message {
		t.Errorf("after 30 days are kept %+v", got)
	}
}

// TestWebhookWorkerDies (FR-047 AC-047.3): a message whose worker died as it sent it goes
// again once its lease has ended, and one that was handed back isn't counted as a try.
func TestWebhookWorkerDies(t *testing.T) {
	e := newEnv(t)
	them := adminOf(t, e.company("Dying Webhooks"))
	db, log := everyRow{pool}, slog.New(slog.DiscardHandler)
	hooks := integrationsapp.NewWebhooks(integrationsapp.WebhooksDeps{
		DB: db, Companies: heldCompanies{}, Audit: auditapp.NewLog(log), Work: work.New(nil, nil, log), Log: log, Now: time.Now,
	})
	id, err := hooks.Create(everyone, them, "https://erp.example.com/hooks", []string{integrationsdomain.Delivered})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(hooks.Pause(everyone, them, id), hooks.SendTest(everyone, them, id)); err != nil {
		t.Fatal(err)
	}
	message := scalar[uuid.UUID](t, `SELECT id FROM webhook_deliveries WHERE endpoint_id = $1`, id)
	state := func() (status string, attempts int32) {
		t.Helper()
		if err := pool.QueryRow(everyone, `SELECT status, attempts FROM webhook_deliveries WHERE id = $1`, message).Scan(&status, &attempts); err != nil {
			t.Fatal(err)
		}
		return status, attempts
	}
	for _, lease := range []struct{ ends, want string }{{"1 minute", "sending"}, {"-1 minute", "queued"}} {
		exec(t, `UPDATE webhook_deliveries SET status = 'sending', attempts = 2, next_attempt_at = now() + $2::interval WHERE id = $1`, message, lease.ends)
		if err := hooks.RequeueStuck(everyone); err != nil {
			t.Fatal(err)
		}
		if status, attempts := state(); status != lease.want || attempts != 2 {
			t.Errorf("a lease that ends in %s: %s after %d attempts", lease.ends, status, attempts)
		}
	}
	exec(t, `UPDATE webhook_deliveries SET status = 'sending' WHERE id = $1`, message)
	if err := integrationsstore.New(db).ReleaseMessages(everyone, []uuid.UUID{message}); err != nil {
		t.Fatal(err)
	}
	if status, attempts := state(); status != "queued" || attempts != 1 {
		t.Errorf("handed back: %s after %d attempts", status, attempts)
	}
	if err := integrationsstore.New(db).ReleaseMessages(everyone, []uuid.UUID{message}); err != nil {
		t.Fatal(err)
	}
	if _, attempts := state(); attempts != 1 {
		t.Errorf("handed back twice: %d attempts", attempts)
	}
}
