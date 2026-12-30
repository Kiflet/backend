package http

import (
	"context"
	"net/http"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// ListApiKeys is the company's keys, and where the API that they open is.
func (h *Handler) ListApiKeys( //nolint:revive // as the generated interface has it
	ctx context.Context, _ api.ListApiKeysRequestObject,
) (api.ListApiKeysResponseObject, error) {
	list, err := h.keys.List(ctx, identity.PrincipalFrom(ctx).TenantID)
	if err != nil {
		return nil, err
	}
	base := h.site + "/api/v1"
	out := api.ListApiKeys200JSONResponse{
		Keys: make([]api.ApiKey, len(list)), Most: domain.MostKeys,
		BaseUrl: base, SpecificationUrl: base + "/openapi.json",
	}
	for i, k := range list {
		out.Keys[i] = keyJSON(k)
	}
	return out, nil
}

// CreateApiKey makes a key.
func (h *Handler) CreateApiKey( //nolint:revive // as the generated interface has it
	ctx context.Context, r api.CreateApiKeyRequestObject,
) (api.CreateApiKeyResponseObject, error) {
	secret, made, err := h.keys.Create(ctx, identity.ActorFrom(ctx), r.Body.Name)
	if err != nil {
		return nil, err
	}
	return keyMade{api.ApiKeyMade{ApiKey: keyJSON(made), Secret: &secret}}, nil
}

// keyMade is the answer with a key just made. The key itself is shown this once, so what a
// replay is answered with, which is kept for a day, is without it.
type keyMade struct{ api.ApiKeyMade }

// VisitCreateApiKeyResponse writes it.
//
//nolint:revive // as the generated interface has it
func (k keyMade) VisitCreateApiKeyResponse(w http.ResponseWriter) error {
	kept := k.ApiKeyMade
	kept.Secret = nil
	apihttp.KeepForReplays(w, kept)
	apihttp.WriteJSON(w, http.StatusCreated, k.ApiKeyMade)
	return nil
}

// RevokeApiKey stops a key working.
func (h *Handler) RevokeApiKey( //nolint:revive // as the generated interface has it
	ctx context.Context, r api.RevokeApiKeyRequestObject,
) (api.RevokeApiKeyResponseObject, error) {
	if err := h.keys.Revoke(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.RevokeApiKey200JSONResponse{OKJSONResponse: done}, nil
}

// done is the answer to what has nothing else to say.
var done = api.OKJSONResponse{Ok: true}

func keyJSON(k domain.Key) api.ApiKey {
	out := api.ApiKey{
		Id: k.ID, Name: k.Name, Prefix: k.Prefix, CreatedAt: k.CreatedAt.UTC(),
		LastUsedAt: apihttp.UTC(k.LastUsedAt), RevokedAt: apihttp.UTC(k.RevokedAt), Actions: []string{},
	}
	if k.RevokedAt == nil {
		out.Actions = append(out.Actions, "revoke")
	}
	return out
}
