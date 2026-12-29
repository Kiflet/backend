package http

import (
	"context"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
)

// ListAudit is who did what in the caller's company.
func (h *Handler) ListAudit(
	ctx context.Context, r api.ListAuditRequestObject,
) (api.ListAuditResponseObject, error) {
	after, err := placeAt(r.Params.After)
	if err != nil {
		return nil, err
	}
	page, err := h.log.Company(ctx, identity.ActorFrom(ctx), after)
	if err != nil {
		return nil, err
	}
	out := api.ListAudit200JSONResponse{Entries: make([]api.AuditEntry, len(page.Records)), Next: cursor(page.Next)}
	for i, r := range page.Records {
		e := entry(r)
		if who, ok := page.People[r.UserID]; ok {
			e.Who = &who.Name
		}
		e.Subject = companySubject(r, page.People)
		out.Entries[i] = e
	}
	return out, nil
}

// entry is an action recorded, but for the names of who did it and what it was
// done to.
func entry(r audit.Record) api.AuditEntry {
	out := api.AuditEntry{
		Id:      r.ID,
		At:      r.At.UTC(),
		Action:  words(r.Action),
		Ip:      r.IP,
		Changes: []api.AuditChange{},
	}
	for _, c := range domain.Changes(r.OldValue, r.NewValue) {
		change := api.AuditChange{Field: c.Field, To: c.To}
		if c.From != "" {
			change.From = &c.From
		}
		out.Changes = append(out.Changes, change)
	}
	return out
}

func words(a audit.Action) api.CodeLabel {
	return api.CodeLabel{Code: string(a), Label: a.Words()}
}

// companySubject is what an action was done to, for the company's own people:
// a person is one of the staff or a driver, which have pages of their own.
func companySubject(r audit.Record, people map[uuid.UUID]identity.Person) *api.AuditSubject {
	if r.EntityID == uuid.Nil {
		return nil
	}
	out := &api.AuditSubject{Type: r.EntityType, Id: r.EntityID}
	if r.EntityType != audit.OnPerson {
		return out
	}
	out.Type = "staff"
	if who, ok := people[r.EntityID]; ok {
		out.Name = &who.Name
		if who.IsDriver() {
			out.Type = "driver"
		}
	}
	return out
}
