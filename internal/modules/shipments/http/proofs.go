package http

import (
	"strconv"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// proofOf is the proof of a load's delivery.
func proofOf(load uuid.UUID, p proof.Delivery) api.DeliveryProof {
	out := api.DeliveryProof{
		Id: p.ID, State: p.State, Driver: p.Driver, Notes: p.Notes,
		ReceivedBy: p.ReceivedBy, ReceivedByPhone: p.ReceivedByPhone,
		RecordedAt: p.RecordedAt.UTC(), SyncedAt: apihttp.UTC(p.SyncedAt),
		LocationVerified: p.Verified, DistanceM: p.DistanceM,
		Media: picturesOf(load, p), Actions: []string{},
	}
	if p.AwayBecause != nil && !database.OrZero(p.Verified) {
		out.LocationReason = new(apihttp.Code(text.KindReason, *p.AwayBecause))
	}
	if p.At != nil {
		out.Lat, out.Lng = &p.At.Lat, &p.At.Lng
	}
	return out
}

func picturesOf(load uuid.UUID, p proof.Delivery) []api.DeliveryPicture {
	out := []api.DeliveryPicture{}
	add := func(kind string, n int) {
		out = append(out, api.DeliveryPicture{
			Kind: kind,
			Url:  "/api/v1/shipments/" + load.String() + "/pods/" + p.ID.String() + "/media/" + strconv.Itoa(n),
		})
	}
	if p.Signed {
		add("signature", 0)
	}
	for _, n := range p.Photos {
		add("photo", n)
	}
	return out
}

// proofToReview is a proof held for the office to review, or dismissed. It can be
// accepted while the load has none.
func proofToReview(load uuid.UUID, p proof.Delivery, acceptable bool) api.DeliveryProof {
	out := proofOf(load, p)
	out.HeldReason = &api.CodeLabel{Code: p.HeldBecause, Label: proof.WhyHeld(text.Office, p.HeldBecause)}
	out.ReviewedAt, out.ReviewedBy = apihttp.UTC(p.ReviewedAt), p.ReviewedBy
	if p.State != proof.Held {
		return out
	}
	if acceptable {
		out.Actions = append(out.Actions, "accept")
	}
	out.Actions = append(out.Actions, "dismiss")
	return out
}
