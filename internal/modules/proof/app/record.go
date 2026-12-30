package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// became is what a delivery that a driver recorded has become.
type became struct {
	// state is domain.Accepted, Held or Dismissed.
	state       string
	heldBecause string
	// before says that it was kept already, so that this one wasn't.
	before bool
}

// answer is what its driver is told: nothing against one that was accepted. One that
// is held is kept, for the office to review, with nothing more to send.
func (b became) answer() error {
	if b.state == domain.Accepted {
		return nil
	}
	return &apperror.Error{
		Kind: apperror.KindConflict, Code: driversync.RefusedHeld,
		Message: domain.WhyHeld(text.Driver, b.heldBecause),
	}
}

// Record keeps a delivery that a driver recorded, and completes its load (FR-020 to
// FR-023).
//
// One that arrives after the office changed the load, which it cancelled, gave to
// another driver or completed with another proof, isn't lost: it is held for the
// office to accept or dismiss, and the driver is told so with a conflict. One that
// was sent before changes nothing. The pictures that came inside a delivery are kept
// with it, and deleted when it isn't.
func (p *Proofs) Record(ctx context.Context, by identity.Actor, said domain.Recorded) error {
	// Whatever will be refused is refused before any picture is stored.
	said, err := said.Tidy(p.now())
	if err != nil {
		return err
	}
	earlier, err := sentBefore(ctx, p.db, by, said.ClientID)
	if err != nil {
		return err
	}
	if earlier != nil {
		return earlier.answer()
	}
	if err := p.checkTheirs(ctx, by, said.Load); err != nil {
		return err
	}
	pictures, err := p.pictures(ctx, by, said)
	if err != nil {
		return err
	}
	var now became
	err = p.change(ctx, by, said.Load, func(ctx context.Context, c change) error {
		now, err = c.keep(ctx, said, pictures)
		return err
	})
	if err != nil || now.before {
		p.forget(ctx, pictures)
	}
	if err != nil {
		return err
	}
	return now.answer()
}

// sentBefore is what a delivery became that the driver's app has sent before, by the
// app's ID for it; nil for a new one.
func sentBefore(ctx context.Context, conn database.Conn, by identity.Actor, clientID string) (*became, error) {
	if clientID == "" {
		return nil, nil //nolint:nilnil // an app that gives no ID may have sent it
	}
	row, err := store.New(conn).GetProofByClientID(ctx, store.GetProofByClientIDParams{
		TenantID: by.TenantID, DriverID: by.UserID, ClientID: clientID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // it is new
	}
	if err != nil {
		return nil, fmt.Errorf("look for a delivery sent before: %w", err)
	}
	return &became{state: row.Status, heldBecause: database.OrZero(row.HeldReason), before: true}, nil
}

// errNotTheirs is a delivery of a load that was never the driver's.
var errNotTheirs = &apperror.Error{
	Kind: apperror.KindForbidden, Code: driversync.RefusedNotFound,
	Message: "This shipment is not assigned to you.",
}

// checkTheirs refuses a driver whose load it isn't and never was. One whose it was
// may have delivered it before they heard that it had been handed over.
func (p *Proofs) checkTheirs(ctx context.Context, by identity.Actor, load uuid.UUID) error {
	sh, err := p.loads.Get(ctx, p.db, by.TenantID, load)
	if err != nil {
		return err
	}
	if database.OrZero(sh.DriverID) == by.UserID {
		return nil
	}
	had, err := p.loads.WasAssignedTo(ctx, p.db, shipments.AssignedQuery{
		TenantID: by.TenantID, ShipmentID: load, DriverID: &by.UserID,
	})
	if err != nil {
		return fmt.Errorf("whether a load was ever a driver's: %w", err)
	}
	if !had {
		return errNotTheirs
	}
	return nil
}

// keep keeps a delivery of the load, and completes the load with it unless the
// office has to review it first.
func (c change) keep(ctx context.Context, said domain.Recorded, pictures []picture) (became, error) {
	// Again, now that the load is held: the app may have sent it twice at once.
	earlier, err := sentBefore(ctx, c.tx, c.by, said.ClientID)
	if err != nil {
		return became{}, err
	}
	if earlier != nil {
		return *earlier, nil
	}
	provedBy, err := c.provedBy(ctx)
	if err != nil {
		return became{}, err
	}
	if provedBy != nil && *provedBy == c.by.UserID && said.ClientID == "" {
		// Sent again by an app that gives no IDs.
		return became{state: domain.Accepted, before: true}, nil
	}
	now := became{state: domain.Accepted}
	now.heldBecause = domain.Load{
		Cancelled: c.load.Status == shipments.StatusCancelled, Driver: c.load.DriverID, Proved: provedBy != nil,
	}.HoldFor(c.by.UserID)
	if now.heldBecause != "" {
		now.state = domain.Held
	}
	where := domain.Compare(
		domain.PlaceOf(said.Lat, said.Lng), domain.PlaceOf(c.load.DestinationLat, c.load.DestinationLng),
		c.load.DestinationPrecise,
	)
	id, err := c.write(ctx, said, now, where, pictures)
	if err != nil {
		return became{}, err
	}
	return now, c.tell(ctx, id, said, now, where, len(pictures)-1)
}

// provedBy is who recorded the proof that completed the load; nil for a load
// without one.
func (c change) provedBy(ctx context.Context) (*uuid.UUID, error) {
	driver, err := store.New(c.tx).GetAcceptedDriver(ctx, store.GetAcceptedDriverParams{
		TenantID: c.by.TenantID, ShipmentID: c.load.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no proof completed it
	}
	if err != nil {
		return nil, fmt.Errorf("the proof that completed a load: %w", err)
	}
	return &driver, nil
}

// write writes a delivery and its pictures down.
func (c change) write(
	ctx context.Context, said domain.Recorded, now became, where domain.Where, pictures []picture,
) (uuid.UUID, error) {
	keys := make([]string, len(pictures))
	for i, pic := range pictures {
		keys[i] = pic.key
	}
	q := store.New(c.tx)
	row := store.CreateProofParams{
		TenantID: c.by.TenantID, ShipmentID: c.load.ID, DriverID: c.by.UserID,
		RecipientName: said.ReceivedBy, RecipientPhone: database.OrNull(said.ReceivedByPhone),
		SignatureUrl: &keys[0], PhotoUrls: keys[1:],
		DeliveryAddress: &c.load.DestinationAddress, Latitude: said.Lat, Longitude: said.Lng,
		DeliveryNotes: database.OrNull(said.Notes), LocationVerified: &where.Verified,
		LocationReason: database.OrNull(said.AwayBecause),
		RecordedAt:     said.At, ClientID: database.OrNull(said.ClientID),
		Status: now.state, HeldReason: database.OrNull(now.heldBecause),
	}
	if where.Distance != nil {
		row.LocationMismatchMeters = new(float64(int(*where.Distance)))
	}
	id, err := q.CreateProof(ctx, row)
	if err != nil {
		return uuid.Nil, fmt.Errorf("keep a proof of delivery: %w", err)
	}
	for i, pic := range pictures {
		kept := store.AddPictureParams{
			TenantID: c.by.TenantID, PodID: id, Kind: pic.kind, Position: int16(i), // at most domain.MaxPhotos
			StorageKey: pic.key, ContentType: pic.contentType, SizeBytes: &pic.size, Md5: &pic.md5,
			TakenAt: pic.takenAt,
		}
		if pic.at != nil {
			kept.Latitude, kept.Longitude = &pic.at.Lat, &pic.at.Lng
		}
		if err := q.AddPicture(ctx, kept); err != nil {
			return uuid.Nil, fmt.Errorf("keep a %s of a delivery: %w", pic.kind, err)
		}
	}
	return id, nil
}

// tell puts a delivery in the load's history, and completes the load with one that
// isn't held.
func (c change) tell(
	ctx context.Context, id uuid.UUID, said domain.Recorded, now became, where domain.Where, photos int,
) error {
	distance := database.OrZero(where.Distance)
	happened := shipments.Change{
		Type: "pod_recorded", Lat: said.Lat, Lng: said.Lng, OccurredAt: said.At,
		Note: "Received by " + said.ReceivedBy,
		Details: map[string]any{
			"recipient": said.ReceivedBy, "photos": photos,
			"location_verified": where.Verified, "distance_m": int(distance), "has_fix": where.Known,
		},
	}
	if now.state == domain.Held {
		happened.Type, happened.DriverID = "pod_held", c.by.UserID
		happened.Details["pod_id"], happened.Details["reason"] = id.String(), now.heldBecause
		return c.record(ctx, c.load, happened)
	}
	happened.POD = &shipments.PODCheck{
		Driver: c.by.UserID, HaveFix: where.Known, Verified: where.Verified,
		Distance: distance, Reason: said.AwayBecause,
	}
	if err := c.record(ctx, c.load, happened); err != nil {
		return err
	}
	// The office may have confirmed it first, by phone or from the driver's text:
	// this is the proof that it lacked.
	_, err := c.deliver(ctx, c.load, shipments.Delivery{
		ReceivedBy: said.ReceivedBy, At: said.At, Lat: said.Lat, Lng: said.Lng,
	})
	return err
}
