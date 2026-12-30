package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// The most of each kind that one sync takes. The phone sends the rest the next time.
const (
	mostStatuses   = 200
	mostDeliveries = 20
	mostMessages   = 100
	mostFixes      = 5000
)

// takeItems does what a phone says that its driver did, and says what became of each.
// Status changes and deliveries are done in the order in which they happened, so that
// "arrived" is in before the delivery that completes the load.
func (s *Sync) takeItems(ctx context.Context, by identity.Actor, sent Sent, clock domain.Clock) []domain.Result {
	type deed struct {
		at time.Time
		do func() domain.Result
	}
	var deeds []deed
	for _, st := range first(sent.Statuses, mostStatuses) {
		st.At = clock.When(st.At)
		deeds = append(deeds, deed{st.At, func() domain.Result { return s.takeStatus(ctx, by, st) }})
	}
	for _, d := range first(sent.Deliveries, mostDeliveries) {
		d.At = clock.When(d.At)
		deeds = append(deeds, deed{d.At, func() domain.Result { return s.takeDelivery(ctx, by, d) }})
	}
	slices.SortStableFunc(deeds, func(a, b deed) int { return a.at.Compare(b.at) })

	var out []domain.Result
	for _, d := range deeds {
		out = append(out, d.do())
	}
	for _, m := range first(sent.Messages, mostMessages) {
		m.At = clock.When(m.At)
		out = append(out, s.takeMessage(ctx, by, m))
	}
	return out
}

func (s *Sync) takeStatus(ctx context.Context, by identity.Actor, st SentStatus) domain.Result {
	err := shipments.ErrNoShipment
	if st.Load != uuid.Nil {
		_, err = s.Moves.Change(ctx, by, st.Load, nil, st.StatusChange)
	}
	if errors.Is(err, shipments.ErrSameStatus) {
		err = nil
	}
	return domain.Result{Kind: domain.ItemStatus, ClientID: st.ClientID, Refused: s.refusal(ctx, err)}
}

func (s *Sync) takeDelivery(ctx context.Context, by identity.Actor, d proof.Recorded) domain.Result {
	err := shipments.ErrNoShipment
	if d.Load != uuid.Nil {
		err = s.Proofs.Record(ctx, by, d)
	}
	return domain.Result{Kind: domain.ItemPOD, ClientID: d.ClientID, Refused: s.refusal(ctx, err)}
}

func (s *Sync) takeMessage(ctx context.Context, by identity.Actor, m SentMessage) domain.Result {
	err := shipments.ErrNoShipment
	if m.Load != uuid.Nil {
		err = s.Notes.WriteToOffice(ctx, by, m.Load, m.Text, m.ClientID, m.At)
	}
	return domain.Result{Kind: domain.ItemMessage, ClientID: m.ClientID, Refused: s.refusal(ctx, err)}
}

// refusal is why an item wasn't kept: nil when nothing went wrong.
func (s *Sync) refusal(ctx context.Context, err error) *domain.Refusal {
	if err == nil {
		return nil
	}
	if database.Unstorable(err) {
		return &domain.Unkeepable
	}
	if known, ok := apperror.As(err); ok {
		return new(domain.RefusalOf(known))
	}
	s.Log.ErrorContext(ctx, "keep an item that a driver's phone sent", logger.Err(err))
	return &domain.Fault
}

// takeFixes takes in where the phone was, and says how many of its positions it took.
func (s *Sync) takeFixes(ctx context.Context, by identity.Actor, sent Sent, clock domain.Clock) (int, error) {
	fixes := slices.Clone(first(sent.Fixes, mostFixes))
	if len(fixes) == 0 {
		return 0, nil
	}
	// A position may only be of one of the driver's own loads. Those recorded offline for
	// one that was handed to another driver meanwhile are still this driver's trip: kept,
	// if it was theirs.
	named := map[uuid.UUID]bool{}
	for i := range fixes {
		fixes[i].RecordedAt = clock.When(fixes[i].RecordedAt)
		if load := fixes[i].ShipmentID; load != uuid.Nil {
			named[load] = true
		}
	}
	held, err := s.Loads.HeldAmong(ctx, s.DB, shipments.HeldQuery{
		TenantID: by.TenantID, DriverID: by.UserID, Ids: slices.Collect(maps.Keys(named)),
	})
	if err != nil {
		return 0, fmt.Errorf("whose loads the positions are of: %w", err)
	}
	carried := make(map[uuid.UUID]bool, len(held))
	for _, load := range held {
		carried[load] = true
	}
	return s.Positions.Take(ctx, by, tracking.Sent{DeviceID: sent.Phone.ID, Fixes: fixes, Carried: carried}), nil
}

// first are the first most of all.
func first[T any](all []T, most int) []T { return all[:min(len(all), most)] }
