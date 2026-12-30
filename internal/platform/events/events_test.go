package events

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

func TestMatches(t *testing.T) {
	for _, c := range []struct {
		pattern, typ string
		want         bool
	}{
		{"shipment.assigned", "shipment.assigned", true},
		{"shipment.assigned", "shipment.delivered", false},
		{"shipment.*", "shipment.delivered", true},
		{"shipment.*", "shipments.delivered", false},
		{"shipment.*", "shipment", false},
	} {
		if got := Matches(c.pattern, c.typ); got != c.want {
			t.Errorf("Matches(%q, %q) = %v", c.pattern, c.typ, got)
		}
	}
}

// committed is a transaction that always commits.
type committed struct{ pgx.Tx }

func (committed) Commit(context.Context) error   { return nil }
func (committed) Rollback(context.Context) error { return nil }

// Within subscribers run at once, in order, and their errors come back;
// After subscribers wait for the commit.
func TestPublish(t *testing.T) {
	b := New(false, time.Now, logger.Discard())
	var ran []string
	b.Within("shipment.*", func(_ context.Context, _ *database.Tx, e Event) error {
		ran = append(ran, "within "+e.Type)
		return nil
	})
	b.Within("shipment.delivered", func(context.Context, *database.Tx, Event) error { return errors.New("no") })
	b.After("shipment.assigned", func(_ context.Context, e Event) { ran = append(ran, "after "+e.Type) })

	err := database.Run(t.Context(), committed{}, func(ctx context.Context, tx *database.Tx) error {
		if err := b.Publish(ctx, tx, Event{Type: "shipment.assigned"}); err != nil {
			t.Error(err)
		}
		if !slices.Equal(ran, []string{"within shipment.assigned"}) {
			t.Errorf("before the commit: %v", ran)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, []string{"within shipment.assigned", "after shipment.assigned"}) {
		t.Errorf("after the commit: %v", ran)
	}
	if err := b.Publish(t.Context(), &database.Tx{}, Event{Type: "shipment.delivered"}); err == nil {
		t.Error("a subscriber's error was lost")
	}
}

// refusing is a database that takes nothing.
type refusing struct{ database.Conn }

func (refusing) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("the database is down")
}

// TestPublishWithoutTheOutbox: an event that can't be written to the outbox
// fails the change it is about, and its subscribers still hear of it.
func TestPublishWithoutTheOutbox(t *testing.T) {
	for name, payload := range map[string]any{
		"a payload that isn't JSON":  make(chan int),
		"a database that is stopped": map[string]string{"id": "1"},
	} {
		t.Run(name, func(t *testing.T) {
			b := New(true, time.Now, logger.Discard())
			heard := false
			b.Within("shipment.*", func(context.Context, *database.Tx, Event) error {
				heard = true
				return nil
			})
			err := b.Publish(t.Context(), &database.Tx{Conn: refusing{}}, Event{Type: "shipment.booked", Payload: payload})
			if err == nil || !strings.Contains(err.Error(), "shipment.booked") {
				t.Errorf("the change isn't told: %v", err)
			}
			if !heard {
				t.Error("the subscriber didn't hear of it")
			}
		})
	}
}
