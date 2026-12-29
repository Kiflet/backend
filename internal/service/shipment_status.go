package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// StatusChange is a request to move a shipment along its lifecycle.
type StatusChange struct {
	Status string
	Reason string
	Note   string
	Lat    *float64
	Lng    *float64
	// OccurredAt is when it happened, for updates recorded offline. Zero
	// means now.
	OccurredAt time.Time
	// By decides which transitions are allowed.
	By model.Actor
	// ClientID is the device's identifier for the update, making replays
	// harmless.
	ClientID string

	recipient string // set when the change is the result of a POD
	// deliveredAt is when the proof was recorded, for a delivery the office
	// accepts later.
	deliveredAt time.Time
}

// ChangeStatus applies a status change.
//
// It returns model.ErrSameStatus when the shipment is already in that status,
// which callers treat as success, and ErrStaleUpdate when the update was
// recorded before the shipment's current state was set: the update is kept
// in the timeline as a conflict but not applied. A driver's own text doesn't
// make what their phone recorded before it out of date (applyTexted).
func (s *ShipmentService) ChangeStatus(ctx context.Context, a Actor, id uuid.UUID, ch StatusChange) (shipments.Shipment, error) {
	var out shipments.Shipment
	var result error
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.lock(ctx, q, a.TenantID, id)
		if err != nil {
			return err
		}
		out, result = s.applyStatus(ctx, q, tx, a, cur, ch)
		if errors.Is(result, ErrStaleUpdate) {
			return nil // commit the conflict record
		}
		return result
	})
	if err != nil {
		return out, err
	}
	return out, result
}

// applyStatus is the single place a shipment's status changes, on a row the
// caller has locked.
func (s *ShipmentService) applyStatus(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, cur shipments.Shipment, ch StatusChange) (shipments.Shipment, error) {
	// A change the device sent before, whose answer it never received, gets
	// the same answer again, and nothing happens twice.
	if ch.ClientID != "" {
		refused, err := s.shipmentData.WasRefused(ctx, q.Conn(), shipments.ClientEventQuery{
			TenantID: cur.TenantID, ShipmentID: cur.ID, ClientID: ch.ClientID,
		})
		switch {
		case err == nil && refused:
			return cur, ErrStaleUpdate
		case err == nil:
			return cur, nil
		case !isNoRows(err):
			return cur, err
		}
	}
	if a.IsDriver() && database.OrZero(cur.DriverID) != a.UserID {
		return cur, notYours(database.OrZero(cur.DriverID))
	}

	now := s.now()
	occurred := now
	if !ch.OccurredAt.IsZero() && ch.OccurredAt.Before(now) {
		occurred = ch.OccurredAt
	}
	if ch.By == model.ActorDriver && model.IsOnRoad(ch.Status) && cur.StatusChangedAt != nil && occurred.Before(*cur.StatusChangedAt) {
		texted, err := s.shipmentData.OnlyTextedSince(ctx, q.Conn(), shipments.OnlyTextedQuery{
			TenantID: cur.TenantID, ShipmentID: cur.ID, DriverID: a.UserID, Since: occurred,
		})
		if err != nil {
			return cur, err
		}
		if texted {
			return s.applyTexted(ctx, q, tx, a, cur, ch, occurred)
		}
	}

	terr := model.CheckTransition(cur.Status, ch.Status, ch.By)
	if errors.Is(terr, model.ErrSameStatus) {
		return s.updateStatusDetail(ctx, q, tx, a, cur, ch)
	}

	// An offline update that happened before the shipment's current state was
	// set — typically because the office changed it in the meantime — must
	// not roll that state back, whether or not the move would be allowed from
	// the new state. Proof of delivery is exempt: a signature is stronger
	// evidence than anything recorded since. So is the office accepting one.
	if ch.By != model.ActorPOD && ch.By != model.ActorReview && cur.StatusChangedAt != nil && occurred.Before(*cur.StatusChangedAt) {
		if err := s.event(ctx, q, tx, a, cur, shipments.Change{
			Type: "conflict", From: cur.Status, To: ch.Status, Reason: knownReason(ch), ClientID: ch.ClientID,
			Lat: ch.Lat, Lng: ch.Lng, OccurredAt: occurred,
			Note: fmt.Sprintf("%s update from %s was not applied: the shipment had already changed to %s.",
				model.StatusLabel(ch.Status), occurred.In(s.cfg.Location).Format("2 Jan 15:04"), model.StatusLabel(cur.Status)),
		}); err != nil {
			return cur, err
		}
		return cur, ErrStaleUpdate
	}

	// Made after the office cancelled the load: the load is gone.
	if a.IsDriver() && cur.Status == model.StatusCancelled {
		return cur, errCancelledLoad
	}
	switch err := terr; {
	case err == nil:
	case errors.Is(err, model.ErrPODRequired):
		return cur, invalid("status", "Record proof of delivery to complete this shipment.")
	default:
		var te *model.TransitionError
		if errors.As(err, &te) {
			return cur, conflict(capitalise(te.Error()) + ".")
		}
		return cur, invalid("status", "Choose a valid status.")
	}

	reason := strings.TrimSpace(ch.Reason)
	if reasons := model.ReasonsFor(ch.Status); reasons != nil && ch.Status != model.StatusCancelled {
		if reason == "" {
			if ch.By != model.ActorDriverSMS {
				return cur, invalid("reason", "Choose a reason.")
			}
			reason = "other"
		}
		if !contains(reasons, reason) {
			return cur, invalid("reason", "Choose a reason from the list.")
		}
	} else {
		reason = ""
	}
	note := strings.TrimSpace(truncate(ch.Note, 1000))

	out, err := s.shipmentData.SetStatus(ctx, q.Conn(), shipments.StatusUpdate{
		Status: ch.Status, StatusNote: toText(note), StatusReason: toText(reason),
		ChangedAt: database.OrNull(occurred), DeliveredAt: database.OrNull(ch.deliveredAt), ID: cur.ID, TenantID: cur.TenantID,
	})
	if err != nil {
		return cur, err
	}

	firstDeparture := ch.Status == model.StatusInTransit && cur.PickedUpAt == nil
	if firstDeparture {
		s.expectAfterDeparture(ctx, q, &out, occurred)
	}

	// The receiver's text links to the page where they confirm receipt.
	if ch.Status == model.StatusDelivered && out.ConfirmToken == nil {
		token := randomToken(18)
		if err := s.shipmentData.SetConfirmToken(ctx, q.Conn(), shipments.ConfirmToken{ID: out.ID, TenantID: out.TenantID, ConfirmToken: &token}); err == nil {
			out.ConfirmToken = &token
		}
	}

	if err := s.event(ctx, q, tx, a, out, shipments.Change{
		Type: "status_changed", From: cur.Status, To: ch.Status, Reason: reason, Note: note,
		Lat: ch.Lat, Lng: ch.Lng, Public: true, ClientID: ch.ClientID, OccurredAt: occurred,
		DriverID: database.OrZero(out.DriverID), FirstDeparture: firstDeparture, Recipient: ch.recipient, By: ch.By,
	}); err != nil {
		return out, err
	}

	return out, nil
}

// expectAfterDeparture works out when a load that left at a time arrives,
// unless the office has said when.
func (s *ShipmentService) expectAfterDeparture(ctx context.Context, q *db.Queries, sh *shipments.Shipment, left time.Time) {
	if sh.EtaManual || sh.OriginLat == nil || sh.DestinationLat == nil {
		return
	}
	eta := s.estimateArrival(ctx, q, sh.TenantID, sh.OriginCity, sh.DestinationCity,
		*sh.OriginLat, *sh.OriginLng, *sh.DestinationLat, *sh.DestinationLng, left)
	if err := s.shipmentData.SetETA(ctx, q.Conn(), shipments.ETA{ID: sh.ID, TenantID: sh.TenantID, EstimatedDelivery: database.OrNull(eta)}); err == nil {
		sh.EstimatedDelivery = database.OrNull(eta)
	}
}

// applyTexted takes a move the driver's app brings after their own texts
// (FR-024) changed the shipment, and nobody else did. A text is dated by when it
// arrived, which says nothing of when the driver made the move it tells of,
// so on its own it would make every move still on the phone out of date.
//
// A move they texted too is the same move: it is dated by the phone, and the
// ones made after it follow as usual. One they didn't text is older than
// their latest word, which stands: it is kept in the history, not applied,
// and not refused, since nobody decided against it.
func (s *ShipmentService) applyTexted(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, cur shipments.Shipment, ch StatusChange, occurred time.Time) (shipments.Shipment, error) {
	reason, note := knownReason(ch), strings.TrimSpace(truncate(ch.Note, 1000))

	told, err := s.shipmentData.TextOfMove(ctx, q.Conn(), shipments.TextOfMoveQuery{
		TenantID: cur.TenantID, ShipmentID: cur.ID, DriverID: a.UserID, Status: ch.Status, MadeAt: occurred,
	})
	if isNoRows(err) {
		if err := s.event(ctx, q, tx, a, cur, shipments.Change{
			Type: "conflict", From: cur.Status, To: ch.Status, Reason: reason, ClientID: ch.ClientID,
			Lat: ch.Lat, Lng: ch.Lng, OccurredAt: occurred, Details: map[string]any{"overtaken": true},
			Note: strings.TrimSpace(fmt.Sprintf("%s update from %s was not applied: the driver had since reported %s by SMS. %s",
				model.StatusLabel(ch.Status), occurred.In(s.cfg.Location).Format("2 Jan 15:04"), model.StatusLabel(cur.Status), note)),
		}); err != nil {
			return cur, err
		}
		return cur, nil
	}
	if err != nil {
		return cur, err
	}

	last := cur.Status == ch.Status && told.OccurredAt.Equal(database.OrZero(cur.StatusChangedAt))
	departed := cur.PickedUpAt != nil && occurred.Before(*cur.PickedUpAt)
	out, err := s.shipmentData.SetMoveTime(ctx, q.Conn(), shipments.MoveTime{
		ID: cur.ID, TenantID: cur.TenantID, Status: ch.Status, MadeAt: database.OrNull(occurred), IsLast: last,
	})
	if err != nil {
		return cur, err
	}
	if departed && ch.Status == model.StatusInTransit {
		s.expectAfterDeparture(ctx, q, &out, occurred)
	}

	// A text has no reason for a delay or a problem; the app does. It is
	// news, unless the driver has reported another since.
	if reason == "" {
		reason = deref(told.Reason)
	}
	if note == "" {
		note = deref(told.Note)
	}
	news := last && model.ReasonsFor(ch.Status) != nil && (reason != deref(told.Reason) || note != deref(told.Note)) &&
		deref(cur.StatusReason) == deref(told.Reason) && deref(cur.StatusNote) == deref(told.Note)
	if news {
		if out, err = s.shipmentData.SetStatusDetail(ctx, q.Conn(), shipments.StatusDetail{
			StatusReason: toText(reason), StatusNote: toText(note), ID: cur.ID, TenantID: cur.TenantID,
		}); err != nil {
			return cur, err
		}
	}
	if err := s.event(ctx, q, tx, a, out, shipments.Change{
		Type: "status_updated", From: ch.Status, To: ch.Status, Reason: reason, Note: note,
		Lat: ch.Lat, Lng: ch.Lng, Public: true, ClientID: ch.ClientID, OccurredAt: occurred, DriverID: database.OrZero(cur.DriverID),
		Details: map[string]any{"dates": told.ID.String()}, Dated: !news,
	}); err != nil {
		return out, err
	}
	return out, nil
}

// knownReason is a change's reason, if it is one of its status's.
func knownReason(ch StatusChange) string {
	if reason := strings.TrimSpace(ch.Reason); contains(model.ReasonsFor(ch.Status), reason) {
		return reason
	}
	return ""
}

// updateStatusDetail handles a report of the status a shipment is already
// in. A repeated delay or problem with a new cause or note is news for the
// office, so it is recorded and alerted; anything else is a replay, answered
// with model.ErrSameStatus.
func (s *ShipmentService) updateStatusDetail(ctx context.Context, q *db.Queries, tx *database.Tx, a Actor, cur shipments.Shipment, ch StatusChange) (shipments.Shipment, error) {
	if ch.Status != model.StatusDelayed && ch.Status != model.StatusIssue {
		return cur, model.ErrSameStatus
	}
	reason := strings.TrimSpace(ch.Reason)
	if reason == "" && ch.By == model.ActorDriverSMS {
		reason = "other"
	}
	if !contains(model.ReasonsFor(ch.Status), reason) {
		return cur, invalid("reason", "Choose a reason from the list.")
	}
	note := strings.TrimSpace(truncate(ch.Note, 1000))
	if reason == deref(cur.StatusReason) && (note == "" || note == deref(cur.StatusNote)) {
		return cur, model.ErrSameStatus
	}
	occurred := s.now()
	if !ch.OccurredAt.IsZero() && ch.OccurredAt.Before(occurred) {
		occurred = ch.OccurredAt
	}
	// A report older than the current state, such as one queued offline
	// before the office set a cause of its own, is not news.
	if cur.StatusChangedAt != nil && occurred.Before(*cur.StatusChangedAt) {
		return cur, model.ErrSameStatus
	}

	fresh, err := s.record(ctx, q, tx, a, cur, shipments.Change{
		Type: "status_updated", From: cur.Status, To: ch.Status, Reason: reason, Note: note,
		Lat: ch.Lat, Lng: ch.Lng, Public: true, ClientID: ch.ClientID, OccurredAt: occurred, DriverID: database.OrZero(cur.DriverID),
	})
	if err != nil {
		return cur, err
	}
	if !fresh {
		return cur, model.ErrSameStatus // this very report, replayed
	}
	out, err := s.shipmentData.SetStatusDetail(ctx, q.Conn(), shipments.StatusDetail{
		StatusReason: toText(reason), StatusNote: toText(note), ID: cur.ID, TenantID: cur.TenantID,
	})
	if err != nil {
		return cur, err
	}
	return out, nil
}

func noteSuffix(note string) string {
	if note == "" {
		return ""
	}
	return " — " + truncate(note, 140)
}

func capitalise(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// Cancel withdraws a shipment. The customer and, if the cargo is already
// with them, the driver are told.
func (s *ShipmentService) Cancel(ctx context.Context, a Actor, id uuid.UUID, reason, note string) (shipments.Shipment, error) {
	reason = strings.TrimSpace(reason)
	if !contains(model.CancelReasons, reason) {
		return shipments.Shipment{}, invalid("reason", "Choose why the shipment is cancelled.")
	}
	note = strings.TrimSpace(truncate(note, 1000))

	var out shipments.Shipment
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.lock(ctx, q, a.TenantID, id)
		if err != nil {
			return err
		}
		if !model.CanCancel(cur.Status) {
			return conflict(fmt.Sprintf("The shipment is already %s.", strings.ToLower(model.StatusLabel(cur.Status))))
		}
		if !contains(model.CancelReasonsFor(cur.Status), reason) {
			if model.IsOnRoad(cur.Status) {
				return invalid("reason", "That reason is for a shipment that hasn't left yet.")
			}
			return invalid("reason", "That reason is for a shipment already on the road.")
		}
		out, err = s.shipmentData.SetStatus(ctx, q.Conn(), shipments.StatusUpdate{
			Status: model.StatusCancelled, StatusNote: toText(note), StatusReason: &reason,
			ChangedAt: database.OrNull(s.now()), ID: id, TenantID: a.TenantID,
		})
		if err != nil {
			return err
		}
		if err := s.event(ctx, q, tx, a, out, shipments.Change{
			Type: "status_changed", From: cur.Status, To: model.StatusCancelled, Reason: reason, Note: note, Public: true,
			DriverID: database.OrZero(cur.DriverID), VisibleToDriver: cur.DriverID != nil,
		}); err != nil {
			return err
		}
		return nil
	})
	return out, err
}

// Reopen brings back a shipment cancelled by mistake, to pending, or to
// assigned if its driver is still available.
func (s *ShipmentService) Reopen(ctx context.Context, a Actor, id uuid.UUID) (shipments.Shipment, error) {
	var out shipments.Shipment
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		cur, err := s.lock(ctx, q, a.TenantID, id)
		if err != nil {
			return err
		}
		if !model.CanReopen(cur.Status) {
			return conflict("Only a cancelled shipment can be reopened.")
		}
		if cur.AnonymisedAt != nil {
			return errShipmentAnonymised
		}
		// Reopening is new work: not in read-only mode, and the driver gets
		// it back only if they could be assigned it now.
		tenant, err := s.tenantIn(ctx, q, tx, a.TenantID)
		if err != nil {
			return err
		}
		if err := s.requireWritable(ctx, q, tenant); err != nil {
			return err
		}
		to := model.StatusPending
		var why string
		if cur.DriverID != nil {
			if _, err := s.assignableDriver(ctx, q, tenant, cur.DriverID.String(), id); err == nil {
				to = model.StatusAssigned
			} else if de, ok := AsError(err); ok {
				why = de.Message
			} else {
				return err
			}
		}
		if to == model.StatusPending && cur.DriverID != nil {
			if _, err := s.shipmentData.SetAssignment(ctx, q.Conn(), shipments.Assignment{ID: id, TenantID: a.TenantID, Status: model.StatusCancelled}); err != nil {
				return err
			}
		}
		out, err = s.shipmentData.SetStatus(ctx, q.Conn(), shipments.StatusUpdate{
			Status: to, ChangedAt: database.OrNull(s.now()), ID: id, TenantID: a.TenantID,
		})
		if err != nil {
			return err
		}
		if err := s.event(ctx, q, tx, a, out, shipments.Change{
			Type: "status_changed", From: model.StatusCancelled, To: to, Note: "Reopened", Public: true,
			DriverID: database.OrZero(out.DriverID), VisibleToDriver: out.DriverID != nil,
		}); err != nil {
			return err
		}
		if to == model.StatusPending && cur.DriverID != nil {
			if err := s.event(ctx, q, tx, a, out, shipments.Change{
				Type: "unassigned", From: model.StatusCancelled, To: to, PreviousDriverID: database.OrZero(cur.DriverID),
				Note: "Reopened without the driver. " + why,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// messageBySMSAfter is how long since a driver's last sync before an office
// message to them goes by SMS as well (FR-035 AC-035.1): the app only shows
// messages once it syncs, and a driver out of data would not see it.
const messageBySMSAfter = 15 * time.Minute

// Note adds a comment to a shipment's timeline. A dispatcher's note can be
// addressed to the driver and sent by SMS as well, which happens anyway when
// the driver's app has not synced lately; a driver's note always goes to the
// office. It reports whether the message went by SMS.
func (s *ShipmentService) Note(ctx context.Context, a Actor, id uuid.UUID, text string, toDriver, bySMS bool, clientID string, at time.Time) (bool, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return false, invalid("note", "Write a message.")
	}
	if len([]rune(text)) > 1000 {
		return false, invalid("note", "Keep it under 1,000 characters.")
	}
	sent := false
	err := s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		sh, err := s.Get(ctx, a.TenantID, id)
		if err != nil {
			return err
		}
		if a.IsDriver() {
			if database.OrZero(sh.DriverID) != a.UserID {
				return notYours(database.OrZero(sh.DriverID))
			}
			if err := s.event(ctx, q, tx, a, sh, shipments.Change{
				Type: "message", Note: text, DriverID: a.UserID, VisibleToDriver: true, ClientID: clientID, OccurredAt: at,
			}); err != nil {
				return err
			}
			return nil
		}

		if !toDriver {
			if err := s.event(ctx, q, tx, a, sh, shipments.Change{Type: "note", Note: text}); err != nil {
				return err
			}
			return nil
		}
		if sh.DriverID == nil {
			return invalid("note", "No driver is assigned to this shipment yet.")
		}
		auto := false
		if !bySMS {
			meta, err := q.GetSyncMetadata(ctx, *sh.DriverID)
			switch {
			case isNoRows(err): // never used the app: SMS is all they have
				auto = true
			case err != nil:
				return err
			default:
				auto = meta.LastSyncAt == nil || s.now().Sub(*meta.LastSyncAt) > messageBySMSAfter
			}
		}
		if bySMS || auto {
			d, err := s.user(ctx, q, a.TenantID, *sh.DriverID)
			if err == nil && d.Phone != nil {
				tenant, err := s.tenantIn(ctx, q, tx, a.TenantID)
				if err != nil {
					return err
				}
				s.texts.Queue(ctx, tx, notify.Text{
					TenantID: a.TenantID, ShipmentID: sh.ID, Phone: *d.Phone, Purpose: notify.DriverMessage,
					Body: fmt.Sprintf("%s (%s) re %s: %s", tenant.Name, a.Name, shipments.ShortRef(sh.TrackingNumber), truncate(text, 400)),
				})
				sent = true
			}
		}
		var details map[string]any
		if sent {
			details = map[string]any{"sms": true, "auto": auto}
		}
		if err := s.event(ctx, q, tx, a, sh, shipments.Change{Type: "message", Note: text, DriverID: database.OrZero(sh.DriverID), VisibleToDriver: true, Details: details}); err != nil {
			return err
		}
		return nil
	})
	return sent, err
}

func formatDistance(m float64) string {
	if m < 1000 {
		return fmt.Sprintf("%.0f m", m)
	}
	return fmt.Sprintf("%.1f km", m/1000)
}
