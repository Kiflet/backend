package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the alerts page and of the company's settings: the
// profile and the texts, the API keys, the webhooks, the text messages and
// the data export, for Kiflet/web (docs/migration.md, phase 4, wave 7).

func (s *Server) mountSettingsAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.Get("/alerts", s.apiAlerts)
		r.Post("/alerts/read", s.apiAlertsRead)
		r.Post("/alerts/{id}/resolve", s.apiAlertResolve)
		r.Get("/alert-rules", s.apiAlertRules)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*service.Principal).CanManageCompany))
			r.Put("/alert-rules", s.apiSetAlertRules)
			r.Get("/alert-recipients", s.apiAlertRecipients)
			r.Put("/alert-recipients", s.apiSetAlertRecipients)

			r.Get("/settings", s.apiSettings)
			r.Patch("/settings", s.apiUpdateSettings)
			r.Post("/export", s.apiExport)

			r.Get("/api-keys", s.apiKeys)
			r.Post("/api-keys", asStaff(s.idempotent(s.apiCreateKey)))
			r.Post("/api-keys/{id}/revoke", s.apiRevokeKey)

			r.Get("/webhooks", s.apiWebhooks)
			r.Post("/webhooks", asStaff(s.idempotent(s.apiCreateWebhook)))
			r.Get("/webhooks/{id}", s.apiWebhook)
			r.Patch("/webhooks/{id}", s.apiUpdateWebhook)
			r.Delete("/webhooks/{id}", s.ofWebhook(s.svc.Webhooks.DeleteEndpoint))
			r.Get("/webhooks/{id}/secret", s.apiWebhookSecret)
			r.Post("/webhooks/{id}/secret", s.apiRollWebhookSecret)
			r.Post("/webhooks/{id}/test", s.testWebhook())
			r.Post("/webhooks/{id}/pause", s.webhookActive(false))
			r.Post("/webhooks/{id}/resume", s.webhookActive(true))
			r.Get("/webhooks/{id}/deliveries", s.apiWebhookDeliveries)
			r.Post("/webhooks/{id}/deliveries/{delivery}/resend", s.apiResendWebhook)

			r.Get("/sms", s.apiSMS)
			r.Post("/sms/simulate", s.apiSimulateSMS)
		})
	})
}

// ---------------------------------------------------------------------------
// Alerts
// ---------------------------------------------------------------------------

func (s *Server) apiAlerts(w http.ResponseWriter, r *http.Request) {
	out, err := s.alertsPage(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// alertTabs are the tabs of the alerts page.
var alertTabs = []string{"open", "resolved", "all"}

func (s *Server) alertsPage(r *http.Request) (*api.AlertList, error) {
	tab, err := askedTab(r, alertTabs)
	if err != nil {
		return nil, err
	}
	q, filter := r.URL.Query(), service.AlertFilter{}
	for name, codes := range map[string][]string{"type": service.AlertTypes, "severity": service.AlertSeverities} {
		if v := q.Get(name); v != "" && !slices.Contains(codes, v) {
			return nil, &service.Error{Kind: service.KindInvalid, Field: name, Message: "There are no alerts of that " + name + "."}
		}
	}
	filter.Type = q.Get("type")
	if v := q.Get("severity"); v != "" {
		filter.Severities = []string{v}
	}
	of := func(tab string) service.AlertFilter {
		f := filter
		switch tab {
		case "open":
			f.OpenOnly = true
		case "resolved":
			f.ResolvedSince = s.svc.Alerts.TodayStart()
		}
		return f
	}
	company, counts := principal(r).TenantID, map[string]int{}
	for _, t := range alertTabs {
		n, err := s.svc.Alerts.Count(r.Context(), company, of(t))
		if err != nil {
			return nil, err
		}
		counts[t] = int(n)
	}
	f := of(tab)
	f.Page, f.PerPage = askedPage(r)
	alerts, total, err := s.svc.Alerts.List(r.Context(), company, f)
	if err != nil {
		return nil, err
	}
	out := &api.AlertList{
		Tabs: tabs(text.KindAlertTab, alertTabs, counts), Alerts: make([]api.Alert, len(alerts)), Page: f.Page, PerPage: f.PerPage, Total: int(total),
		Types: officeCodes(text.KindAlert, service.AlertTypes), Severities: officeCodes(text.KindSeverity, service.AlertSeverities),
	}
	for i, a := range alerts {
		out.Alerts[i] = alertJSON(a)
	}
	return out, nil
}

func (s *Server) apiAlertsRead(w http.ResponseWriter, r *http.Request) {
	s.done(w, r, s.svc.Alerts.MarkSeen(r.Context(), principal(r)))
}

func (s *Server) apiAlertResolve(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.AlertResolve
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.done(w, r, s.svc.Alerts.Acknowledge(r.Context(), principal(r), id, deref(in.Note)))
}

func (s *Server) alertRules(r *http.Request) (int32, any, error) {
	p := principal(r)
	rules, version, err := s.svc.Alerts.Rules(r.Context(), p.TenantID)
	out := api.AlertRules{
		ProblemsOn: rules.ProblemsOn, LateOn: rules.LateOn, LateMinutes: rules.LateMinutes, OfflineOn: rules.OfflineOn, OfflineMinutes: rules.OfflineMinutes,
		StopOn: rules.StopOn, StopMinutes: rules.StopMinutes, RouteOn: rules.RouteOn, RouteKm: rules.RouteKm,
		Limits: make([]api.AlertRuleLimit, len(service.AlertRuleLimits)), Actions: []string{},
	}
	for i, l := range service.AlertRuleLimits {
		out.Limits[i] = api.AlertRuleLimit{Field: l.Field, Min: l.Min, Max: l.Max}
	}
	if p.CanManageCompany() {
		out.Actions = append(out.Actions, "edit")
	}
	return version, out, err
}

// writeCurrent answers with a record of the company's as it is now.
func (s *Server) writeCurrent(w http.ResponseWriter, r *http.Request, current func(*http.Request) (int32, any, error)) {
	version, now, err := current(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeVersioned(w, http.StatusOK, version, now)
}

func (s *Server) apiAlertRules(w http.ResponseWriter, r *http.Request) {
	s.writeCurrent(w, r, s.alertRules)
}

func (s *Server) apiSetAlertRules(w http.ResponseWriter, r *http.Request) {
	var in api.AlertRulesChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	err := s.svc.Alerts.SetRules(ifMatch(r), principal(r), service.AlertRules{
		ProblemsOn: in.ProblemsOn, LateOn: in.LateOn, LateMinutes: in.LateMinutes, OfflineOn: in.OfflineOn, OfflineMinutes: in.OfflineMinutes,
		StopOn: in.StopOn, StopMinutes: in.StopMinutes, RouteOn: in.RouteOn, RouteKm: in.RouteKm,
	}, clientInfo(r))
	if err != nil {
		s.changeRefused(w, r, err, func() (int32, any, error) { return s.alertRules(r) })
		return
	}
	s.writeCurrent(w, r, s.alertRules)
}

func (s *Server) apiAlertRecipients(w http.ResponseWriter, r *http.Request) {
	people, err := s.alertRecipientList(r)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.AlertRecipients{
		People:  make([]api.AlertRecipient, len(people)),
		Choices: officeCodes(text.KindAlertChannel, []string{service.ChannelAll, service.ChannelProblems, service.ChannelNone}),
	}
	for i, p := range people {
		out.People[i] = api.AlertRecipient{
			Id: p.User.ID.Bytes, Name: p.User.FullName, Role: officeCode(text.KindRole, p.User.Role),
			Emails: officeCode(text.KindAlertChannel, p.Email), Texts: officeCode(text.KindAlertChannel, p.SMS),
			EmailConfirmed: p.User.EmailVerifiedAt.Valid, HasPhone: p.User.Phone != nil,
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiSetAlertRecipients(w http.ResponseWriter, r *http.Request) {
	var in api.AlertRecipientsChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	people := make([]service.Recipient, len(in.People))
	for i, p := range in.People {
		people[i] = service.Recipient{UserID: pgtype.UUID{Bytes: p.Id, Valid: true}, Email: deref(p.Emails), SMS: deref(p.Texts)}
	}
	if err := s.svc.Alerts.SetRecipients(r.Context(), principal(r), people, clientInfo(r)); err != nil {
		s.apiError(w, r, renameFields(err, map[string]string{"sms": "texts"}))
		return
	}
	s.apiAlertRecipients(w, r)
}

// ---------------------------------------------------------------------------
// The company's settings and its data
// ---------------------------------------------------------------------------

func (s *Server) companySettings(r *http.Request) (int32, any, error) {
	t, err := s.svc.Tenants.Get(r.Context(), principal(r).TenantID)
	if err != nil {
		return 0, nil, err
	}
	out := api.CompanySettings{
		Name: t.Name, Tin: t.Tin, ContactPhone: t.ContactPhone, ContactEmail: t.ContactEmail, RegionCity: t.RegionCity,
		SmsOnCreated: t.SmsOnCreated, SmsOnDispatched: t.SmsOnDispatched, SmsOnDelayed: t.SmsOnDelayed,
		SmsOnArrived: t.SmsOnArrived, SmsOnDelivered: t.SmsOnDelivered, SmsOnCancelled: t.SmsOnCancelled,
		CustomerLanguage: t.CustomerLanguage, SmsDriverOnAssign: t.SmsDriverOnAssign, MaxActivePerDriver: int(t.MaxActivePerDriver), AlertOnDelivery: t.AlertOnDelivery,
		Languages: []api.LanguageOption{}, Previews: []api.TextPreview{}, Towns: townOptions(),
		Plan: api.CodeLabel{Code: t.Plan, Label: model.PlanName(t.Plan)}, DriverAppUrl: s.cfg.PublicURL + "/driver", KeptDays: int(s.svc.Data.RetainShipments().Hours() / 24),
	}
	for _, l := range text.Languages {
		out.Languages = append(out.Languages, api.LanguageOption{Code: l.Code, Name: l.Name})
	}
	for _, p := range s.svc.Tenants.SMSPreviews(t) {
		out.Previews = append(out.Previews, api.TextPreview{Text: officeCode(text.KindCustomerText, p.Text), Language: p.Lang, Body: p.Body, Characters: p.Chars, Parts: int(p.Parts)})
	}
	return t.Version, out, nil
}

// townOptions are the towns a form offers.
func townOptions() []api.TownOption {
	out := []api.TownOption{}
	for _, p := range geo.Places() {
		out = append(out, api.TownOption{Name: p.Name, OtherNames: geo.OtherNames(p.Name), Region: p.Region, Lat: p.Lat, Lng: p.Lng})
	}
	return out
}

func (s *Server) apiSettings(w http.ResponseWriter, r *http.Request) {
	s.writeCurrent(w, r, s.companySettings)
}

func (s *Server) apiUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var in api.CompanySettingsChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	_, err := s.svc.Tenants.UpdateSettings(ifMatch(r), principal(r), func(c *service.SettingsInput) {
		setIf(&c.Name, in.Name)
		setIf(&c.TIN, in.Tin)
		setIf(&c.ContactPhone, in.ContactPhone)
		setIf(&c.ContactEmail, in.ContactEmail)
		setIf(&c.RegionCity, in.RegionCity)
		setIf(&c.CustomerLanguage, in.CustomerLanguage)
		setIf(&c.MaxActivePerDriver, in.MaxActivePerDriver)
		setIf(&c.SMSOnCreated, in.SmsOnCreated)
		setIf(&c.SMSOnDispatched, in.SmsOnDispatched)
		setIf(&c.SMSOnDelayed, in.SmsOnDelayed)
		setIf(&c.SMSOnArrived, in.SmsOnArrived)
		setIf(&c.SMSOnDelivered, in.SmsOnDelivered)
		setIf(&c.SMSOnCancelled, in.SmsOnCancelled)
		setIf(&c.SMSDriverOnAssign, in.SmsDriverOnAssign)
		setIf(&c.AlertOnDelivery, in.AlertOnDelivery)
	}, clientInfo(r))
	if err != nil {
		s.changeRefused(w, r, err, func() (int32, any, error) { return s.companySettings(r) })
		return
	}
	s.writeCurrent(w, r, s.companySettings)
}

// setIf changes a field a request names.
func setIf[T any](to, v *T) {
	if v != nil {
		*to = *v
	}
}

func (s *Server) apiExport(w http.ResponseWriter, r *http.Request) {
	ex, err := s.svc.Data.Export(r.Context(), principal(r), clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.sendExport(w, r, ex)
}

// ---------------------------------------------------------------------------
// The API keys
// ---------------------------------------------------------------------------

func apiKeyJSON(k db.ApiKey) api.ApiKey {
	out := api.ApiKey{Id: k.ID.Bytes, Name: k.Name, Prefix: k.Prefix, CreatedAt: k.CreatedAt.Time.UTC(), LastUsedAt: utcSet(k.LastUsedAt.Time), RevokedAt: utcSet(k.RevokedAt.Time), Actions: []string{}}
	if !k.RevokedAt.Valid {
		out.Actions = append(out.Actions, "revoke")
	}
	return out
}

func (s *Server) apiKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.svc.API.Keys(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	base := s.cfg.PublicURL + "/api/v1"
	out := api.ApiKeys{Keys: make([]api.ApiKey, len(keys)), Most: service.MaxAPIKeys, BaseUrl: base, SpecificationUrl: base + "/openapi.json"}
	for i, k := range keys {
		out.Keys[i] = apiKeyJSON(k)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiCreateKey(w http.ResponseWriter, r *http.Request) {
	var in api.NewApiKey
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	secret, k, err := s.svc.API.CreateKey(r.Context(), principal(r), in.Name, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.ApiKeyMade{ApiKey: apiKeyJSON(k)}
	keepForReplays(w, out) // without the key, which isn't kept anywhere
	out.Secret = &secret
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) apiRevokeKey(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.done(w, r, s.svc.API.RevokeKey(r.Context(), principal(r), id, clientInfo(r)))
}

// ---------------------------------------------------------------------------
// The webhooks
// ---------------------------------------------------------------------------

func webhookJSON(e db.ListWebhookEndpointsRow) api.Webhook {
	out := api.Webhook{
		Id: e.ID.Bytes, Url: e.Url, Events: officeCodes(text.KindWebhookEvent, e.Events), Active: e.Active, CreatedAt: e.CreatedAt.Time.UTC(),
		LastDeliveredAt: utcSet(e.LastDeliveredAt.Time), FailedThisWeek: int(e.FailedWeek), Actions: []string{"edit", "test", "pause", "delete"},
	}
	if !e.Active {
		out.Actions[2] = "resume"
	}
	return out
}

func (s *Server) apiWebhooks(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.Webhooks.Endpoints(r.Context(), principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.Webhooks{Webhooks: make([]api.Webhook, len(list)), Events: officeCodes(text.KindWebhookEvent, service.WebhookEvents), Most: service.MaxWebhookEndpoints}
	for i, e := range list {
		out.Webhooks[i] = webhookJSON(e)
	}
	writeJSON(w, http.StatusOK, out)
}

// webhook is one of the company's webhooks, which are few enough to be
// read together.
func (s *Server) webhook(r *http.Request, id pgtype.UUID) (int32, any, error) {
	list, err := s.svc.Webhooks.Endpoints(r.Context(), principal(r).TenantID)
	if err != nil {
		return 0, nil, err
	}
	for _, e := range list {
		if e.ID == id {
			return e.Version, webhookJSON(e), nil
		}
	}
	return 0, nil, &service.Error{Kind: service.KindNotFound, Message: "That webhook doesn't exist."}
}

func (s *Server) apiCreateWebhook(w http.ResponseWriter, r *http.Request) {
	var in api.NewWebhook
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	e, err := s.svc.Webhooks.CreateEndpoint(r.Context(), principal(r), in.Url, in.Events, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeRecord(w, r, http.StatusCreated, e.ID, s.webhook)
}

func (s *Server) apiWebhook(w http.ResponseWriter, r *http.Request) { s.record(w, r, s.webhook) }

func (s *Server) apiUpdateWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.WebhookChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	_, err = s.svc.Webhooks.UpdateEndpoint(ifMatch(r), principal(r), id, func(rawURL *string, events *[]string) {
		setIf(rawURL, in.Url)
		setIf(events, in.Events)
	}, clientInfo(r))
	if err != nil {
		s.changeRefused(w, r, err, func() (int32, any, error) { return s.webhook(r, id) })
		return
	}
	s.writeRecord(w, r, http.StatusOK, id, s.webhook)
}

func (s *Server) apiWebhookSecret(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	e, err := s.svc.Webhooks.Endpoint(r.Context(), principal(r).TenantID, id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.WebhookSecret{Secret: e.Secret})
}

func (s *Server) apiRollWebhookSecret(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	if err := s.svc.Webhooks.RollSecret(r.Context(), principal(r), id, clientInfo(r)); err != nil {
		s.apiError(w, r, err)
		return
	}
	s.apiWebhookSecret(w, r)
}

// ofWebhook runs an action on the webhook the path names.
func (s *Server) ofWebhook(do func(context.Context, *service.Principal, pgtype.UUID, service.ClientInfo) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := pathID(r, "id")
		if err != nil {
			s.apiNotFound(w, r)
			return
		}
		s.done(w, r, do(r.Context(), principal(r), id, clientInfo(r)))
	}
}

func (s *Server) webhookActive(active bool) http.HandlerFunc {
	return s.ofWebhook(func(ctx context.Context, p *service.Principal, id pgtype.UUID, ci service.ClientInfo) error {
		return s.svc.Webhooks.SetActive(ctx, p, id, active, ci)
	})
}

func (s *Server) testWebhook() http.HandlerFunc {
	return s.ofWebhook(func(ctx context.Context, p *service.Principal, id pgtype.UUID, _ service.ClientInfo) error {
		return s.svc.Webhooks.SendTest(ctx, p, id)
	})
}

func (s *Server) apiWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	company := principal(r).TenantID
	e, err := s.svc.Webhooks.Endpoint(r.Context(), company, id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	page, perPage := askedPage(r)
	rows, more, err := s.svc.Webhooks.Deliveries(r.Context(), company, id, page, perPage)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.WebhookDeliveries{Deliveries: make([]api.WebhookDelivery, len(rows)), Page: page, PerPage: perPage, More: more}
	for i, d := range rows {
		out.Deliveries[i] = webhookDeliveryJSON(d, e.Active)
	}
	writeJSON(w, http.StatusOK, out)
}

func webhookDeliveryJSON(d db.ListWebhookDeliveriesRow, active bool) api.WebhookDelivery {
	state := service.WebhookState(d.Status, d.Attempts, active)
	out := api.WebhookDelivery{
		Id: d.ID.Bytes, MessageId: d.EventID.Bytes, Event: officeCode(text.KindWebhookEvent, d.EventType), At: d.CreatedAt.Time.UTC(),
		Status: officeCode(text.KindWebhookState, state), Attempts: int(d.Attempts), ResponseBody: d.ResponseBody, Error: d.LastError,
		ResponseStatus: intOf(d.ResponseStatus), TookMs: intOf(d.DurationMs), Payload: map[string]any{}, Actions: []string{},
	}
	if d.ShipmentID.Valid {
		out.Shipment = &api.ShipmentRef{Id: d.ShipmentID.Bytes, TrackingNumber: deref(d.TrackingNumber)}
	}
	if state == service.WebhookRetrying {
		out.NextAttemptAt = utcSet(d.NextAttemptAt.Time)
	}
	if state == service.WebhookSent || state == service.WebhookFailed {
		out.Actions = append(out.Actions, "resend")
	}
	_ = json.Unmarshal(d.Payload, &out.Payload) // the app wrote it
	return out
}

func (s *Server) apiResendWebhook(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	delivery, err := pathID(r, "delivery")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.done(w, r, s.svc.Webhooks.Resend(r.Context(), principal(r), id, delivery))
}

// ---------------------------------------------------------------------------
// The text messages
// ---------------------------------------------------------------------------

func (s *Server) apiSMS(w http.ResponseWriter, r *http.Request) {
	page, perPage := askedPage(r)
	rows, total, err := s.svc.SMS.Log(r.Context(), principal(r).TenantID, page, perPage)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.SmsLog{
		Messages: make([]api.SmsMessage, len(rows)), Page: page, PerPage: perPage, Total: int(total),
		ReportCodes: officeCodes(text.KindSMSCode, service.SMSCodes), CanSimulate: s.mockSMS,
	}
	if n := s.cfg.SMSNumber; n != "" {
		out.Number = &n
	}
	for i, m := range rows {
		msg := api.SmsMessage{
			Id: m.ID.Bytes, Incoming: m.Direction == "inbound", Phone: phone.Mask(m.Phone), Status: officeCode(text.KindSMSState, service.SMSState(m.Status, m.Delivery)),
			Error: m.LastError, Attempts: int(m.Attempts), Parts: int(m.Segments), At: m.CreatedAt.Time.UTC(),
		}
		if !m.Sensitive {
			msg.Body = &m.Body
		}
		if m.ShipmentID.Valid {
			msg.Shipment = &api.ShipmentRef{Id: m.ShipmentID.Bytes, TrackingNumber: deref(m.TrackingNumber)}
		}
		if deref(m.Delivery) == service.SMSDelivered {
			msg.DeliveredAt = utcSet(m.DeliveryAt.Time)
		}
		out.Messages[i] = msg
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiSimulateSMS(w http.ResponseWriter, r *http.Request) {
	if !s.mockSMS {
		s.apiNotFound(w, r)
		return
	}
	var in api.SmsSimulation
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	res, err := s.svc.SMS.Inbound(r.Context(), service.InboundSMS{From: in.From, Body: in.Body})
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.SmsSimulated{Outcome: res.Outcome, Detail: res.Detail}
	if res.Reply != "" {
		out.Reply = &res.Reply
	}
	writeJSON(w, http.StatusOK, out)
}

// alertRecipient is one member of staff as "who gets them" shows them.
type alertRecipient struct {
	User  db.User
	Email string // a service.Channel*
	SMS   string
}

func (s *Server) alertRecipientList(r *http.Request) ([]alertRecipient, error) {
	staff, err := s.svc.Users.Staff(r.Context(), principal(r).TenantID)
	if err != nil {
		return nil, err
	}
	var out []alertRecipient
	for _, u := range staff {
		if u.Role == model.RoleDriver || !u.IsActive || u.AnonymisedAt.Valid {
			continue
		}
		out = append(out, alertRecipient{User: u, Email: service.ChannelOf(u.AlertEmails), SMS: service.ChannelOf(u.AlertSms)})
	}
	return out, nil
}
