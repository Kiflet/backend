package app

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// noteLength is how much of a note a load keeps.
const noteLength = 1000

// Moves are how a load gets on: the statuses that its driver and the office
// give it, its delivery, and its end without one (FR-008, FR-017, FR-018).
type Moves struct{ changes }

// MovesDeps are what Moves needs of the rest of the app.
type MovesDeps struct {
	DB        db
	Loads     Service
	Companies companies
	Now       func() time.Time
	// Zone is where the companies are.
	Zone *time.Location
}

// NewMoves makes Moves.
func NewMoves(d MovesDeps) *Moves {
	return &Moves{changes{db: d.DB, loads: d.Loads, companies: d.Companies, now: d.Now, zone: d.Zone}}
}

// Change gives a load the status that its driver or the office says it has.
//
// It returns shipments.ErrSameStatus, with the load, when that is its status
// already, which whoever asked may take as done. It returns
// shipments.ErrOvertaken for a driver's move from before the status that the
// load has now: the history keeps that one, and it isn't applied.
func (m *Moves) Change(
	ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, asked shipments.StatusChange,
) (shipments.Shipment, error) {
	var now shipments.Shipment
	var overtaken error
	err := m.inTx(ctx, by, func(ctx context.Context, c change) error {
		was, err := c.hold(ctx, id, expected)
		if err != nil {
			return err
		}
		now, err = c.move(was, asked).make(ctx)
		if errors.Is(err, shipments.ErrOvertaken) {
			overtaken = err
			return nil // so that the history keeps it
		}
		return err
	})
	if err != nil {
		return now, err
	}
	return now, overtaken
}

// Delivery is what a proof of delivery says of a load.
type Delivery struct {
	ReceivedBy string
	// At is when the driver recorded it.
	At       time.Time
	Lat, Lng *float64
	// Reviewed says that the office accepts the proof now, after it was held;
	// Note is then what the history says of that.
	Reviewed bool
	Note     string
}

// Deliver completes a load that the caller holds, in the transaction that keeps
// its proof of delivery. A signature is stronger evidence than anything recorded
// since, so it counts however old it is. It returns shipments.ErrSameStatus for a
// load that is delivered already.
func (m *Moves) Deliver(
	ctx context.Context, tx *database.Tx, by identity.Actor, was shipments.Shipment, d Delivery,
) (shipments.Shipment, error) {
	c, err := m.within(ctx, tx, by)
	if err != nil {
		return was, err
	}
	happened := shipments.Change{
		To: domain.StatusDelivered, By: domain.ActorPOD, OccurredAt: d.At, Lat: d.Lat, Lng: d.Lng,
		Note: d.Note, Recipient: d.ReceivedBy,
	}
	var proved *time.Time
	if d.Reviewed {
		happened.By, happened.OccurredAt, proved = domain.ActorReview, c.now, &d.At
	}
	if err := domain.CheckTransition(was.Status, happened.To, happened.By); err != nil {
		return was, err
	}
	return c.advance(ctx, was, happened, proved)
}

// Cancel ends a load without a delivery. Its customer is told, and its driver if
// it has one.
func (m *Moves) Cancel(
	ctx context.Context, by identity.Actor, id uuid.UUID, expected versions.Expected, reason, note string,
) (shipments.Shipment, error) {
	reason = strings.TrimSpace(reason)
	if err := domain.CheckCancelReason(reason); err != nil {
		return shipments.Shipment{}, err
	}
	var now shipments.Shipment
	err := m.inTx(ctx, by, func(ctx context.Context, c change) error {
		was, err := c.hold(ctx, id, expected)
		if err != nil {
			return err
		}
		if err := domain.CheckCancel(was.Status, reason); err != nil {
			return err
		}
		now, err = c.advance(ctx, was, shipments.Change{
			To: domain.StatusCancelled, By: domain.ActorDispatcher, OccurredAt: c.now,
			Reason: reason, Note: noted(note), VisibleToDriver: was.DriverID != nil,
		}, nil)
		return err
	})
	return now, err
}

// advance gives a load the status that happened.To is, and records it. proved is
// when a delivery was, for a proof that the office accepts later.
func (c change) advance(
	ctx context.Context, was shipments.Shipment, happened shipments.Change, proved *time.Time,
) (shipments.Shipment, error) {
	q := store.New(c.tx)
	now, err := q.SetShipmentStatus(ctx, store.SetShipmentStatusParams{
		ID: was.ID, TenantID: c.company.ID, Status: happened.To, StatusReason: database.OrNull(happened.Reason),
		StatusNote: database.OrNull(happened.Note), ChangedAt: &happened.OccurredAt, DeliveredAt: proved,
	})
	if err != nil {
		return was, fmt.Errorf("make a load %s: %w", happened.To, err)
	}
	happened.FirstDeparture = happened.To == domain.StatusInTransit && was.PickedUpAt == nil
	if happened.FirstDeparture {
		if now, err = c.expect(ctx, now, happened.OccurredAt); err != nil {
			return was, err
		}
	}
	// The receiver's text links to the page where they confirm the delivery.
	if happened.To == domain.StatusDelivered && now.ConfirmToken == nil {
		now.ConfirmToken = new(confirmToken())
		err := q.SetShipmentConfirmToken(ctx, store.SetShipmentConfirmTokenParams{
			ID: now.ID, TenantID: c.company.ID, ConfirmToken: now.ConfirmToken,
		})
		if err != nil {
			return was, fmt.Errorf("the link to confirm a delivery: %w", err)
		}
	}
	happened.Type, happened.From, happened.Public = "status_changed", was.Status, true
	happened.DriverID = database.OrZero(now.DriverID)
	return now, c.record(ctx, now, happened)
}

// expect works out when a load that left at a time arrives, unless the office
// has said when.
func (c change) expect(ctx context.Context, sh shipments.Shipment, left time.Time) (shipments.Shipment, error) {
	if sh.EtaManual || sh.OriginLat == nil || sh.DestinationLat == nil {
		return sh, nil
	}
	due, err := c.loads.Arrival(ctx, c.tx, c.company.ID, Trip{
		From: domain.Location{Town: database.OrZero(sh.OriginCity), Lat: *sh.OriginLat, Lng: *sh.OriginLng},
		To: domain.Location{
			Town: database.OrZero(sh.DestinationCity), Lat: *sh.DestinationLat, Lng: *sh.DestinationLng,
		},
		Leaves: left,
	})
	if err != nil {
		return sh, err
	}
	// The load as it is after this, since its version goes up again.
	now, err := store.New(c.tx).SetShipmentETA(ctx, store.SetShipmentETAParams{
		ID: sh.ID, TenantID: c.company.ID, EstimatedDelivery: &due,
	})
	if err != nil {
		return sh, fmt.Errorf("when a load is expected: %w", err)
	}
	return shipments.Shipment(now), nil
}

// confirmToken names a load in the link that its receiver confirms it with, and
// can't be guessed.
func confirmToken() string {
	token := make([]byte, 18)
	rand.Read(token)
	return base64.RawURLEncoding.EncodeToString(token)
}

// noted is a note as a load keeps it.
func noted(note string) string { return strings.TrimSpace(text.Cut(note, noteLength)) }

// notTheirs refuses what a driver says of a load that isn't theirs: it is
// another driver's now, or no one's.
func notTheirs(sh shipments.Shipment) error {
	code := driversync.RefusedNotFound
	if sh.DriverID != nil {
		code = driversync.RefusedReassigned
	}
	return &apperror.Error{Kind: apperror.KindForbidden, Code: code, Message: "This shipment is not assigned to you."}
}
