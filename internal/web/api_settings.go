package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the alerts page and of the company's settings: the
// profile and the texts, the API keys, the webhooks, the text messages and
// the data export, for Kiflet/web (docs/migration.md, phase 4, wave 7).

func (s *Server) mountSettingsAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.With(apihttp.ReadablePages).Get("/alerts", s.ops.ListAlerts)
		r.Post("/alerts/read", asStaff(s.ops.MarkAlertsRead))
		r.Post("/alerts/{id}/resolve", asStaff(s.ops.ResolveAlert))
		r.Get("/alert-rules", s.ops.GetAlertRules)

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*service.Principal).CanManageCompany))
			r.Put("/alert-rules", asStaff(s.ops.SetAlertRules))
			r.Get("/alert-recipients", s.ops.GetAlertRecipients)
			r.Put("/alert-recipients", asStaff(s.ops.SetAlertRecipients))

			r.Get("/settings", asStaff(s.ops.GetSettings))
			r.Patch("/settings", asStaff(s.ops.UpdateSettings))
			r.Post("/export", s.apiExport)

			r.Get("/api-keys", s.ops.ListApiKeys)
			r.Post("/api-keys", asStaff(s.replays.Once(s.ops.CreateApiKey)))
			r.Post("/api-keys/{id}/revoke", asStaff(s.ops.RevokeApiKey))

			r.Get("/webhooks", s.ops.ListWebhooks)
			r.Post("/webhooks", asStaff(s.replays.Once(s.ops.CreateWebhook)))
			r.Get("/webhooks/{id}", s.ops.GetWebhook)
			r.Patch("/webhooks/{id}", asStaff(s.ops.UpdateWebhook))
			r.Delete("/webhooks/{id}", asStaff(s.ops.DeleteWebhook))
			r.Get("/webhooks/{id}/secret", s.ops.GetWebhookSecret)
			r.Post("/webhooks/{id}/secret", asStaff(s.ops.RollWebhookSecret))
			r.Post("/webhooks/{id}/test", asStaff(s.ops.TestWebhook))
			r.Post("/webhooks/{id}/pause", asStaff(s.ops.PauseWebhook))
			r.Post("/webhooks/{id}/resume", asStaff(s.ops.ResumeWebhook))
			r.With(apihttp.ReadablePages).Get("/webhooks/{id}/deliveries", s.ops.ListWebhookDeliveries)
			r.Post("/webhooks/{id}/deliveries/{delivery}/resend", asStaff(s.ops.ResendWebhookDelivery))

			r.With(apihttp.ReadablePages).Get("/sms", s.ops.ListSms)
			r.Post("/sms/simulate", s.ops.SimulateSms)
		})
	})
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

// ---------------------------------------------------------------------------
// The company's data
// ---------------------------------------------------------------------------

func (s *Server) apiExport(w http.ResponseWriter, r *http.Request) {
	ex, err := s.svc.Data.Export(r.Context(), principal(r), clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.sendExport(w, r, ex)
}
