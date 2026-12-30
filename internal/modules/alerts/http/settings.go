package http

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// GetAlertRules is when the company is alerted.
func (h *Handler) GetAlertRules(
	ctx context.Context, _ api.GetAlertRulesRequestObject,
) (api.GetAlertRulesResponseObject, error) {
	rules, tag, err := h.rules(ctx)
	if err != nil {
		return nil, err
	}
	return api.GetAlertRules200JSONResponse{
		Body: rules, Headers: api.GetAlertRules200ResponseHeaders{ETag: &tag},
	}, nil
}

// SetAlertRules changes it, and answers with what it became.
func (h *Handler) SetAlertRules(
	ctx context.Context, r api.SetAlertRulesRequestObject,
) (api.SetAlertRulesResponseObject, error) {
	expected, in := versions.Parse(database.OrZero(r.Params.IfMatch)), *r.Body
	err := h.settings.SetRules(ctx, identity.ActorFrom(ctx), expected, domain.Rules{
		ProblemsOn: in.ProblemsOn, LateOn: in.LateOn, LateMinutes: in.LateMinutes,
		OfflineOn: in.OfflineOn, OfflineMinutes: in.OfflineMinutes,
		StopOn: in.StopOn, StopMinutes: in.StopMinutes, RouteOn: in.RouteOn, RouteKm: in.RouteKm,
	})
	if errors.Is(err, versions.ErrMismatch) {
		return h.changedSince(ctx)
	}
	if err != nil {
		return nil, err
	}
	rules, tag, err := h.rules(ctx)
	if err != nil {
		return nil, err
	}
	return api.SetAlertRules200JSONResponse{
		Body: rules, Headers: api.SetAlertRules200ResponseHeaders{ETag: &tag},
	}, nil
}

// changedSince answers a change made from a copy that is no longer current with the rules
// as they are now.
func (h *Handler) changedSince(ctx context.Context) (api.SetAlertRulesResponseObject, error) {
	rules, tag, err := h.rules(ctx)
	if err != nil {
		return nil, err
	}
	var out api.SetAlertRules412JSONResponse
	out.Body.Error, out.Body.Current, out.Headers.ETag = apihttp.Mismatch(ctx).Error, rules, &tag
	return out, nil
}

// rules are the company's as they are now, and their ETag.
func (h *Handler) rules(ctx context.Context) (api.AlertRules, string, error) {
	caller := identity.PrincipalFrom(ctx)
	r, version, err := h.settings.Rules(ctx, caller.TenantID)
	if err != nil {
		return api.AlertRules{}, "", err
	}
	out := api.AlertRules{
		ProblemsOn: r.ProblemsOn, LateOn: r.LateOn, LateMinutes: r.LateMinutes,
		OfflineOn: r.OfflineOn, OfflineMinutes: r.OfflineMinutes,
		StopOn: r.StopOn, StopMinutes: r.StopMinutes, RouteOn: r.RouteOn, RouteKm: r.RouteKm,
		Limits: make([]api.AlertRuleLimit, len(domain.Limits)), Actions: []string{},
	}
	for i, l := range domain.Limits {
		out.Limits[i] = api.AlertRuleLimit{Field: l.Field, Min: l.Min, Max: l.Max}
	}
	if caller.CanManageCompany() {
		out.Actions = append(out.Actions, "edit")
	}
	return out, versions.Tag(version), nil
}

// GetAlertRecipients is who of the office gets alerts by email and SMS.
func (h *Handler) GetAlertRecipients(
	ctx context.Context, _ api.GetAlertRecipientsRequestObject,
) (api.GetAlertRecipientsResponseObject, error) {
	out, err := h.recipients(ctx, identity.PrincipalFrom(ctx).TenantID)
	return api.GetAlertRecipients200JSONResponse(out), err
}

// SetAlertRecipients changes who does, and answers with everyone.
func (h *Handler) SetAlertRecipients(
	ctx context.Context, r api.SetAlertRecipientsRequestObject,
) (api.SetAlertRecipientsResponseObject, error) {
	by, changes := identity.ActorFrom(ctx), make([]domain.RecipientChange, len(r.Body.People))
	for i, p := range r.Body.People {
		changes[i] = domain.RecipientChange{
			ID: p.Id, Email: database.OrZero(p.Emails), Texts: database.OrZero(p.Texts),
		}
	}
	if err := h.settings.SetRecipients(ctx, by, changes); err != nil {
		return nil, err
	}
	out, err := h.recipients(ctx, by.TenantID)
	return api.SetAlertRecipients200JSONResponse(out), err
}

func (h *Handler) recipients(ctx context.Context, tenantID uuid.UUID) (api.AlertRecipients, error) {
	people, err := h.settings.Recipients(ctx, tenantID)
	if err != nil {
		return api.AlertRecipients{}, err
	}
	out := api.AlertRecipients{
		People:  make([]api.AlertRecipient, len(people)),
		Choices: apihttp.Codes(text.KindAlertChannel, domain.Choices),
	}
	for i, p := range people {
		out.People[i] = api.AlertRecipient{
			Id: p.ID, Name: p.Name, Role: apihttp.Code(text.KindRole, p.Role),
			Emails: apihttp.Code(text.KindAlertChannel, p.Email), Texts: apihttp.Code(text.KindAlertChannel, p.Texts),
			EmailConfirmed: p.EmailConfirmed, HasPhone: p.HasPhone,
		}
	}
	return out, nil
}

// GetAlertEmails is which alerts are emailed to the caller.
func (h *Handler) GetAlertEmails(
	ctx context.Context, _ api.GetAlertEmailsRequestObject,
) (api.GetAlertEmailsResponseObject, error) {
	types, err := h.settings.Emailed(ctx, identity.ActorFrom(ctx))
	return api.GetAlertEmails200JSONResponse(emailed(types)), err
}

// SetAlertEmails chooses which ones are.
func (h *Handler) SetAlertEmails(
	ctx context.Context, r api.SetAlertEmailsRequestObject,
) (api.SetAlertEmailsResponseObject, error) {
	types, err := h.settings.SetEmailed(ctx, identity.ActorFrom(ctx), r.Body.Codes)
	return api.SetAlertEmails200JSONResponse(emailed(types)), err
}

// emailed is every alert there is, and whether it is among types.
func emailed(types []string) api.AlertEmails {
	out := api.AlertEmails{Alerts: make([]api.AlertEmail, len(domain.Types))}
	for i, t := range domain.Types {
		out.Alerts[i] = api.AlertEmail{Code: t, Label: domain.Title(t), Emailed: slices.Contains(types, t)}
	}
	return out
}
