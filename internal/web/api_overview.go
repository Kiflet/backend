package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
)

// mountOverviewAPI mounts what the office starts from: the overview, its map and the reports.
func (s *Server) mountOverviewAPI(r chi.Router) {
	// A report's form sends the driver whom no one chose as an empty one.
	forDriver := func(h http.HandlerFunc) http.HandlerFunc { return apihttp.WithoutEmpty("driver", h).ServeHTTP }
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.Get("/overview", s.ops.GetOverview)
		r.Get("/map/fleet", asStaff(s.ops.GetFleetMap))
		r.Get("/reports", forDriver(s.ops.GetReport))
		r.Get("/reports.csv", forDriver(s.ops.DownloadReport))
	})
}
