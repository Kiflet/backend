package server

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	reportshttp "github.com/kiflet/backend/internal/modules/reports/http"
	shipments "github.com/kiflet/backend/internal/modules/shipments/domain"
)

// staff lets in a company's own people, signed in to the dashboard with a password of
// their own.
func (s *Server) staff() chi.Middlewares {
	return chi.Middlewares{appOnly, s.requireSession, requireOwnPassword, requireCompany}
}

// admins lets in those of them who manage the company.
func (s *Server) admins() middleware {
	return s.requireRole((*identity.Principal).CanManageCompany)
}

// readable is r for a list whose page may be asked for with a link gone wrong.
func readable(r chi.Router) chi.Router { return r.With(apihttp.ReadablePages) }

// mountOffice adds the operations of the dashboard's pages.
func (s *Server) mountOffice(r chi.Router, l limits) {
	s.mountAccount(r, l)
	r.Group(func(r chi.Router) {
		r.Use(s.staff()...)
		s.mountOverview(r)
		s.mountLoads(r)
		s.mountFleet(r)
		s.mountAlerts(r)
		r.Group(func(r chi.Router) {
			r.Use(s.admins())
			s.mountTeam(r)
			s.mountSettings(r)
			s.mountBilling(r)
		})
	})
	r.Route("/shipments/{ref}", func(r chi.Router) {
		r.Use(s.staff()...)
		s.mountLoad(r)
	})
}

// mountAccount adds a person's own account and the questions a company asks Kiflet.
func (s *Server) mountAccount(r chi.Router, l limits) {
	ops, once := s.Operations, s.Replays.Once
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession)
		// What someone with a password they were given may do is choose
		// their own.
		r.With(l.signIn).Post("/me/password", ops.ChangePassword)
		r.Group(func(r chi.Router) {
			r.Use(requireOwnPassword)
			r.Patch("/me", ops.UpdateMe)
			r.Post("/me/verify-email", ops.ResendEmailVerification)
			r.Get("/me/sessions", ops.ListSessions)
			r.Post("/me/sessions/{id}/revoke", ops.RevokeSession)
			r.Post("/me/sessions/revoke-others", ops.RevokeOtherSessions)
			// Kiflet's operator answers any company's question; the rest is
			// for the company's own people.
			r.Get("/tickets/{id}", ops.GetTicket)
			r.Post("/tickets/{id}/reply", once(ops.ReplyToTicket))
			r.Post("/tickets/{id}/close", ops.CloseTicket)
		})
	})
	r.Group(func(r chi.Router) {
		r.Use(s.staff()...)
		r.Get("/me/alert-emails", ops.GetAlertEmails)
		r.Put("/me/alert-emails", ops.SetAlertEmails)
		r.Get("/support", ops.GetSupport)
		r.Get("/tickets", ops.ListTickets)
		r.Post("/tickets", once(ops.OpenTicket))
		r.Get("/audit", ops.ListAudit)
	})
}

// mountOverview adds what the office starts from: the overview, its map and the reports.
func (s *Server) mountOverview(r chi.Router) {
	ops := s.Operations
	r.Get("/overview", ops.GetOverview)
	r.Get("/map/fleet", ops.GetFleetMap)
	r.Get("/reports", reportshttp.Asked(ops.GetReport))
	r.Get("/reports.csv", reportshttp.Asked(ops.DownloadReport))
}

// mountLoads adds the shipments page, the booking form and the import. Booking
// one, editing it and its moves are the public API's operations, which take the
// dashboard's session too (requireCaller).
func (s *Server) mountLoads(r chi.Router) {
	ops := s.Operations
	readable(r).Get("/shipments/board", ops.GetShipmentBoard)
	r.Get("/shipments.csv", ops.DownloadShipments)
	r.Get("/shipments/filters", ops.GetShipmentFilters)
	r.Get("/shipments/options", ops.GetShipmentOptions)
	r.Get("/estimate", ops.GetEstimate)
	r.Post("/shipments/assign", ops.AssignShipments)

	file := r.With(bodyOf(shipments.MaxImportBytes))
	r.Get("/shipments/import", ops.GetImportGuide)
	r.Get("/shipments/import/template.csv", ops.DownloadImportTemplate)
	file.Post("/shipments/import", ops.CheckImport)
	file.Post("/shipments/import/confirm", s.Replays.Once(ops.ConfirmImport))

	r.Get("/views", ops.ListViews)
	r.Post("/views", ops.SaveView)
	r.Delete("/views/{id}", ops.DeleteView)
}

// mountLoad adds a shipment's page.
func (s *Server) mountLoad(r chi.Router) {
	ops, once := s.Operations, s.Replays.Once
	r.Get("/overview", ops.GetShipmentOverview)
	r.Get("/timeline", ops.GetShipmentTimeline)
	r.Get("/trail", ops.GetShipmentTrail)
	r.Get("/positions", ops.ListShipmentPositions)
	r.Get("/positions.csv", ops.DownloadShipmentPositions)
	r.Get("/waybill", ops.GetWaybill)
	r.Post("/status", ops.ChangeShipmentStatus)
	r.Post("/reopen", ops.ReopenShipment)
	r.Post("/notes", once(ops.AddShipmentNote))
	r.Post("/pods/{pod}/accept", ops.AcceptHeldDelivery)
	r.Post("/pods/{pod}/dismiss", ops.DismissHeldDelivery)
	r.Get("/pods/{pod}/media/{n}", ops.GetDeliveryPicture)
	r.Get("/documents", ops.ListShipmentDocuments)
	r.With(bodyOf(shipments.MaxDocumentBytes)).Post("/documents", once(ops.AddShipmentDocument))
	r.Get("/documents/{document}", ops.GetShipmentDocument)
	r.Delete("/documents/{document}", ops.DeleteShipmentDocument)
	r.Get("/charges", ops.ListShipmentCharges)
	r.Post("/charges", once(ops.AddShipmentCharge))
	r.Delete("/charges/{charge}", ops.DeleteShipmentCharge)
}

// mountFleet adds the pages about drivers and vehicles, and the messages to
// every driver. Everyone in the office sees the fleet, and may write to the
// drivers on the road.
func (s *Server) mountFleet(r chi.Router) {
	ops, once := s.Operations, s.Replays.Once
	readable(r).Get("/drivers/roster", ops.GetRoster)
	r.Get("/drivers/{id}", ops.GetDriver)
	r.Get("/drivers/{id}/reports/{report}", ops.GetDriverReport)
	readable(r).Get("/vehicles", ops.ListVehicles)
	r.Get("/vehicles/{id}", ops.GetVehicle)
	r.Get("/broadcasts", ops.ListBroadcasts)
	r.Post("/broadcasts", once(ops.SendBroadcast))

	r.With(s.admins()).Post("/drivers/{id}/anonymise", ops.AnonymiseDriver)
	r.Group(func(r chi.Router) {
		r.Use(s.requireRole((*identity.Principal).CanManageFleet))
		r.Get("/drivers/options", ops.GetDriverOptions)
		r.Post("/drivers", once(ops.CreateDriver))
		r.Patch("/drivers/{id}", ops.UpdateDriver)
		r.Post("/drivers/{id}/active", ops.SetDriverActive)
		r.Post("/drivers/{id}/reset", ops.ResetDriverPin)
		r.Post("/drivers/{id}/licence-reminder", ops.RemindLicence)
		r.Get("/vehicles/options", ops.GetVehicleOptions)
		r.Post("/vehicles", once(ops.CreateVehicle))
		r.Patch("/vehicles/{id}", ops.UpdateVehicle)
	})
}

// mountTeam adds the office's own accounts.
func (s *Server) mountTeam(r chi.Router) {
	ops := s.Operations
	r.Get("/team", ops.ListTeam)
	r.Post("/team", s.Replays.Once(ops.InviteStaff))
	r.Get("/team/{id}", ops.GetStaff)
	r.Patch("/team/{id}", ops.UpdateStaff)
	r.Post("/team/{id}/active", ops.SetStaffActive)
	r.Post("/team/{id}/reset", ops.ResetStaffPassword)
	r.Post("/team/{id}/anonymise", ops.AnonymiseStaff)
}

// mountAlerts adds the alerts page.
func (s *Server) mountAlerts(r chi.Router) {
	ops := s.Operations
	readable(r).Get("/alerts", ops.ListAlerts)
	r.Post("/alerts/read", ops.MarkAlertsRead)
	r.Post("/alerts/{id}/resolve", ops.ResolveAlert)
	r.Get("/alert-rules", ops.GetAlertRules)
}

// mountSettings adds the company's settings: its profile and texts, who is
// told of what, the API keys, the webhooks, the text messages and the export.
func (s *Server) mountSettings(r chi.Router) {
	ops, once := s.Operations, s.Replays.Once
	r.Get("/settings", ops.GetSettings)
	r.Patch("/settings", ops.UpdateSettings)
	r.Post("/export", ops.ExportData)
	r.Put("/alert-rules", ops.SetAlertRules)
	r.Get("/alert-recipients", ops.GetAlertRecipients)
	r.Put("/alert-recipients", ops.SetAlertRecipients)

	r.Get("/api-keys", ops.ListApiKeys)
	r.Post("/api-keys", once(ops.CreateApiKey))
	r.Post("/api-keys/{id}/revoke", ops.RevokeApiKey)

	r.Get("/webhooks", ops.ListWebhooks)
	r.Post("/webhooks", once(ops.CreateWebhook))
	r.Get("/webhooks/{id}", ops.GetWebhook)
	r.Patch("/webhooks/{id}", ops.UpdateWebhook)
	r.Delete("/webhooks/{id}", ops.DeleteWebhook)
	r.Get("/webhooks/{id}/secret", ops.GetWebhookSecret)
	r.Post("/webhooks/{id}/secret", ops.RollWebhookSecret)
	r.Post("/webhooks/{id}/test", ops.TestWebhook)
	r.Post("/webhooks/{id}/pause", ops.PauseWebhook)
	r.Post("/webhooks/{id}/resume", ops.ResumeWebhook)
	readable(r).Get("/webhooks/{id}/deliveries", ops.ListWebhookDeliveries)
	r.Post("/webhooks/{id}/deliveries/{delivery}/resend", ops.ResendWebhookDelivery)

	readable(r).Get("/sms", ops.ListSms)
	r.Post("/sms/simulate", ops.SimulateSms)
}

// mountBilling adds what a company pays for, its invoices and its payments.
func (s *Server) mountBilling(r chi.Router) {
	ops := s.Operations
	r.Get("/billing", ops.GetBilling)
	r.Post("/billing/plan", ops.ChoosePlan)
	r.Post("/billing/cancel", ops.StopRenewal)
	r.Post("/billing/resume", ops.ResumeRenewal)
	r.Get("/invoices/{id}", ops.GetInvoice)
	r.Post("/invoices/{id}/pay", s.Replays.Once(ops.PayInvoice))
	r.Get("/payments/{id}", ops.GetPayment)
}

// bodyOf bounds the body of a request that sends a file.
func bodyOf(limit int64) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
		})
	}
}
