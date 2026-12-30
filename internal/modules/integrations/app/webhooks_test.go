package app

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

const erpURL = "https://erp.example.com/hooks"

// erp is a webhook as it is stored.
var erp = store.WebhookEndpoint{ //nolint:gosec // the secret is the example of Standard Webhooks
	ID: uuid.New(), TenantID: company, Url: erpURL, Events: []string{domain.ShipmentCreated},
	Secret: "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw",
	Active: true, CreatedAt: now, Version: 3,
}

func ofERP(action audit.Action, was, is any) audit.Entry {
	return audit.Entry{Action: action, EntityType: "webhook", EntityID: erp.ID, OldValue: was, NewValue: is}.By(almaz)
}

func TestListWebhooks(t *testing.T) {
	p := newPlayed()
	row := store.ListWebhooksRow{
		ID: erp.ID, TenantID: company, Url: erpURL, Events: erp.Events, Secret: erp.Secret, Active: true,
		CreatedAt: now, Version: 3, FailedWeek: 2, LastDeliveredAt: now,
	}
	silent := row
	silent.FailedWeek, silent.LastDeliveredAt = 0, time.Time{}
	p.finds["ListWebhooks"] = []any{row, silent}
	got, err := p.webhooks().List(t.Context(), company)
	one := webhookOf(erp)
	if want := []domain.Listed{{Webhook: one, LastDeliveredAt: &now, FailedThisWeek: 2}, {Webhook: one}}; err != nil ||
		!reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	p.fails["ListWebhooks"] = errDown
	if _, err := p.webhooks().List(t.Context(), company); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestGetWebhook(t *testing.T) {
	p := newPlayed()
	if _, err := p.webhooks().Get(t.Context(), company, erp.ID); !errors.Is(err, domain.ErrNoWebhook) {
		t.Errorf("one that there isn't: %v", err)
	}
	p.finds["GetWebhook"] = []any{erp}
	got, err := p.webhooks().Get(t.Context(), company, erp.ID)
	if want := (domain.Webhook{
		ID: erp.ID, URL: erpURL, Events: erp.Events, Secret: erp.Secret, Active: true, Version: 3, CreatedAt: now,
	}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	if !reflect.DeepEqual(p.gave["GetWebhook"][1], []any{erp.ID, company}) {
		t.Errorf("asked for %v", p.gave["GetWebhook"])
	}
}

func TestCreateWebhook(t *testing.T) {
	p := newPlayed()
	p.finds["CountWebhooks"], p.finds["CreateWebhook"] = []any{int64(4)}, []any{erp}
	id, err := p.webhooks().Create(t.Context(), almaz, " "+erpURL+"#top", []string{domain.ShipmentCreated})
	if err != nil || id != erp.ID || !p.committed {
		t.Fatalf("%s, %v", id, err)
	}
	got := p.gave["CreateWebhook"][0]
	secret, _ := got[3].(string)
	if !reflect.DeepEqual(got, []any{company, erpURL, erp.Events, secret, &almaz.UserID}) || len(secret) != len(erp.Secret) {
		t.Errorf("kept %v", got)
	}
	is := map[string]any{"url": erpURL, "events": erp.Events}
	if !reflect.DeepEqual(p.recorded, []audit.Entry{ofERP("webhook_created", nil, is)}) {
		t.Errorf("recorded %+v", p.recorded)
	}
	if p.ran[0] != "the company" {
		t.Errorf("the company isn't held first: %v", p.ran)
	}
}

func TestCreateWebhookRefused(t *testing.T) {
	for name, c := range map[string]struct {
		by     identity.Actor
		url    string
		events []string
		has    int64
		fails  string
		want   error
	}{
		"to a dispatcher": {by: hana, url: erpURL, events: erp.Events, want: identity.ErrNotAllowed},
		"to this machine": {
			by: almaz, url: "https://localhost/hooks", events: erp.Events,
			want: apperror.Invalid("url", "The address must be on the public internet."),
		},
		"for nothing":               {by: almaz, url: erpURL, want: apperror.Invalid("events", "Choose at least one event.")},
		"the sixth":                 {by: almaz, url: erpURL, events: erp.Events, has: 5, want: domain.ErrTooManyWebhooks},
		"the company can't be held": {by: almaz, url: erpURL, events: erp.Events, fails: "the company", want: errDown},
		"they can't be counted":     {by: almaz, url: erpURL, events: erp.Events, fails: "CountWebhooks", want: errDown},
		"it can't be stored":        {by: almaz, url: erpURL, events: erp.Events, fails: "CreateWebhook", want: errDown},
	} {
		p := newPlayed()
		p.finds["CountWebhooks"], p.finds["CreateWebhook"] = []any{c.has}, []any{erp}
		p.fails[c.fails] = errDown
		_, err := p.webhooks().Create(t.Context(), c.by, c.url, c.events)
		if (!errors.Is(err, c.want) && !reflect.DeepEqual(err, c.want)) || p.committed {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestUpdateWebhook(t *testing.T) {
	moved, more := "https://erp.example.com/v2", []string{domain.Delivered, domain.ShipmentCreated}
	sorted := []string{domain.ShipmentCreated, domain.Delivered}
	for name, c := range map[string]struct {
		change Change
		url    string
		events []string
	}{
		"its address": {Change{URL: &moved}, moved, erp.Events},
		"its events":  {Change{Events: &more}, erpURL, sorted},
		"both":        {Change{URL: &moved, Events: &more}, moved, sorted},
		"nothing":     {Change{}, erpURL, erp.Events},
	} {
		p := newPlayed()
		p.finds["HoldWebhook"] = []any{erp}
		if err := p.webhooks().Update(t.Context(), almaz, erp.ID, versions.Expected{3}, c.change); err != nil || !p.committed {
			t.Errorf("%s: %v", name, err)
		}
		if got := p.gave["ChangeWebhook"]; !reflect.DeepEqual(got, [][]any{{c.url, c.events, erp.ID, company}}) {
			t.Errorf("%s: kept %v", name, got)
		}
		was := map[string]any{"url": erpURL, "events": erp.Events}
		is := map[string]any{"url": c.url, "events": c.events}
		if !reflect.DeepEqual(p.recorded, []audit.Entry{ofERP("webhook_updated", was, is)}) {
			t.Errorf("%s: recorded %+v", name, p.recorded)
		}
	}
}

func TestUpdateWebhookRefused(t *testing.T) {
	bad, none := "ftp://erp.example.com", []string{}
	for name, c := range map[string]struct {
		by     identity.Actor
		from   int32
		change Change
		finds  []any
		fails  string
		want   error
	}{
		"to a dispatcher":      {by: hana, from: 3, finds: []any{erp}, want: identity.ErrNotAllowed},
		"one there isn't":      {by: almaz, from: 3, want: domain.ErrNoWebhook},
		"from an older copy":   {by: almaz, from: 2, finds: []any{erp}, want: versions.ErrMismatch},
		"to nowhere":           {by: almaz, from: 3, finds: []any{erp}, change: Change{URL: &bad}, want: apperror.Invalid("url", "Enter the full address, starting with https://.")},
		"for nothing":          {by: almaz, from: 3, finds: []any{erp}, change: Change{Events: &none}, want: apperror.Invalid("events", "Choose at least one event.")},
		"when it can't change": {by: almaz, from: 3, finds: []any{erp}, fails: "ChangeWebhook", want: errDown},
	} {
		p := newPlayed()
		p.finds["HoldWebhook"], p.fails[c.fails] = c.finds, errDown
		err := p.webhooks().Update(t.Context(), c.by, erp.ID, versions.Expected{c.from}, c.change)
		if (!errors.Is(err, c.want) && !reflect.DeepEqual(err, c.want)) || p.committed || len(p.recorded) > 0 {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// TestAlterWebhook: pausing one, resuming it, giving it another secret and removing it.
func TestAlterWebhook(t *testing.T) {
	roll := func(w *Webhooks, ctx context.Context, by identity.Actor, id uuid.UUID) error {
		_, err := w.RollSecret(ctx, by, id)
		return err
	}
	all, url := map[string]any{"url": erpURL, "events": erp.Events}, map[string]any{"url": erpURL}
	for name, c := range map[string]struct {
		do    func(w *Webhooks, ctx context.Context, by identity.Actor, id uuid.UUID) error
		query string
		given []any
		entry audit.Entry
		woken int
	}{
		"pause":  {(*Webhooks).Pause, "SetWebhookActive", []any{false, erp.ID, company}, ofERP("webhook_paused", nil, url), 0},
		"resume": {(*Webhooks).Resume, "SetWebhookActive", []any{true, erp.ID, company}, ofERP("webhook_resumed", nil, url), 1},
		"roll":   {roll, "SetWebhookSecret", nil, ofERP("webhook_secret_rolled", nil, url), 0},
		"delete": {(*Webhooks).Delete, "DeleteWebhook", []any{erp.ID, company}, ofERP("webhook_deleted", all, nil), 0},
	} {
		p := newPlayed()
		p.finds[c.query] = []any{erp}
		if err := c.do(p.webhooks(), t.Context(), almaz, erp.ID); err != nil || !p.committed || p.woken != c.woken {
			t.Errorf("%s: %v, woken %d times", name, err, p.woken)
		}
		if got := p.gave[c.query]; c.given != nil && !reflect.DeepEqual(got, [][]any{c.given}) {
			t.Errorf("%s: given %v", name, got)
		}
		if !reflect.DeepEqual(p.recorded, []audit.Entry{c.entry}) {
			t.Errorf("%s: recorded %+v", name, p.recorded)
		}
		if err := c.do(p.webhooks(), t.Context(), hana, erp.ID); !errors.Is(err, identity.ErrNotAllowed) {
			t.Errorf("%s by a dispatcher: %v", name, err)
		}
		p = newPlayed()
		if err := c.do(p.webhooks(), t.Context(), almaz, erp.ID); !errors.Is(err, domain.ErrNoWebhook) || p.woken > 0 {
			t.Errorf("%s one that there isn't: %v", name, err)
		}
	}
}

func TestRollSecret(t *testing.T) {
	p := newPlayed()
	p.finds["SetWebhookSecret"] = []any{erp}
	secret, err := p.webhooks().RollSecret(t.Context(), almaz, erp.ID)
	if got := p.gave["SetWebhookSecret"]; err != nil || secret == erp.Secret ||
		!slices.Equal(got[0], []any{secret, erp.ID, company}) {
		t.Errorf("%q, %v; kept %v", secret, err, got)
	}
}
