package web

import (
	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/modules/identity"
)

// mountBillingAPI adds what a company pays for, its invoices and its payments, which its
// admins see.
func (s *Server) mountBillingAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany,
			s.requireAPIRole((*identity.Principal).CanManageCompany))
		r.Get("/billing", asStaff(s.ops.GetBilling))
		r.Post("/billing/plan", asStaff(s.ops.ChoosePlan))
		r.Post("/billing/cancel", asStaff(s.ops.StopRenewal))
		r.Post("/billing/resume", asStaff(s.ops.ResumeRenewal))
		r.Get("/invoices/{id}", asStaff(s.ops.GetInvoice))
		r.Post("/invoices/{id}/pay", asStaff(s.replays.Once(s.ops.PayInvoice)))
		r.Get("/payments/{id}", asStaff(s.ops.GetPayment))
	})
}
