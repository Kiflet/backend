package http

import (
	"cmp"
	"context"
	"net/http"
	"strconv"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// GetDeliveryConfirmation is the delivery that a link was texted with.
func (h *Handler) GetDeliveryConfirmation(
	ctx context.Context, r api.GetDeliveryConfirmationRequestObject,
) (api.GetDeliveryConfirmationResponseObject, error) {
	d, err := h.confirmations.Delivery(ctx, r.Token)
	if err != nil {
		return nil, apihttp.In(languageOf(ctx, r.Params.Lang), err)
	}
	return api.GetDeliveryConfirmation200JSONResponse(confirmation(cmp.Or(chosen(r.Params.Lang), d.Language), d)), nil
}

// AnswerDeliveryConfirmation records how the load arrived, and answers with the
// delivery as it is then.
func (h *Handler) AnswerDeliveryConfirmation(
	ctx context.Context, r api.AnswerDeliveryConfirmationRequestObject,
) (api.AnswerDeliveryConfirmationResponseObject, error) {
	d, err := h.confirmations.Delivery(ctx, r.Token)
	if err != nil {
		return nil, apihttp.In(languageOf(ctx, r.Params.Lang), err)
	}
	lang := cmp.Or(chosen(r.Params.Lang), d.Language) // the page's
	if r.Body.Answer != api.Received && r.Body.Answer != api.Problem {
		return nil, apperror.Invalid("answer", "The answer is received or problem.")
	}
	answer := domain.Answer{Received: r.Body.Answer == api.Received, Note: valueOf(r.Body.Note)}
	if err := h.confirmations.Answer(ctx, r.Token, answer); err != nil {
		return nil, apihttp.In(lang, err)
	}
	if d, err = h.confirmations.Delivery(ctx, r.Token); err != nil {
		return nil, apihttp.In(lang, err)
	}
	return api.AnswerDeliveryConfirmation200JSONResponse(confirmation(lang, d)), nil
}

func confirmation(lang string, d *domain.Delivery) api.DeliveryConfirmation {
	out := api.DeliveryConfirmation{
		TrackingNumber: d.TrackingNumber, Language: lang, Carrier: carrier(d.CompanyName, d.CompanyPhone),
		Status: status(lang, d.Status), Origin: d.Origin, Destination: d.Destination, Cargo: d.Cargo,
		DeliveredAt: apihttp.UTC(d.DeliveredAt), ConfirmedAt: apihttp.UTC(d.ConfirmedAt), Problem: d.Problem,
		Media: []api.DeliveryMedia{}, Actions: []api.DeliveryConfirmationActions{},
	}
	for _, a := range d.Actions() {
		out.Actions = append(out.Actions, api.DeliveryConfirmationActions(a))
	}
	if d.Proof == nil {
		return out
	}
	out.ReceivedBy = d.Proof.ReceivedBy
	if d.Proof.Signed {
		out.Media = append(out.Media, api.DeliveryMedia{N: 0, Kind: api.Signature})
	}
	for _, n := range d.Proof.Photos {
		out.Media = append(out.Media, api.DeliveryMedia{N: n, Kind: api.Photo})
	}
	return out
}

// noPicture is a number that no picture has.
const noPicture = -1

// GetDeliveryConfirmationMedia is the signature or a photo of the delivery.
func (h *Handler) GetDeliveryConfirmationMedia(
	ctx context.Context, r api.GetDeliveryConfirmationMediaRequestObject,
) (api.GetDeliveryConfirmationMediaResponseObject, error) {
	n, err := strconv.Atoi(r.N)
	if err != nil {
		n = noPicture
	}
	found, err := h.confirmations.Picture(ctx, r.Token, n)
	if err != nil {
		return nil, apihttp.In(apihttp.Language(ctx), err)
	}
	return picture(found), nil
}

type picture proof.Picture

// VisitGetDeliveryConfirmationMediaResponse writes the picture.
func (p picture) VisitGetDeliveryConfirmationMediaResponse(w http.ResponseWriter) error {
	return apihttp.WritePicture(w, p.ContentType, p.Content)
}
