package service

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/shipments"
)

// LastFix is where a load on the road was last seen, for its tracking page
// (customer/app.Tracking); nil for never.
func (s *ShipmentService) LastFix(ctx context.Context, sh shipments.Shipment) (*shipments.Seen, error) {
	start, _ := shipmentWindow(sh, s.now())
	pos, err := s.q.GetLatestShipmentPosition(ctx, db.GetLatestShipmentPositionParams{
		TenantID: sh.TenantID, ShipmentID: sh.ID, DriverID: sh.DriverID, WindowStart: start,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &shipments.Seen{Lat: pos.Latitude, Lng: pos.Longitude, At: pos.RecordedAt}, nil
}
