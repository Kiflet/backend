package web

import (
	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
)

// The operations of the pages of Kiflet's operator (FR-049), for
// Kiflet/web (docs/migration.md, phase 4, wave 8). A question is read,
// answered and closed as the company does it (api_account.go).

func (s *Server) mountPlatformAPI(r chi.Router) {
	r.Route("/platform", func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireAPIRole((*identity.Principal).IsPlatformAdmin))
		r.With(apihttp.ReadablePages).Get("/companies", asStaff(s.ops.ListCompanies))
		r.Get("/companies/{id}", asStaff(s.ops.GetCompany))
		r.Post("/companies/{id}/trial", asStaff(s.replays.Once(s.ops.ExtendTrial)))
		r.Put("/companies/{id}/offer", asStaff(s.ops.SetEnterpriseOffer))
		r.Delete("/companies/{id}/offer", asStaff(s.ops.WithdrawEnterpriseOffer))
		r.Post("/companies/{id}/suspend", asStaff(s.ops.SuspendCompany))
		r.Post("/companies/{id}/restore", asStaff(s.ops.RestoreCompany))
		r.Post("/companies/{id}/delete", asStaff(s.ops.DeleteCompany))
		r.Get("/billing", asStaff(s.ops.GetPlatformBilling))
		r.Get("/invoices/{id}", asStaff(s.ops.GetPlatformInvoice))
		r.Post("/invoices/{id}/paid", asStaff(s.replays.Once(s.ops.MarkInvoicePaid)))
		r.Post("/invoices/{id}/cancel", asStaff(s.ops.CancelInvoice))
		r.Post("/payments/{id}/refunded", asStaff(s.replays.Once(s.ops.MarkPaymentRefunded)))
		r.With(apihttp.ReadablePages).Get("/tickets", asStaff(s.ops.ListPlatformTickets))
		r.Get("/audit", asStaff(s.ops.ListPlatformAudit))
		r.Get("/health", asStaff(s.ops.GetPlatformHealth))
	})
}
