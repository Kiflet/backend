package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// delivery is what the bus carries when a load of the company's is delivered.
var delivery = events.Event{Type: "shipment.status_changed", Payload: shipments.Changed{
	Shipment: shipments.Shipment{ID: uuid.New(), TenantID: company, TrackingNumber: "KF-1", Status: "delivered"},
	Actor:    almaz, Change: shipments.Change{Type: "status_changed", From: "arrived", To: "delivered"}, OccurredAt: now,
}}

func (p *played) follow(t *testing.T, e events.Event) error {
	w := p.webhooks()
	return database.Run(t.Context(), p, func(ctx context.Context, tx *database.Tx) error { return w.Follow(ctx, tx, e) })
}

func TestFollow(t *testing.T) {
	p := newPlayed()
	first, second, third := uuid.New(), uuid.New(), uuid.New()
	p.batches["QueueMessages"] = [][]any{{first, second}, {third}}
	if err := p.follow(t, delivery); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.given, []uuid.UUID{first, second, third}) {
		t.Errorf("handed over %v", p.given)
	}
	load := delivery.Payload.(shipments.Changed).Shipment.ID
	kinds, ids := []string{}, map[any]bool{}
	for _, given := range p.gave["QueueMessages"] {
		kind, _ := given[1].(string)
		kinds, ids[given[0]] = append(kinds, kind), true
		if given[2] != load || given[4] != company {
			t.Errorf("queued with %v", given)
		}
		var body struct {
			Type string
			Data struct{ Shipment, Event map[string]any }
		}
		raw, _ := given[3].([]byte)
		if err := json.Unmarshal(raw, &body); err != nil || body.Type != kind ||
			body.Data.Shipment["tracking_number"] != "KF-1" || body.Data.Event["actor"] != "Almaz" {
			t.Errorf("says %s, %v", raw, err)
		}
	}
	if !slices.Equal(kinds, []string{domain.StatusChanged, domain.Delivered}) || len(ids) != 2 {
		t.Errorf("told of %v, under %d IDs", kinds, len(ids))
	}
}

func TestFollowNothing(t *testing.T) {
	p := newPlayed()
	if err := p.follow(t, delivery); err != nil || p.given != nil {
		t.Errorf("to a company without webhooks: %v, %v", p.given, err)
	}
	p = newPlayed()
	noted := events.Event{Type: "shipment.note", Payload: shipments.Changed{Change: shipments.Change{Type: "note"}}}
	if err := p.follow(t, noted); err != nil || len(p.gave) > 0 {
		t.Errorf("of a note: %v, %v", p.gave, err)
	}
	if err := p.follow(t, events.Event{Type: "shipment.note", Payload: "a note"}); err == nil {
		t.Error("what isn't a load's change is passed over")
	}
	// The change can't be committed after a query of its transaction failed: the reason
	// that is given is this one.
	p = newPlayed()
	p.fails["QueueMessages"] = errDown
	if err := p.follow(t, delivery); !errors.Is(err, errDown) || p.committed || p.given != nil {
		t.Errorf("when it can't be queued: %v", err)
	}
	broken := delivery.Payload.(shipments.Changed)
	broken.Change.Lat = new(math.NaN())
	if err := newPlayed().follow(t, events.Event{Type: delivery.Type, Payload: broken}); err == nil {
		t.Error("what can't be written is passed over")
	}
}

func TestMessages(t *testing.T) {
	load, number := uuid.New(), "KF-1"
	about := store.ListMessagesRow{
		ID: uuid.New(), EventID: uuid.New(), EventType: domain.Delivered, ShipmentID: &load, TrackingNumber: &number,
		Payload: []byte(`{}`), Status: "queued", Attempts: 2, NextAttemptAt: now, ResponseStatus: new(int32(503)),
		ResponseBody: new("busy"), LastError: new("The receiver answered 503 Service Unavailable."), DurationMs: new(int32(12)),
		CreatedAt: now,
	}
	test := store.ListMessagesRow{ID: uuid.New(), EventType: domain.Test, Status: "delivered", Attempts: 1, NextAttemptAt: now, CreatedAt: now}
	p := newPlayed()
	p.finds["GetWebhook"], p.finds["ListMessages"] = []any{erp}, []any{about, test, test}
	got, err := p.webhooks().Messages(t.Context(), company, erp.ID, 3, 2)
	want := MessagesPage{More: true, Messages: []domain.Message{
		{
			ID: about.ID, EventID: about.EventID, Event: domain.Delivered, State: domain.Retrying, At: now,
			Load: &domain.Load{ID: load, TrackingNumber: "KF-1"}, Payload: []byte(`{}`), Attempts: 2, NextAttemptAt: &now,
			Status: new(int32(503)), Response: new("busy"), TookMs: new(int32(12)), Error: about.LastError,
		},
		{ID: test.ID, Event: domain.Test, State: domain.Sent, At: now, Attempts: 1},
	}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	if given := p.gave["ListMessages"]; !reflect.DeepEqual(given, [][]any{{erp.ID, company, int32(4), int32(3)}}) {
		t.Errorf("asked for %v", given)
	}
	p.finds["ListMessages"] = []any{about, test}
	if got, err := p.webhooks().Messages(t.Context(), company, erp.ID, 1, 2); err != nil || got.More || len(got.Messages) != 2 {
		t.Errorf("the last page: %+v, %v", got, err)
	}
	p.fails["ListMessages"] = errDown
	if _, err := p.webhooks().Messages(t.Context(), company, erp.ID, 1, 2); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
	if _, err := newPlayed().webhooks().Messages(t.Context(), company, erp.ID, 1, 2); !errors.Is(err, domain.ErrNoWebhook) {
		t.Errorf("of a webhook that there isn't: %v", err)
	}
}

func TestSendTest(t *testing.T) {
	message := uuid.New()
	p := newPlayed()
	p.finds["GetWebhook"], p.finds["QueueMessageTo"] = []any{erp}, []any{message}
	if err := p.webhooks().SendTest(t.Context(), almaz, erp.ID); err != nil || !slices.Equal(p.given, []uuid.UUID{message}) {
		t.Fatalf("handed over %v, %v", p.given, err)
	}
	given := p.gave["QueueMessageTo"][0]
	const body = `{"data":{"message":"A test from Kiflet, sent from the webhook's page by Almaz."},` +
		`"timestamp":"2026-12-30T09:00:00Z","type":"test"}`
	if raw, _ := given[4].([]byte); given[0] != company || given[1] != erp.ID || given[3] != domain.Test || string(raw) != body {
		t.Errorf("queued with %v: %s", given, raw)
	}

	if err := p.webhooks().SendTest(t.Context(), hana, erp.ID); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("by a dispatcher: %v", err)
	}
	p.given, p.fails["QueueMessageTo"] = nil, errDown
	if err := p.webhooks().SendTest(t.Context(), almaz, erp.ID); !errors.Is(err, errDown) || p.given != nil {
		t.Errorf("when it can't be queued: %v", err)
	}
	if err := newPlayed().webhooks().SendTest(t.Context(), almaz, erp.ID); !errors.Is(err, domain.ErrNoWebhook) {
		t.Errorf("to a webhook that there isn't: %v", err)
	}
}

func TestSendAgain(t *testing.T) {
	message := uuid.New()
	p := newPlayed()
	p.finds["SendMessageAgain"] = []any{message}
	err := p.webhooks().SendAgain(t.Context(), almaz, erp.ID, message)
	if err != nil || !slices.Equal(p.given, []uuid.UUID{message}) ||
		!reflect.DeepEqual(p.gave["SendMessageAgain"], [][]any{{message, company, erp.ID}}) {
		t.Errorf("handed over %v, %v; asked %v", p.given, err, p.gave)
	}
	if err := p.webhooks().SendAgain(t.Context(), hana, erp.ID, message); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("by a dispatcher: %v", err)
	}
	p = newPlayed()
	if err := p.webhooks().SendAgain(t.Context(), almaz, erp.ID, message); !errors.Is(err, domain.ErrNoMessage) || p.given != nil {
		t.Errorf("one that isn't over: %v", err)
	}
}
