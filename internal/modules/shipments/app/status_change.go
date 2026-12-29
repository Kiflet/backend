package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// errCancelled refuses a driver's move of a load that the office cancelled.
var errCancelled = &apperror.Error{
	Kind: apperror.KindConflict, Code: driversync.RefusedCancelled, Message: "The office cancelled this shipment.",
}

// move is a change of a load's status as it is being made.
type move struct {
	change
	was   shipments.Shipment
	asked shipments.StatusChange
	// who decides which statuses may follow the load's, and at is when they
	// made the move.
	who domain.Actor
	at  time.Time
	// late says that it was made before the status that the load has now.
	late bool
}

func (c change) move(was shipments.Shipment, asked shipments.StatusChange) move {
	m := move{change: c, was: was, asked: asked, who: mover(c.by), at: c.now}
	if !asked.At.IsZero() && asked.At.Before(c.now) {
		m.at = asked.At
	}
	m.late = was.StatusChangedAt != nil && m.at.Before(*was.StatusChangedAt)
	return m
}

// mover is who moves a load, to the rules of what may follow what.
func mover(by identity.Actor) domain.Actor {
	switch {
	case !by.IsDriver():
		return domain.ActorDispatcher
	case by.Source == identity.SourceSMS:
		return domain.ActorDriverSMS
	default:
		return domain.ActorDriver
	}
}

// make makes the move, or refuses it; see Moves.Change.
func (m move) make(ctx context.Context) (shipments.Shipment, error) {
	if answered, err := m.answered(ctx); answered || err != nil {
		return m.was, err
	}
	if m.by.IsDriver() && database.OrZero(m.was.DriverID) != m.by.UserID {
		return m.was, notTheirs(m.was)
	}
	if texted, err := m.onlyTexted(ctx); err != nil {
		return m.was, err
	} else if texted {
		return m.afterTexts(ctx)
	}
	err := domain.CheckTransition(m.was.Status, m.asked.Status, m.who)
	switch {
	case errors.Is(err, shipments.ErrSameStatus):
		return m.again(ctx)
	case m.late:
		return m.was, m.overtaken(ctx)
	case m.by.IsDriver() && m.was.Status == domain.StatusCancelled:
		return m.was, errCancelled
	case err != nil:
		return m.was, err
	}
	reason, err := domain.CheckReason(m.asked.Status, m.asked.Reason, m.who)
	if err != nil {
		return m.was, err
	}
	happened := m.happened("status_changed", m.was.Status)
	happened.Reason, happened.By = reason, m.who
	return m.advance(ctx, m.was, happened, nil)
}

// happened is the move as the load's history has it, from a status.
func (m move) happened(what, from string) shipments.Change {
	return shipments.Change{
		Type: what, From: from, To: m.asked.Status, Note: noted(m.asked.Note), Lat: m.asked.Lat, Lng: m.asked.Lng,
		ClientID: m.asked.ClientID, OccurredAt: m.at, DriverID: database.OrZero(m.was.DriverID), Public: true,
	}
}

// answered says whether the driver's app has sent this move before, and never
// received the answer. It gets the same one again, and nothing happens twice.
func (m move) answered(ctx context.Context) (bool, error) {
	if m.asked.ClientID == "" {
		return false, nil
	}
	refused, err := store.New(m.tx).WasClientEventRefused(ctx, store.WasClientEventRefusedParams{
		TenantID: m.company.ID, ShipmentID: m.was.ID, ClientID: m.asked.ClientID,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("whether a move was answered before: %w", err)
	case refused:
		return true, shipments.ErrOvertaken
	default:
		return true, nil
	}
}

// overtaken refuses a move that was made before the status that the load has now,
// usually since the office changed it while the phone was offline. It mustn't undo
// that, whether or not it could follow it.
func (m move) overtaken(ctx context.Context) error {
	err := m.conflict(ctx, "the shipment had already changed to "+domain.StatusLabel(m.was.Status)+".", nil)
	if err != nil {
		return err
	}
	return shipments.ErrOvertaken
}

// conflict keeps a move that isn't applied, and why, in the load's history.
func (m move) conflict(ctx context.Context, why string, details map[string]any) error {
	return m.record(ctx, m.was, shipments.Change{
		Type: "conflict", From: m.was.Status, To: m.asked.Status, ClientID: m.asked.ClientID, OccurredAt: m.at,
		Lat: m.asked.Lat, Lng: m.asked.Lng, Details: details,
		Reason: domain.KnownReason(m.asked.Status, m.asked.Reason),
		Note: strings.TrimSpace(fmt.Sprintf("%s update from %s was not applied: %s",
			domain.StatusLabel(m.asked.Status), m.at.In(m.zone).Format("2 Jan 15:04"), why)),
	})
}

// again takes a move to the status that the load has already. Another cause of a
// delay or of a problem, or another note, is news for the office. Anything else
// was sent twice: shipments.ErrSameStatus.
func (m move) again(ctx context.Context) (shipments.Shipment, error) {
	if m.asked.Status != domain.StatusDelayed && m.asked.Status != domain.StatusIssue {
		return m.was, shipments.ErrSameStatus
	}
	reason, err := domain.CheckReason(m.asked.Status, m.asked.Reason, m.who)
	if err != nil {
		return m.was, domain.ErrUnlistedReason
	}
	happened := m.happened("status_updated", m.was.Status)
	happened.Reason = reason
	told := reason == database.OrZero(m.was.StatusReason) &&
		(happened.Note == "" || happened.Note == database.OrZero(m.was.StatusNote))
	// One from before the load's status, such as a report that waited on a phone
	// while the office gave a cause of its own, isn't news either.
	if told || m.late {
		return m.was, shipments.ErrSameStatus
	}
	news, err := m.recordOnce(ctx, m.was, happened)
	if err != nil {
		return m.was, err
	}
	if !news {
		return m.was, shipments.ErrSameStatus
	}
	return m.explain(ctx, happened)
}

// explain gives the load's status the reason and the note of what happened.
func (m move) explain(ctx context.Context, happened shipments.Change) (shipments.Shipment, error) {
	now, err := store.New(m.tx).SetShipmentStatusDetail(ctx, store.SetShipmentStatusDetailParams{
		ID: m.was.ID, TenantID: m.company.ID,
		StatusReason: database.OrNull(happened.Reason), StatusNote: database.OrNull(happened.Note),
	})
	if err != nil {
		return m.was, fmt.Errorf("why a load is %s: %w", m.was.Status, err)
	}
	return now, nil
}
