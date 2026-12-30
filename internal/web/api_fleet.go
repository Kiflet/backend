package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
)

// The routes of the pages about drivers, vehicles and the office's staff, whose
// operations are the fleet and the identity modules', and the messages to every
// driver, for Kiflet/web (docs/migration.md, phase 4, wave 4).

func (s *Server) mountFleetAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)

		// Everyone in the office sees the fleet, and may write to the
		// drivers on the road.
		r.With(apihttp.ReadablePages).Get("/drivers/roster", s.ops.GetRoster)
		r.Get("/drivers/{id}", s.ops.GetDriver)
		r.Get("/drivers/{id}/reports/{report}", s.ops.GetDriverReport)
		r.With(apihttp.ReadablePages).Get("/vehicles", s.ops.ListVehicles)
		r.Get("/vehicles/{id}", s.ops.GetVehicle)
		r.Get("/broadcasts", s.ops.ListBroadcasts)
		r.Post("/broadcasts", asStaff(s.replays.Once(s.ops.SendBroadcast)))

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*identity.Principal).CanManageFleet))
			r.Get("/drivers/options", s.ops.GetDriverOptions)
			r.Post("/drivers", asStaff(s.replays.Once(s.ops.CreateDriver)))
			r.Patch("/drivers/{id}", asStaff(s.ops.UpdateDriver))
			r.Post("/drivers/{id}/active", asStaff(s.ops.SetDriverActive))
			r.Post("/drivers/{id}/reset", asStaff(s.ops.ResetDriverPin))
			r.Post("/drivers/{id}/licence-reminder", asStaff(s.ops.RemindLicence))
			r.Get("/vehicles/options", s.ops.GetVehicleOptions)
			r.Post("/vehicles", asStaff(s.replays.Once(s.ops.CreateVehicle)))
			r.Patch("/vehicles/{id}", asStaff(s.ops.UpdateVehicle))
		})

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*identity.Principal).CanManageCompany))
			r.Post("/drivers/{id}/anonymise", asStaff(s.ops.AnonymiseDriver))
			r.Get("/team", s.ops.ListTeam)
			r.Post("/team", asStaff(s.replays.Once(s.ops.InviteStaff)))
			r.Get("/team/{id}", s.ops.GetStaff)
			r.Patch("/team/{id}", asStaff(s.ops.UpdateStaff))
			r.Post("/team/{id}/active", asStaff(s.ops.SetStaffActive))
			r.Post("/team/{id}/reset", asStaff(s.ops.ResetStaffPassword))
			r.Post("/team/{id}/anonymise", asStaff(s.ops.AnonymiseStaff))
		})
	})
}

// requireAPIRole lets in someone whose role allows it.
func (s *Server) requireAPIRole(allowed func(*identity.Principal) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowed(principal(r)) {
				s.apiError(w, r, identity.ErrNotAllowed)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
