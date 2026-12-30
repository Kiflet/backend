package service

import (
	"context"
	"math"

	"github.com/kiflet/backend/internal/modules/shipments"
)

// LastSeen is where a load's truck was last seen on its trip, for its page
// (shipments/app.Page); nil for never.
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
