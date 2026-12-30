package http

import (
	"context"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// TrackShipment is what anyone with a load's tracking number may see of it.
func (h *Handler) TrackShipment(
	ctx context.Context, r api.TrackShipmentRequestObject,
) (api.TrackShipmentResponseObject, error) {
	t, err := h.tracking.Track(ctx, r.Number, chosen(r.Params.Lang))
	if err != nil {
		return nil, apihttp.In(languageOf(ctx, r.Params.Lang), err)
	}
	out := api.TrackShipment200JSONResponse{
		TrackingNumber: t.TrackingNumber, Language: t.Language, Carrier: carrier(t.CompanyName, t.CompanyPhone),
		Status: status(t.Language, t.Status), Late: t.Late, Origin: town(t.Origin), Destination: town(t.Destination),
		ExpectedAt: apihttp.UTC(t.ETA), DeliveredAt: apihttp.UTC(t.DeliveredAt),
		Confirmed: t.Confirmed, ConfirmByText: t.ConfirmByText,
		Steps: make([]api.TrackingStep, len(t.Steps)), Updates: make([]api.TrackingUpdate, len(t.Updates)),
	}
	if t.KmLeft > 0 {
		out.KmLeft = &t.KmLeft
	}
	if seen := t.Seen; seen != nil {
		out.LastSeen = &api.RoughPosition{Place: seen.Near, Lat: seen.Lat, Lng: seen.Lng, At: seen.At.UTC()}
	}
	for i, s := range t.Steps {
		out.Steps[i] = api.TrackingStep{Code: s.Code, Label: s.Label, State: stateOf(s), At: apihttp.UTC(s.At)}
	}
	for i, u := range t.Updates {
		out.Updates[i] = api.TrackingUpdate{
			At: u.At.UTC(), Event: api.CodeLabel{Code: u.Code, Label: u.Label}, Detail: u.Detail,
		}
	}
	return out, nil
}

func town(t domain.Town) api.TrackedPlace {
	return api.TrackedPlace{Town: t.Name, Lat: t.Lat, Lng: t.Lng}
}

func stateOf(s domain.Step) api.TrackingStepState {
	switch {
	case s.Current:
		return api.Now
	case s.Done:
		return api.Done
	default:
		return api.Next
	}
}
