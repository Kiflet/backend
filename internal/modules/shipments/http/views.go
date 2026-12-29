package http

import (
	"context"
	"net/url"
	"strings"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// ListViews is the caller's saved views of the list of loads.
func (h *Handler) ListViews(ctx context.Context, _ api.ListViewsRequestObject) (api.ListViewsResponseObject, error) {
	saved, err := h.views.List(ctx, identity.ActorFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := api.ListViews200JSONResponse{Views: make([]api.SavedView, len(saved))}
	for i, v := range saved {
		out.Views[i] = viewOf(v)
	}
	return out, nil
}

func viewOf(v app.View) api.SavedView { return api.SavedView{Id: v.ID, Name: v.Name, Query: v.Query} }

// SaveView saves a view for the caller.
func (h *Handler) SaveView(ctx context.Context, r api.SaveViewRequestObject) (api.SaveViewResponseObject, error) {
	query, err := url.ParseQuery(strings.TrimPrefix(r.Body.Query, "?"))
	if err != nil {
		return nil, apperror.Invalid("query", "Send the page's query string.")
	}
	saved, err := h.views.Save(ctx, identity.ActorFrom(ctx), r.Body.Name, filterIn(query))
	if err != nil {
		return nil, err
	}
	return api.SaveView201JSONResponse(viewOf(saved)), nil
}

// DeleteView removes one of the caller's views.
func (h *Handler) DeleteView(ctx context.Context, r api.DeleteViewRequestObject) (api.DeleteViewResponseObject, error) {
	if err := h.views.Remove(ctx, identity.ActorFrom(ctx), r.Id); err != nil {
		return nil, err
	}
	return api.DeleteView200JSONResponse{OKJSONResponse: api.OKJSONResponse{Ok: true}}, nil
}

// filterParams are the parameters of the list that make up a view of it: all but
// the page.
var filterParams = []string{
	"tab", "q", "status", "driver", "vehicle", "priority", "origin", "destination", "from", "to", "sort",
}

// filterIn is what a view keeps of the list's query string.
func filterIn(query url.Values) string {
	kept := url.Values{}
	for _, name := range filterParams {
		for _, value := range query[name] {
			if value = strings.TrimSpace(value); value != "" {
				kept.Add(name, value)
			}
		}
	}
	return kept.Encode()
}
