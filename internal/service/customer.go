package service

import (
	"context"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/customer"
	customerapp "github.com/kiflet/backend/internal/modules/customer/app"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/pkg/logger"
)

// newCustomers is the customer module, given what it needs of the parts
// still here: positions, proofs, the codes texted to a phone and the
// transaction.
func newCustomers(s *ShipmentService) customer.Customers {
	return customerapp.New(customerapp.Deps{
		Conn: s.q.Conn(), Shipments: s.shipmentData, Companies: s.tenancy,
		AppName: s.cfg.AppName, Sign: s.Sign, Now: s.now,
		InTx: func(ctx context.Context, fn func(events.Tx) error) error {
			return s.tx(ctx, func(q *db.Queries, after *afterCommit) error { return fn(eventTx(q, after)) })
		},
		LastFix: s.lastFix,
		Proof:   s.customerProof,
		ProofFile: func(ctx context.Context, sh shipments.Shipment, n int) (string, error) {
			pod, err := s.q.GetPODByShipmentID(ctx, db.GetPODByShipmentIDParams{ShipmentID: sh.ID, TenantID: sh.TenantID})
			if isNoRows(err) {
				return "", notFound("File not found.")
			}
			if err != nil {
				return "", err
			}
			return s.PODMedia(ctx, sh.TenantID, pod.ID, n)
		},
		SendCode: func(ctx context.Context, phone string, words func(string) string) error {
			return s.issueCode(ctx, toUUID(""), phone, codePurposeTrackLookup, words)
		},
		CheckCode: func(ctx context.Context, phone, code string) error {
			return s.checkCode(ctx, phone, codePurposeTrackLookup, code)
		},
	})
}

// lastFix is where a load on the road was last seen. The page is still
// worth showing without it, so a failure is only logged.
func (s *ShipmentService) lastFix(ctx context.Context, sh shipments.Shipment) (customerapp.Fix, bool) {
	start, _ := shipmentWindow(sh, s.now())
	pos, err := s.q.GetLatestShipmentPosition(ctx, db.GetLatestShipmentPositionParams{
		TenantID: sh.TenantID, ShipmentID: sh.ID, DriverID: sh.DriverID, WindowStart: toTimestamp(start),
	})
	if err != nil {
		if !isNoRows(err) {
			s.log.ErrorContext(ctx, "last position for the tracking page", logger.Err(err))
		}
		return customerapp.Fix{}, false
	}
	return customerapp.Fix{Lat: pos.Latitude, Lng: pos.Longitude, At: pos.RecordedAt.Time}, true
}

// customerProof is a load's proof of delivery as its receiver sees it, or
// nil when there is none.
func (s *ShipmentService) customerProof(ctx context.Context, sh shipments.Shipment) *customer.Proof {
	pod, err := s.q.GetPODByShipmentID(ctx, db.GetPODByShipmentIDParams{ShipmentID: sh.ID, TenantID: sh.TenantID})
	if err != nil {
		if !isNoRows(err) {
			s.log.ErrorContext(ctx, "proof for the confirmation page", logger.Err(err))
		}
		return nil
	}
	p := &customer.Proof{ReceivedBy: pod.RecipientName, RecordedAt: pod.RecordedAt.Time, Signature: pod.HasSignature}
	for _, n := range pod.Photos {
		p.Photos = append(p.Photos, int(n))
	}
	return p
}
