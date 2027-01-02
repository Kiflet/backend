package events

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/internal/platform/events/store"
	"github.com/kiflet/backend/pkg/logger"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
)

// TestPublishToTheOutbox: an event is written for RabbitMQ as part of its change.
func TestPublishToTheOutbox(t *testing.T) {
	p, company := databasetest.New(), uuid.New()
	b := New(true, func() time.Time { return now }, logger.Discard())
	err := p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) error {
		return b.Publish(ctx, tx, Event{Type: "shipment.booked", TenantID: company, Payload: map[string]string{"id": "1"}})
	})
	if err != nil || !p.Kept("WriteEvent") {
		t.Fatalf("%v, kept %v", err, p.Committed)
	}
	got := databasetest.Last[store.WriteEventParams](t, p, "WriteEvent")
	want := store.WriteEventParams{
		ID: got.ID, TenantID: &company, Type: "shipment.booked", Payload: json.RawMessage(`{"id":"1"}`), CreatedAt: now,
	}
	if got.ID == uuid.Nil || !reflect.DeepEqual(got, want) {
		t.Errorf("wrote %+v, want %+v", got, want)
	}
}

// waiting has two events in the outbox, one of a company and one of the platform's.
func waiting() (*databasetest.Postgres, []Waiting) {
	p, company := databasetest.New(), uuid.New()
	rows := []store.ClaimEventsRow{
		{
			ID: uuid.New(), TenantID: &company, Type: "shipment.booked", Version: 1, Exchange: "kiflet.events",
			RoutingKey: "shipment.booked", Payload: []byte(`{}`), TraceID: new("00-1"), CreatedAt: now, Attempts: 3,
		},
		{ID: uuid.New(), Type: "plan.changed", Version: 1, Exchange: "kiflet.events", CreatedAt: now},
	}
	p.Finds["ClaimEvents"] = []any{rows[0], rows[1]}
	return p, []Waiting{
		{
			ID: rows[0].ID, TenantID: &company, Type: "shipment.booked", Version: 1, Exchange: "kiflet.events",
			RoutingKey: "shipment.booked", Payload: []byte(`{}`), TraceID: "00-1", At: now,
		},
		{ID: rows[1].ID, Type: "plan.changed", Version: 1, Exchange: "kiflet.events", At: now},
	}
}

func TestSend(t *testing.T) {
	p, want := waiting()
	var got []Waiting
	n, err := NewOutbox(p).Send(t.Context(), 500, func(_ context.Context, events []Waiting) error {
		if p.Did("MarkEventsSent") {
			t.Error("marked sent before they were")
		}
		got = events
		return nil
	})
	if err != nil || n != 2 || !p.Kept("MarkEventsSent") {
		t.Fatalf("sent %d, %v, kept %v", n, err, p.Committed)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("published %+v, want %+v", got, want)
	}
	if ids := databasetest.Last[[]uuid.UUID](t, p, "MarkEventsSent"); !slices.Equal(ids, []uuid.UUID{want[0].ID, want[1].ID}) {
		t.Errorf("marked %v", ids)
	}
	if most := databasetest.Last[int32](t, p, "ClaimEvents"); most != 500 {
		t.Errorf("claimed at most %d", most)
	}
}

// TestSendRefused: events that RabbitMQ doesn't take stay, for later, with the reason.
func TestSendRefused(t *testing.T) {
	p, want := waiting()
	n, err := NewOutbox(p).Send(t.Context(), 500, func(context.Context, []Waiting) error { return errDown })
	if n != 0 || !errors.Is(err, errDown) || p.Did("MarkEventsSent") || !p.Kept("MarkEventsFailed") {
		t.Fatalf("sent %d, %v, ran %v, kept %v", n, err, p.Ran, p.Committed)
	}
	failed := databasetest.Last[store.MarkEventsFailedParams](t, p, "MarkEventsFailed")
	if failed.DelaySeconds != 8 || *failed.LastError != errDown.Error() || len(failed.Ids) != len(want) {
		t.Errorf("marked %+v", failed)
	}
}

func TestSendNothing(t *testing.T) {
	n, err := NewOutbox(databasetest.New()).Send(t.Context(), 500, func(context.Context, []Waiting) error {
		t.Error("published nothing")
		return nil
	})
	if n != 0 || err != nil {
		t.Errorf("sent %d, %v", n, err)
	}
}

func TestPause(t *testing.T) {
	for attempts, want := range map[int32]time.Duration{
		0: time.Second, 1: 2 * time.Second, 5: 32 * time.Second, 6: time.Minute, 60: time.Minute,
	} {
		if got := pause(attempts); got != want {
			t.Errorf("after %d attempts: %v, want %v", attempts, got, want)
		}
	}
}

func TestLag(t *testing.T) {
	p := databasetest.New()
	p.Finds["CountWaitingEvents"] = []any{store.CountWaitingEventsRow{Waiting: 3, OldestSeconds: 1.5}}
	if n, oldest, err := NewOutbox(p).Lag(t.Context()); n != 3 || oldest != 1500*time.Millisecond || err != nil {
		t.Errorf("%d for %v, %v", n, oldest, err)
	}
}

// TestDelete: each is asked to forget what is older than it was told.
func TestDelete(t *testing.T) {
	p := databasetest.New()
	o := NewOutbox(p)
	if err := errors.Join(o.DeleteSent(t.Context(), now), o.DeleteHandled(t.Context(), now.Add(-time.Hour))); err != nil {
		t.Fatal(err)
	}
	if at := databasetest.Last[time.Time](t, p, "DeleteSentEvents"); !at.Equal(now) {
		t.Errorf("the sent, before %v", at)
	}
	if at := databasetest.Last[time.Time](t, p, "DeleteHandledMessages"); !at.Equal(now.Add(-time.Hour)) {
		t.Errorf("the handled, before %v", at)
	}
}

// TestOutboxWithoutADatabase: what goes wrong is told, and nothing counts as sent.
func TestOutboxWithoutADatabase(t *testing.T) {
	send := func(o *Outbox) error {
		n, err := o.Send(t.Context(), 500, func(context.Context, []Waiting) error { return nil })
		if n != 0 {
			t.Errorf("sent %d", n)
		}
		return err
	}
	for query, do := range map[string]func(o *Outbox) error{
		"ClaimEvents": send, "MarkEventsSent": send, databasetest.End: send,
		"CountWaitingEvents":    func(o *Outbox) error { _, _, err := o.Lag(t.Context()); return err },
		"DeleteSentEvents":      func(o *Outbox) error { return o.DeleteSent(t.Context(), now) },
		"DeleteHandledMessages": func(o *Outbox) error { return o.DeleteHandled(t.Context(), now) },
	} {
		t.Run(query, func(t *testing.T) {
			p, _ := waiting()
			p.Fails[query] = errDown
			if err := do(NewOutbox(p)); !errors.Is(err, errDown) {
				t.Errorf("told %v", err)
			}
		})
	}
}
