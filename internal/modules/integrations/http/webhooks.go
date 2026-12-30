package http

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/app"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// ListWebhooks is the company's webhooks, and what one can be told of.
func (h *Handler) ListWebhooks(
	ctx context.Context, _ api.ListWebhooksRequestObject,
) (api.ListWebhooksResponseObject, error) {
	list, err := h.webhooks.List(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	out := api.ListWebhooks200JSONResponse{
		Webhooks: make([]api.Webhook, len(list)), Most: domain.MostWebhooks,
		Events: apihttp.Codes(text.KindWebhookEvent, domain.Events),
	}
	for i, w := range list {
		out.Webhooks[i] = webhookJSON(w)
	}
	return out, nil
}

// CreateWebhook adds one.
func (h *Handler) CreateWebhook(
	ctx context.Context, r api.CreateWebhookRequestObject,
) (api.CreateWebhookResponseObject, error) {
	id, err := h.webhooks.Create(ctx, identity.ActorFrom(ctx), r.Body.Url, r.Body.Events)
	if err != nil {
		return nil, err
	}
	made, tag, err := h.webhook(ctx, id)
	if err != nil {
		return nil, err
	}
	return api.CreateWebhook201JSONResponse{
		Body: made, Headers: api.CreateWebhook201ResponseHeaders{ETag: &tag},
	}, nil
}

// GetWebhook is one of them.
func (h *Handler) GetWebhook(
	ctx context.Context, r api.GetWebhookRequestObject,
) (api.GetWebhookResponseObject, error) {
	now, tag, err := h.webhook(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetWebhook200JSONResponse{Body: now, Headers: api.GetWebhook200ResponseHeaders{ETag: &tag}}, nil
}

// UpdateWebhook changes where it is or what it is told of, and answers with what it became.
func (h *Handler) UpdateWebhook(
	ctx context.Context, r api.UpdateWebhookRequestObject,
) (api.UpdateWebhookResponseObject, error) {
	expected := versions.Parse(database.OrZero(r.Params.IfMatch))
	err := h.webhooks.Update(ctx, identity.ActorFrom(ctx), r.Id, expected, app.Change{
		URL: r.Body.Url, Events: r.Body.Events,
	})
	if errors.Is(err, versions.ErrMismatch) {
		return h.changedSince(ctx, r.Id)
	}
	if err != nil {
		return nil, err
	}
	now, tag, err := h.webhook(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.UpdateWebhook200JSONResponse{Body: now, Headers: api.UpdateWebhook200ResponseHeaders{ETag: &tag}}, nil
}

// changedSince answers a change made from a copy that is no longer current with the
// webhook as it is now.
func (h *Handler) changedSince(ctx context.Context, id uuid.UUID) (api.UpdateWebhookResponseObject, error) {
	now, tag, err := h.webhook(ctx, id)
	if err != nil {
		return nil, err
	}
	var out api.UpdateWebhook412JSONResponse
	out.Body.Error, out.Body.Current, out.Headers.ETag = apihttp.Mismatch(ctx).Error, now, &tag
	return out, nil
}

// webhook is one of the company's as it is now, and its ETag. They are few enough to be
// read together.
func (h *Handler) webhook(ctx context.Context, id uuid.UUID) (api.Webhook, string, error) {
	list, err := h.webhooks.List(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return api.Webhook{}, "", err
	}
	i := slices.IndexFunc(list, func(w domain.Listed) bool { return w.ID == id })
	if i < 0 {
		return api.Webhook{}, "", domain.ErrNoWebhook
	}
	return webhookJSON(list[i]), versions.Tag(list[i].Version), nil
}

func webhookJSON(w domain.Listed) api.Webhook {
	turn := "pause"
	if !w.Active {
		turn = "resume"
	}
	return api.Webhook{
		Id: w.ID, Url: w.URL, Events: apihttp.Codes(text.KindWebhookEvent, w.Events), Active: w.Active,
		CreatedAt: w.CreatedAt.UTC(), LastDeliveredAt: apihttp.UTC(w.LastDeliveredAt),
		FailedThisWeek: w.FailedThisWeek, Actions: []string{"edit", "test", turn, "delete"},
	}
}

// DeleteWebhook removes one.
func (h *Handler) DeleteWebhook(
	ctx context.Context, r api.DeleteWebhookRequestObject,
) (api.DeleteWebhookResponseObject, error) {
	if err := h.webhooks.Delete(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.DeleteWebhook200JSONResponse{OKJSONResponse: done}, nil
}

// PauseWebhook keeps its messages waiting for it.
func (h *Handler) PauseWebhook(
	ctx context.Context, r api.PauseWebhookRequestObject,
) (api.PauseWebhookResponseObject, error) {
	if err := h.webhooks.Pause(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.PauseWebhook200JSONResponse{OKJSONResponse: done}, nil
}

// ResumeWebhook sends to it again.
func (h *Handler) ResumeWebhook(
	ctx context.Context, r api.ResumeWebhookRequestObject,
) (api.ResumeWebhookResponseObject, error) {
	if err := h.webhooks.Resume(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.ResumeWebhook200JSONResponse{OKJSONResponse: done}, nil
}

// GetWebhookSecret is what its messages are signed with.
func (h *Handler) GetWebhookSecret(
	ctx context.Context, r api.GetWebhookSecretRequestObject,
) (api.GetWebhookSecretResponseObject, error) {
	w, err := h.webhooks.Get(ctx, identity.PrincipalFrom(ctx).TenantID, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetWebhookSecret200JSONResponse{Secret: w.Secret}, nil
}

// RollWebhookSecret has them signed with another.
func (h *Handler) RollWebhookSecret(
	ctx context.Context, r api.RollWebhookSecretRequestObject,
) (api.RollWebhookSecretResponseObject, error) {
	secret, err := h.webhooks.RollSecret(ctx, identity.ActorFrom(ctx), r.Id)
	if err != nil {
		return nil, err
	}
	return api.RollWebhookSecret200JSONResponse{Secret: secret}, nil
}
