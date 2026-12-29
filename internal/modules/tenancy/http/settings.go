package http

import (
	"context"
	"errors"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// GetSettings is the caller's company, and what the form for it offers.
func (h *Handler) GetSettings(
	ctx context.Context, _ api.GetSettingsRequestObject,
) (api.GetSettingsResponseObject, error) {
	company, err := h.companies.Settings(ctx, identity.ActorFrom(ctx))
	if err != nil {
		return nil, err
	}
	tag := versions.Tag(company.Version)
	return api.GetSettings200JSONResponse{
		Body: h.settings(company), Headers: api.GetSettings200ResponseHeaders{ETag: &tag},
	}, nil
}

// UpdateSettings changes it, and answers with what it became.
func (h *Handler) UpdateSettings(
	ctx context.Context, r api.UpdateSettingsRequestObject,
) (api.UpdateSettingsResponseObject, error) {
	by := identity.ActorFrom(ctx)
	company, err := h.companies.ChangeSettings(ctx, by, app.SettingsChange{
		Expected: versions.Parse(database.OrZero(r.Params.IfMatch)),
		Apply:    func(s *tenancy.Settings) { apply(*r.Body, s) },
	})
	if errors.Is(err, versions.ErrMismatch) {
		return h.changedSince(ctx, by)
	}
	if err != nil {
		return nil, err
	}
	tag := versions.Tag(company.Version)
	return api.UpdateSettings200JSONResponse{
		Body: h.settings(company), Headers: api.UpdateSettings200ResponseHeaders{ETag: &tag},
	}, nil
}

// changedSince answers a change made from a copy that is no longer current,
// with the settings as they are now.
func (h *Handler) changedSince(ctx context.Context, by identity.Actor) (api.UpdateSettingsResponseObject, error) {
	company, err := h.companies.Settings(ctx, by)
	if err != nil {
		return nil, err
	}
	tag := versions.Tag(company.Version)
	var out api.UpdateSettings412JSONResponse
	out.Body.Error, out.Body.Current, out.Headers.ETag = apihttp.Mismatch(ctx).Error, h.settings(company), &tag
	return out, nil
}

// apply makes a change to a company's settings: a field left out stays as it
// is.
func apply(c api.CompanySettingsChange, to *tenancy.Settings) {
	set(&to.Name, c.Name)
	set(&to.TIN, c.Tin)
	set(&to.ContactPhone, c.ContactPhone)
	set(&to.ContactEmail, c.ContactEmail)
	set(&to.RegionCity, c.RegionCity)
	set(&to.CustomerLanguage, c.CustomerLanguage)
	set(&to.MaxActivePerDriver, c.MaxActivePerDriver)
	set(&to.SMSOnCreated, c.SmsOnCreated)
	set(&to.SMSOnDispatched, c.SmsOnDispatched)
	set(&to.SMSOnDelayed, c.SmsOnDelayed)
	set(&to.SMSOnArrived, c.SmsOnArrived)
	set(&to.SMSOnDelivered, c.SmsOnDelivered)
	set(&to.SMSOnCancelled, c.SmsOnCancelled)
	set(&to.SMSDriverOnAssign, c.SmsDriverOnAssign)
	set(&to.AlertOnDelivery, c.AlertOnDelivery)
}

func set[T any](to, v *T) {
	if v != nil {
		*to = *v
	}
}

// settings is a company's settings page.
func (h *Handler) settings(c tenancy.Company) api.CompanySettings {
	out := api.CompanySettings{
		Name:               c.Name,
		Tin:                database.OrNull(c.TIN),
		ContactPhone:       database.OrNull(c.ContactPhone),
		ContactEmail:       database.OrNull(c.ContactEmail),
		RegionCity:         c.RegionCity,
		SmsOnCreated:       c.SMSOnCreated,
		SmsOnDispatched:    c.SMSOnDispatched,
		SmsOnDelayed:       c.SMSOnDelayed,
		SmsOnArrived:       c.SMSOnArrived,
		SmsOnDelivered:     c.SMSOnDelivered,
		SmsOnCancelled:     c.SMSOnCancelled,
		SmsDriverOnAssign:  c.SMSDriverOnAssign,
		AlertOnDelivery:    c.AlertOnDelivery,
		CustomerLanguage:   c.CustomerLanguage,
		MaxActivePerDriver: c.MaxActivePerDriver,
		Plan:               api.CodeLabel{Code: c.Plan, Label: h.planName(c.Plan)},
		DriverAppUrl:       h.driverApp,
		KeptDays:           h.keptDays,
		Languages:          make([]api.LanguageOption, len(text.Languages)),
		Previews:           []api.TextPreview{},
		Towns:              apihttp.Towns(),
	}
	for i, l := range text.Languages {
		out.Languages[i] = api.LanguageOption{Code: l.Code, Name: l.Name}
	}
	for _, p := range h.previews(c) {
		out.Previews = append(out.Previews, api.TextPreview{
			Text: apihttp.Code(text.KindCustomerText, p.Text), Language: p.Language, Body: p.Body,
			Characters: p.Characters, Parts: p.Parts,
		})
	}
	return out
}
