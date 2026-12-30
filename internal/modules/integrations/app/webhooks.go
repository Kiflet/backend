package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
	"github.com/kiflet/backend/internal/platform/work"
)

// Webhooks are the addresses of a company's own that are told what happens to its loads,
// and the messages to them (FR-047).
type Webhooks struct {
	WebhooksDeps
	poster poster
}

// WebhooksDeps are what Webhooks needs of the rest of the app.
type WebhooksDeps struct {
	DB        db
	Companies companies
	Audit     auditLog
	Work      handoff
	Log       *slog.Logger
	// Product is what the app is called, and Site its address.
	Product string
	Site    string
	// Anywhere lets webhooks lead to unencrypted and private addresses, for development.
	Anywhere bool
	Now      func() time.Time
}

// NewWebhooks makes Webhooks.
func NewWebhooks(d WebhooksDeps) *Webhooks {
	return &Webhooks{WebhooksDeps: d, poster: newClient(d.Product, d.Anywhere, d.Now)}
}

// List is a company's webhooks with how each does, the oldest first.
func (w *Webhooks) List(ctx context.Context, tenantID uuid.UUID) ([]domain.Listed, error) {
	rows, err := store.New(w.DB).ListWebhooks(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("a company's webhooks: %w", err)
	}
	out := make([]domain.Listed, len(rows))
	for i, r := range rows {
		out[i] = domain.Listed{
			Webhook: domain.Webhook{
				ID: r.ID, URL: r.Url, Events: r.Events, Secret: r.Secret, Active: r.Active, Version: r.Version,
				CreatedAt: r.CreatedAt,
			},
			LastDeliveredAt: database.OrNull(r.LastDeliveredAt), FailedThisWeek: int(r.FailedWeek),
		}
	}
	return out, nil
}

// Get is one of a company's webhooks.
func (w *Webhooks) Get(ctx context.Context, tenantID, id uuid.UUID) (domain.Webhook, error) {
	row, err := store.New(w.DB).GetWebhook(ctx, store.GetWebhookParams{ID: id, TenantID: tenantID})
	if err := found(err, domain.ErrNoWebhook, "find a webhook"); err != nil {
		return domain.Webhook{}, err
	}
	return webhookOf(row), nil
}

// Create adds a webhook and is its ID.
func (w *Webhooks) Create(ctx context.Context, by identity.Actor, url string, events []string) (uuid.UUID, error) {
	if !by.CanManageCompany() {
		return uuid.Nil, identity.ErrNotAllowed
	}
	url, events, err := w.check(url, events)
	if err != nil {
		return uuid.Nil, err
	}
	var made domain.Webhook
	err = w.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		// The company is held, so that requests sent together can't all pass the count.
		if _, err := w.Companies.Hold(ctx, tx, by.TenantID); err != nil {
			return err
		}
		q := store.New(tx)
		has, err := q.CountWebhooks(ctx, by.TenantID)
		if err != nil {
			return fmt.Errorf("count a company's webhooks: %w", err)
		}
		if has >= domain.MostWebhooks {
			return domain.ErrTooManyWebhooks
		}
		row, err := q.CreateWebhook(ctx, store.CreateWebhookParams{
			TenantID: by.TenantID, Url: url, Events: events, Secret: domain.NewSecret(),
			CreatedBy: database.OrNull(by.UserID),
		})
		if err != nil {
			return fmt.Errorf("add a webhook: %w", err)
		}
		made = webhookOf(row)
		w.record(ctx, tx, by, audit.Entry{Action: "webhook_created", EntityID: made.ID, NewValue: told(made)})
		return nil
	})
	return made.ID, err
}

// check is an address and events as they are kept.
func (w *Webhooks) check(url string, events []string) (string, []string, error) {
	url, err := domain.CheckURL(url, w.Anywhere)
	if err != nil {
		return "", nil, err
	}
	events, err = domain.CheckEvents(events)
	return url, events, err
}

// Change is what someone changes of a webhook; what is nil stays.
type Change struct {
	URL    *string
	Events *[]string
}

// Update changes a webhook, if it is at a version that is expected. The messages that
// still wait go to its new address.
func (w *Webhooks) Update(
	ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, c Change,
) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	return w.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		q := store.New(tx)
		row, err := q.HoldWebhook(ctx, store.HoldWebhookParams{ID: id, TenantID: by.TenantID})
		if err := found(err, domain.ErrNoWebhook, "find a webhook"); err != nil {
			return err
		}
		if err := expected.Check(row.Version); err != nil {
			return err
		}
		was := webhookOf(row)
		now := was
		if c.URL != nil {
			now.URL = *c.URL
		}
		if c.Events != nil {
			now.Events = *c.Events
		}
		if now.URL, now.Events, err = w.check(now.URL, now.Events); err != nil {
			return err
		}
		err = q.ChangeWebhook(ctx, store.ChangeWebhookParams{
			ID: id, TenantID: by.TenantID, Url: now.URL, Events: now.Events,
		})
		if err != nil {
			return fmt.Errorf("change a webhook: %w", err)
		}
		w.record(ctx, tx, by, audit.Entry{
			Action: "webhook_updated", EntityID: id, OldValue: told(was), NewValue: told(now),
		})
		return nil
	})
}

// Pause keeps a webhook's messages waiting for it.
func (w *Webhooks) Pause(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	return w.setActive(ctx, by, id, false, "webhook_paused")
}

// Resume sends to a webhook again, what waited first.
func (w *Webhooks) Resume(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	if err := w.setActive(ctx, by, id, true, "webhook_resumed"); err != nil {
		return err
	}
	w.Work.Wake(ctx, work.Webhooks)
	return nil
}

func (w *Webhooks) setActive(
	ctx context.Context, by identity.Actor, id uuid.UUID, active bool, action audit.Action,
) error {
	return w.alter(ctx, by, func(ctx context.Context, tx *database.Tx) error {
		row, err := store.New(tx).SetWebhookActive(ctx, store.SetWebhookActiveParams{
			ID: id, TenantID: by.TenantID, Active: active,
		})
		if err := found(err, domain.ErrNoWebhook, "pause or resume a webhook"); err != nil {
			return err
		}
		w.record(ctx, tx, by, audit.Entry{Action: action, EntityID: id, NewValue: map[string]any{"url": row.Url}})
		return nil
	})
}

// RollSecret gives a webhook a new secret, and is that. Its messages are signed with it
// from now on, those that are tried again too.
func (w *Webhooks) RollSecret(ctx context.Context, by identity.Actor, id uuid.UUID) (string, error) {
	secret := domain.NewSecret()
	err := w.alter(ctx, by, func(ctx context.Context, tx *database.Tx) error {
		row, err := store.New(tx).SetWebhookSecret(ctx, store.SetWebhookSecretParams{
			ID: id, TenantID: by.TenantID, Secret: secret,
		})
		if err := found(err, domain.ErrNoWebhook, "change a webhook's secret"); err != nil {
			return err
		}
		w.record(ctx, tx, by, audit.Entry{
			Action: "webhook_secret_rolled", EntityID: id, NewValue: map[string]any{"url": row.Url},
		})
		return nil
	})
	if err != nil {
		return "", err
	}
	return secret, nil
}

// Delete removes a webhook and its messages.
func (w *Webhooks) Delete(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	return w.alter(ctx, by, func(ctx context.Context, tx *database.Tx) error {
		row, err := store.New(tx).DeleteWebhook(ctx, store.DeleteWebhookParams{ID: id, TenantID: by.TenantID})
		if err := found(err, domain.ErrNoWebhook, "remove a webhook"); err != nil {
			return err
		}
		w.record(ctx, tx, by, audit.Entry{
			Action: "webhook_deleted", EntityID: id, OldValue: told(webhookOf(row)),
		})
		return nil
	})
}

// alter runs a change in a transaction, for someone who may make it.
func (w *Webhooks) alter(
	ctx context.Context, by identity.Actor, change func(ctx context.Context, tx *database.Tx) error,
) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	return w.DB.InTx(ctx, change)
}

// record writes what someone did to a webhook in the audit log.
func (w *Webhooks) record(ctx context.Context, tx *database.Tx, by identity.Actor, did audit.Entry) {
	did.EntityType = onWebhook
	w.Audit.Write(ctx, tx, did.By(by))
}

// told is what the audit log keeps of a webhook: where it is, and what it is told of.
func told(w domain.Webhook) map[string]any { return map[string]any{"url": w.URL, "events": w.Events} }

func webhookOf(r store.WebhookEndpoint) domain.Webhook {
	return domain.Webhook{
		ID: r.ID, URL: r.Url, Events: r.Events, Secret: r.Secret, Active: r.Active, Version: r.Version,
		CreatedAt: r.CreatedAt,
	}
}
