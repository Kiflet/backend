package http

import (
	"context"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
)

// ListSms is the texts a company sent and received.
func (h *Handler) ListSms(ctx context.Context, r api.ListSmsRequestObject) (api.ListSmsResponseObject, error) {
	page, length := apihttp.Page(r.Params.Page, r.Params.PerPage)
	texts, total, err := h.log.Log(ctx, identity.PrincipalFrom(ctx).TenantID, page, length)
	if err != nil {
		return nil, err
	}
	out := api.ListSms200JSONResponse{
		Messages: make([]api.SmsMessage, len(texts)), Page: page, PerPage: length, Total: total,
		ReportCodes: apihttp.Codes(text.KindSMSCode, domain.ReportCodes()), CanSimulate: h.standIn,
	}
	if h.number != "" {
		out.Number = &h.number
	}
	for i, t := range texts {
		out.Messages[i] = message(t)
	}
	return out, nil
}

func message(t domain.LoggedText) api.SmsMessage {
	m := api.SmsMessage{
		Id: t.ID, Incoming: t.Incoming, Phone: phone.Mask(t.Phone), Body: t.Body,
		Status: apihttp.Code(text.KindSMSState, t.State), Error: t.Error, Attempts: t.Tries, Parts: t.Parts,
		At: t.At.UTC(), DeliveredAt: apihttp.UTC(t.DeliveredAt),
	}
	if t.ShipmentID != nil {
		m.Shipment = &api.ShipmentRef{Id: *t.ShipmentID, TrackingNumber: t.TrackingNumber}
	}
	return m
}

// SimulateSms plays a driver's phone while texts are only pretended.
func (h *Handler) SimulateSms(
	ctx context.Context, r api.SimulateSmsRequestObject,
) (api.SimulateSmsResponseObject, error) {
	if !h.standIn {
		return nil, apperror.NotFound("Not found.")
	}
	did, err := h.inbox.Receive(ctx, notify.ReceivedText{From: r.Body.From, Body: r.Body.Body})
	if err != nil {
		return nil, err
	}
	out := api.SimulateSms200JSONResponse{Outcome: did.Outcome, Detail: did.Detail}
	if did.Reply != "" {
		out.Reply = &did.Reply
	}
	return out, nil
}
