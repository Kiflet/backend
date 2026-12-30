package service

import (
	"context"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

// What a load's page (shipments/app.Page) needs of the proofs of delivery and the
// GPS trail, until those are the proof and tracking modules' (docs/rewrite.md).

// Deliveries are the proofs of a load's delivery: the accepted one first, then
// those held for review or dismissed, the newest first.
func (s *ShipmentService) Deliveries(ctx context.Context, tenantID, load uuid.UUID) ([]proof.Delivery, error) {
	var found []proof.Delivery
	accepted, err := s.q.GetPODByShipmentID(ctx, db.GetPODByShipmentIDParams{ShipmentID: load, TenantID: tenantID})
	switch {
	case err == nil:
		found = append(found, acceptedDelivery(accepted))
	case !isNoRows(err):
		return nil, fmt.Errorf("the accepted proof: %w", err)
	}
	others, err := s.q.ListReviewPODs(ctx, db.ListReviewPODsParams{ShipmentID: load, TenantID: tenantID})
	if err != nil {
		return nil, fmt.Errorf("the proofs to review: %w", err)
	}
	for _, p := range others {
		found = append(found, reviewedDelivery(p))
	}
	return found, nil
}

func acceptedDelivery(p db.GetPODByShipmentIDRow) proof.Delivery {
	return proof.Delivery{
		ID: p.ID, State: proof.Accepted, Driver: p.DriverName,
		ReceivedBy: p.RecipientName, ReceivedByPhone: p.RecipientPhone, Notes: database.OrZero(p.DeliveryNotes),
		RecordedAt: p.RecordedAt, SyncedAt: p.SyncedAt, Signed: p.HasSignature, Photos: numbersOf(p.Photos),
		At: placeOf(p.DeliveryLatitude, p.DeliveryLongitude), Verified: p.LocationVerified,
		DistanceM: measureOf(p.LocationMismatchMeters), AwayBecause: p.LocationReason,
	}
}

func reviewedDelivery(p db.ListReviewPODsRow) proof.Delivery {
	return proof.Delivery{
		ID: p.ID, State: p.Status, Driver: p.DriverName,
		ReceivedBy: p.RecipientName, ReceivedByPhone: p.RecipientPhone, Notes: database.OrZero(p.DeliveryNotes),
		RecordedAt: p.RecordedAt, Signed: p.HasSignature, Photos: numbersOf(p.Photos),
		At: placeOf(p.DeliveryLatitude, p.DeliveryLongitude), Verified: p.LocationVerified,
		DistanceM: measureOf(p.LocationMismatchMeters), AwayBecause: p.LocationReason,
		HeldBecause: database.OrZero(p.HeldReason), ReviewedAt: p.ReviewedAt, ReviewedBy: p.ReviewerName,
	}
}

func numbersOf(photos []int32) []int {
	numbers := make([]int, len(photos))
	for i, n := range photos {
		numbers[i] = int(n)
	}
	return numbers
}

// placeOf is a proof's position: the queries give 0,0 for one without.
func placeOf(lat, lng float64) *proof.Place {
	if lat == 0 && lng == 0 {
		return nil
	}
	return &proof.Place{Lat: lat, Lng: lng}
}

func measureOf(n pgtype.Numeric) *float64 {
	if !n.Valid {
		return nil
	}
	return new(numericOr(n))
}

// LastSeen is where a load's truck was last seen on its trip; nil for never.
func (s *ShipmentService) LastSeen(ctx context.Context, sh shipments.Shipment) (*shipments.Seen, error) {
	last, err := s.route(ctx, sh, 1)
	if err != nil || len(last) == 0 {
		return nil, err
	}
	seen := shipments.Seen{Lat: last[0].Latitude, Lng: last[0].Longitude, At: last[0].RecordedAt}
	if speed := last[0].SpeedKph; speed != nil {
		// Kept as a float32, whose digits past the second mean nothing.
		seen.SpeedKPH = new(math.Round(float64(*speed)*100) / 100)
	}
	if battery := last[0].BatteryLevel; battery != nil {
		seen.Battery = new(int(*battery))
	}
	return &seen, nil
}
