package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/database"
)

// A driver without data texts how a load gets on (FR-024), and their app sends
// the same moves once it is back online. A text is dated by when it arrived, which
// says nothing of when the driver made the move it tells of, so on its own it
// would make every move that is still on the phone out of date.

// onlyTexted says whether the load has changed since a move of the driver's app by
// their own texts, and by nothing else.
func (m move) onlyTexted(ctx context.Context) (bool, error) {
	if !m.late || m.who != domain.ActorDriver || !domain.IsOnRoad(m.asked.Status) {
		return false, nil
	}
	texted, err := store.New(m.tx).OnlyTextedSince(ctx, store.OnlyTextedSinceParams{
		TenantID: m.company.ID, ShipmentID: m.was.ID, DriverID: m.by.UserID, Since: m.at,
	})
	if err != nil {
		return false, fmt.Errorf("whether a load was moved by text: %w", err)
	}
	return texted, nil
}

// afterTexts takes a move that the driver's app brings after their texts. One
// that they texted too is the same move, and dates it: those made after it follow
// as usual. One that they didn't text is older than their latest word, which
// stands. The history keeps it, and it isn't refused, since nobody decided against
// it.
func (m move) afterTexts(ctx context.Context) (shipments.Shipment, error) {
	told, err := store.New(m.tx).GetTextOfMove(ctx, store.GetTextOfMoveParams{
		TenantID: m.company.ID, ShipmentID: m.was.ID, DriverID: m.by.UserID, Status: m.asked.Status, MadeAt: m.at,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		why := fmt.Sprintf("the driver had since reported %s by SMS. %s",
			domain.StatusLabel(m.was.Status), noted(m.asked.Note))
		return m.was, m.conflict(ctx, why, map[string]any{"overtaken": true})
	}
	if err != nil {
		return m.was, fmt.Errorf("the text that told of a move: %w", err)
	}
	return m.date(ctx, told)
}

// date gives a move that the driver texted the time that their app says it was
// made, and the reason and the note, which a text doesn't have.
func (m move) date(ctx context.Context, told shipments.Event) (shipments.Shipment, error) {
	last := m.was.Status == m.asked.Status && told.OccurredAt.Equal(database.OrZero(m.was.StatusChangedAt))
	now, err := store.New(m.tx).SetShipmentMoveTime(ctx, store.SetShipmentMoveTimeParams{
		ID: m.was.ID, TenantID: m.company.ID, Status: m.asked.Status, MadeAt: &m.at, IsLast: last,
	})
	if err != nil {
		return m.was, fmt.Errorf("when a load was made %s: %w", m.asked.Status, err)
	}
	if m.asked.Status == domain.StatusInTransit && m.was.PickedUpAt != nil && m.at.Before(*m.was.PickedUpAt) {
		if now, err = m.expect(ctx, now, m.at); err != nil {
			return m.was, err
		}
	}
	happened := m.happened("status_updated", m.asked.Status)
	happened.Reason = domain.KnownReason(m.asked.Status, m.asked.Reason)
	if happened.Reason == "" {
		happened.Reason = database.OrZero(told.Reason)
	}
	if happened.Note == "" {
		happened.Note = database.OrZero(told.Note)
	}
	news := last && m.explains(happened, told)
	if news {
		if now, err = m.explain(ctx, happened); err != nil {
			return m.was, err
		}
	}
	happened.Details, happened.Dated = map[string]any{"dates": told.ID.String()}, !news
	return now, m.record(ctx, now, happened)
}

// explains says whether the app tells more of a delay or a problem than the text
// did. It is no news once the driver has reported another.
func (m move) explains(happened shipments.Change, told shipments.Event) bool {
	same := func(reason, note *string) bool {
		return database.OrZero(reason) == database.OrZero(told.Reason) &&
			database.OrZero(note) == database.OrZero(told.Note)
	}
	return domain.ReasonsFor(m.asked.Status) != nil && !same(&happened.Reason, &happened.Note) &&
		same(m.was.StatusReason, m.was.StatusNote)
}
