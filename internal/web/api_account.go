package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/modules/identity"
)

// The operations of a person's own account and of the questions a company
// asks Kiflet, for Kiflet/web (docs/migration.md, phase 4, wave 3).

func (s *Server) mountAccountAPI(r chi.Router, signIn func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession)
		// What someone with a password they were given may do is choose
		// their own.
		r.With(signIn).Post("/me/password", asStaff(s.ops.ChangePassword))

		r.Group(func(r chi.Router) {
			r.Use(s.requireOwnPassword)
			r.Patch("/me", asStaff(s.ops.UpdateMe))
			r.Post("/me/verify-email", asStaff(s.ops.ResendEmailVerification))
			r.Get("/me/sessions", s.ops.ListSessions)
			r.Post("/me/sessions/{id}/revoke", asStaff(s.ops.RevokeSession))
			r.Post("/me/sessions/revoke-others", s.ops.RevokeOtherSessions)

			// Kiflet's operator answers any company's question; the rest is
			// for the company's own people.
			r.Get("/tickets/{id}", asStaff(s.ops.GetTicket))
			r.Post("/tickets/{id}/reply", asStaff(s.replays.Once(s.ops.ReplyToTicket)))
			r.Post("/tickets/{id}/close", asStaff(s.ops.CloseTicket))

			r.Group(func(r chi.Router) {
				r.Use(s.requireCompany)
				r.Get("/me/alert-emails", asStaff(s.ops.GetAlertEmails))
				r.Put("/me/alert-emails", asStaff(s.ops.SetAlertEmails))
				r.Get("/support", s.ops.GetSupport)
				r.Get("/tickets", asStaff(s.ops.ListTickets))
				r.Post("/tickets", asStaff(s.replays.Once(s.ops.OpenTicket)))
				r.Get("/audit", asStaff(s.ops.ListAudit))
			})
		})
	})
}

// asStaff lets a signed-in person's request use the API's conventions
// (idempotent), which go by who is acting.
func asStaff(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(identity.WithActor(r.Context(), actor(r))))
	}
}

// done answers an action that returns nothing.
func (s *Server) done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// apiNotFound answers for a path whose ID isn't one.
func (s *Server) apiNotFound(w http.ResponseWriter, r *http.Request) {
	writeJSONError(w, r, http.StatusNotFound, "not_found", "Not found.")
}
