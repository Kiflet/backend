package http

import (
	"context"
	"encoding/json"
	"fmt"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// TestWebhook sends a webhook a message to try it with.
func (h *Handler) TestWebhook(
	ctx context.Context, r api.TestWebhookRequestObject,
) (api.TestWebhookResponseObject, error) {
	if err := h.messages.SendTest(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.TestWebhook200JSONResponse{OKJSONResponse: done}, nil
}

// ListWebhookDeliveries is what a webhook was sent, and how each went.
func (h *Handler) ListWebhookDeliveries(
	ctx context.Context, r api.ListWebhookDeliveriesRequestObject,
) (api.ListWebhookDeliveriesResponseObject, error) {
	number, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	page, err := h.messages.Messages(ctx, identity.PrincipalFrom(ctx).TenantID, r.Id, number, length)
	if err != nil {
		return nil, err
	}
	out := api.ListWebhookDeliveries200JSONResponse{
		Deliveries: make([]api.WebhookDelivery, len(page.Messages)), Page: number, PerPage: length, More: page.More,
	}
	for i, m := range page.Messages {
		if out.Deliveries[i], err = messageJSON(m); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ResendWebhookDelivery sends one of them again.
func (h *Handler) ResendWebhookDelivery(
	ctx context.Context, r api.ResendWebhookDeliveryRequestObject,
) (api.ResendWebhookDeliveryResponseObject, error) {
	if err := h.messages.SendAgain(ctx, identity.ActorFrom(ctx), r.Id, r.Delivery); err != nil {
		return nil, err
	}
	return api.ResendWebhookDelivery200JSONResponse{OKJSONResponse: done}, nil
}

func messageJSON(m domain.Message) (api.WebhookDelivery, error) {
	out := api.WebhookDelivery{
		Id: m.ID, MessageId: m.EventID, Event: apihttp.Code(text.KindWebhookEvent, m.Event), At: m.At.UTC(),
		Status: apihttp.Code(text.KindWebhookState, string(m.State)), Attempts: m.Attempts,
		NextAttemptAt:  apihttp.UTC(m.NextAttemptAt),
		ResponseStatus: whole(m.Status), ResponseBody: m.Response, TookMs: whole(m.TookMs), Error: m.Error,
		Actions: []string{},
	}
	if m.Load != nil {
		out.Shipment = &api.ShipmentRef{Id: m.Load.ID, TrackingNumber: m.Load.TrackingNumber}
	}
	if m.CanGoAgain() {
		out.Actions = append(out.Actions, "resend")
	}
	if err := json.Unmarshal(m.Payload, &out.Payload); err != nil {
		return api.WebhookDelivery{}, fmt.Errorf("read a webhook's message: %w", err)
	}
	return out, nil
}

func whole(v *int32) *int {
	if v == nil {
		return nil
	}
	return new(int(*v))
}
