package http

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/audit/app"
	"github.com/kiflet/backend/internal/modules/audit/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// ListPlatformAudit is every company's log, for the platform's operator.
func (h *Handler) ListPlatformAudit(
	ctx context.Context, r api.ListPlatformAuditRequestObject,
) (api.ListPlatformAuditResponseObject, error) {
	asked, err := h.filter(r.Params)
	if err != nil {
		return nil, err
	}
	page, err := h.log.Search(ctx, identity.ActorFrom(ctx), asked)
	if err != nil {
		return nil, err
	}
	out := api.ListPlatformAudit200JSONResponse{
		Entries: make([]api.PlatformAuditEntry, len(page.Records)), Next: cursor(page.Next),
	}
	for i, r := range page.Records {
		out.Entries[i] = operatorEntry(r, page)
	}
	for _, a := range domain.Actions() {
		out.Actions = append(out.Actions, words(a))
	}
	return out, nil
}

// filter is what of the log the operator asks for.
func (h *Handler) filter(p api.ListPlatformAuditParams) (audit.Filter, error) {
	out := audit.Filter{
		Action: audit.Action(database.OrZero(p.Action)), IP: strings.TrimSpace(database.OrZero(p.Ip)),
	}
	if company := database.OrZero(p.Company); company != "" {
		id, err := uuid.Parse(company)
		if err != nil {
			return out, apperror.Invalid("company", "Choose one of the companies.")
		}
		out.TenantID = id
	}
	var err error
	if out.Since, err = h.day("from", p.From); err != nil {
		return out, err
	}
	if out.Until, err = h.day("to", p.To); err != nil {
		return out, err
	}
	if !out.Until.IsZero() {
		out.Until = out.Until.AddDate(0, 0, 1) // the whole of the last day
	}
	out.After, err = placeAt(p.After)
	return out, err
}

// day is the start of a day asked for, and zero when none is.
func (h *Handler) day(field string, asked *string) (time.Time, error) {
	if asked == nil || *asked == "" {
		return time.Time{}, nil
	}
	day, err := time.ParseInLocation(time.DateOnly, *asked, h.zone)
	if err != nil {
		return time.Time{}, apperror.Invalid(field, "Write the day as 2026-11-20.")
	}
	return day, nil
}

// operatorEntry is an action with whose log it is in.
func operatorEntry(r audit.Record, page app.OperatorPage) api.PlatformAuditEntry {
	out := api.PlatformAuditEntry{Entry: entry(r)}
	if name, ok := page.Companies[r.TenantID]; ok {
		out.Company = &api.CompanyRef{Id: &r.TenantID, Name: name}
	}
	if name, ok := page.People[r.UserID]; ok {
		out.Entry.Who = &name
	}
	out.Entry.Subject = operatorSubject(r, page)
	return out
}

// operatorSubject is what an action was done to, for the operator.
func operatorSubject(r audit.Record, page app.OperatorPage) *api.AuditSubject {
	if r.EntityID == uuid.Nil {
		return nil
	}
	out := &api.AuditSubject{Type: r.EntityType, Id: r.EntityID}
	var name string
	switch r.EntityType {
	case audit.OnPerson:
		out.Type, name = "person", page.People[r.EntityID]
	case audit.OnCompany:
		out.Type, name = "company", page.Companies[r.EntityID]
		if name == "" {
			name = domain.NameIn(r.NewValue) // of one that was deleted
		}
	default:
	}
	out.Name = database.OrNull(name)
	return out
}
