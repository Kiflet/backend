package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/modules/customer"
	customerapp "github.com/kiflet/backend/internal/modules/customer/app"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/pkg/logger"
)

// newCustomers is the customer module, given what it needs of the parts
// still here: positions, proofs, the codes texted to a phone and the
// transaction.
func newCustomers(s *ShipmentService) customer.Customers {
	return customerapp.New(customerapp.Deps{
		Conn: s.q.Conn(), Shipments: s.shipmentData, Companies: s.companies,
		AppName: s.cfg.AppName, Sign: s.sign, Now: s.now,
		InTx:    s.pool.InTx,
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
			return s.codes.Send(ctx, identity.NewCode{Phone: phone, Purpose: identity.CodeTracking, Words: words})
		},
		CheckCode: func(ctx context.Context, phone, code string) error {
			return s.codes.Check(ctx, phone, identity.CodeTracking, code)
		},
	})
}

// lastFix is where a load on the road was last seen. The page is still
// worth showing without it, so a failure is only logged.
func (s *ShipmentService) lastFix(ctx context.Context, sh shipments.Shipment) (customerapp.Fix, bool) {
	start, _ := shipmentWindow(sh, s.now())
	pos, err := s.q.GetLatestShipmentPosition(ctx, db.GetLatestShipmentPositionParams{
		TenantID: sh.TenantID, ShipmentID: sh.ID, DriverID: sh.DriverID, WindowStart: start,
	})
	if err != nil {
		if !isNoRows(err) {
			s.log.ErrorContext(ctx, "last position for the tracking page", logger.Err(err))
		}
		return customerapp.Fix{}, false
	}
	return customerapp.Fix{Lat: pos.Latitude, Lng: pos.Longitude, At: pos.RecordedAt}, true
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
	p := &customer.Proof{ReceivedBy: pod.RecipientName, RecordedAt: pod.RecordedAt, Signature: pod.HasSignature}
	for _, n := range pod.Photos {
		p.Photos = append(p.Photos, int(n))
	}
	return p
}

// sign is an HMAC of value under the deployment's secret, for the cookie that
// remembers a phone someone has proved they hold.
func (c *core) sign(value string) string {
	m := hmac.New(sha256.New, c.cfg.Secret)
	m.Write([]byte(value))
	return hex.EncodeToString(m.Sum(nil))
}
