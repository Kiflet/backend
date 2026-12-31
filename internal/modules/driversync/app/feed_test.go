package app

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// happen publishes events in one transaction, and commits it.
func (p *played) happen(ctx context.Context, all ...events.Event) error {
	bus := events.New(false, time.Now, slog.New(slog.DiscardHandler))
	NewFeed(p, bus, p.clock)
	return database.Run(ctx, p, func(ctx context.Context, tx *database.Tx) error {
		for _, e := range all {
			if err := bus.Publish(ctx, tx, e); err != nil {
				return err
			}
		}
		if len(p.gave["AddFeedEntries"]) != 0 {
			return errors.New("the feeds were written before the transaction's end")
		}
		return nil
	})
}

// What happens in a transaction is written as it ends, a statement for each driver, in the
// order of their IDs.
func TestFeed(t *testing.T) {
	selam, load, message := uuid.UUID{1}, uuid.UUID{11}, uuid.UUID{12}
	assigned := events.Event{Type: "shipment.assigned", TenantID: company, Payload: shipments.Changed{
		Shipment: shipments.Shipment{ID: load, TenantID: company, Status: "assigned", DriverID: &abebe.UserID},
		Change:   shipments.Change{Type: "assigned", PreviousDriverID: selam},
	}}
	toAll := events.Event{Type: messaging.BroadcastSent, TenantID: company, Payload: messaging.Broadcast{
		ID: message, DriverIDs: []uuid.UUID{abebe.UserID},
	}}
	p := onDuty()
	if err := p.happen(t.Context(), assigned, toAll); err != nil {
		t.Fatal(err)
	}
	if got := p.gave["AddFeedEntries"]; !reflect.DeepEqual(got, [][]any{
		{selam, []string{"shipment"}, company, []uuid.UUID{load}, []string{"remove"}, []string{"reassigned"}},
		{
			abebe.UserID, []string{"shipment", "broadcast"}, company, []uuid.UUID{load, message},
			[]string{"upsert", "upsert"}, []string{"", ""},
		},
	}) {
		t.Errorf("the feeds: %v", got)
	}

	p = onDuty()
	p.fails["AddFeedEntries"] = errDown
	if err := p.happen(t.Context(), assigned); !errors.Is(err, errDown) {
		t.Errorf("a feed that can't be written: %v", err)
	}
}

func TestFeedOfNothing(t *testing.T) {
	p := onDuty()
	if err := p.happen(t.Context(), events.Event{Type: messaging.BroadcastSent, Payload: messaging.Broadcast{}}); err != nil || len(p.ran) != 0 {
		t.Errorf("a message to no one: %v, ran %v", err, p.ran)
	}
	for _, kind := range []string{"shipment.created", messaging.BroadcastSent} {
		if err := onDuty().happen(t.Context(), events.Event{Type: kind, Payload: 7}); err == nil {
			t.Errorf("%s with something else in it went by", kind)
		}
	}
}

func TestDeleteOldEntries(t *testing.T) {
	p := onDuty()
	f := NewFeed(p, events.New(false, time.Now, slog.New(slog.DiscardHandler)), p.clock)
	if n, err := f.DeleteOld(t.Context()); err != nil || n != 3 {
		t.Errorf("deleted %d, %v", n, err)
	}
	if got := p.gave["PruneFeed"]; !reflect.DeepEqual(got, [][]any{{now.Add(-30 * 24 * time.Hour)}}) {
		t.Errorf("before %v", got)
	}
	p.fails["PruneFeed"] = errDown
	if _, err := f.DeleteOld(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("when it can't: %v", err)
	}
}
