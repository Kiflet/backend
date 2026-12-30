package service

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// losing is a database that is lost with the first thing it is asked.
type losing struct {
	pgx.Tx
	Proofs
	asked []string
}

var errLost = errors.New("the connection was lost")

func (l *losing) Rollback(context.Context) error { return nil }

func (l *losing) Exec(_ context.Context, sql string, _ ...any) (pgconn.CommandTag, error) {
	name, _, _ := strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	l.asked = append(l.asked, name)
	return pgconn.CommandTag{}, errLost
}

func (l *losing) CountHeld(context.Context, database.Conn, uuid.UUID, uuid.UUID) (int, error) {
	l.asked = append(l.asked, "CountHeld")
	return 0, errLost
}

// A change whose alerts can't be closed fails with the reason, not at its commit with
// one of Postgres's own, and asks nothing more of a transaction that is lost.
func TestAlertsThatCannotBeClosed(t *testing.T) {
	for name, c := range map[string]struct {
		change shipments.Change
		asked  string
	}{
		"on the road again": {shipments.Change{Type: "status_changed", To: model.StatusInTransit}, "AcknowledgeShipmentAlerts"},
		"a new problem":     {shipments.Change{Type: "status_changed", To: model.StatusIssue}, "AcknowledgeShipmentAlerts"},
		"delivered":         {shipments.Change{Type: "status_changed", To: model.StatusDelivered}, "AcknowledgeShipmentAlerts"},
		"a delivery accepted": {
			shipments.Change{Type: "pod_accepted"}, "CountHeld",
		},
	} {
		db := &losing{}
		core := &core{proofs: db, log: slog.New(slog.DiscardHandler)}
		err := database.Run(t.Context(), db, func(ctx context.Context, tx *database.Tx) error {
			return core.alertsFor(ctx, tx, events.Event{Payload: shipments.Changed{Change: c.change}})
		})
		if !errors.Is(err, errLost) || !slices.Equal(db.asked, []string{c.asked}) {
			t.Errorf("%s: %v, after asking for %v", name, err, db.asked)
		}
	}
}
