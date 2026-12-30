package web

import (
	"github.com/go-chi/chi/v5"

	reportshttp "github.com/kiflet/backend/internal/modules/reports/http"
)

// mountOverviewAPI mounts what the office starts from: the overview, its map and the reports.
func (s *Server) mountOverviewAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.Get("/overview", s.ops.GetOverview)
		r.Get("/map/fleet", asStaff(s.ops.GetFleetMap))
		r.Get("/reports", reportshttp.Asked(s.ops.GetReport))
		r.Get("/reports.csv", reportshttp.Asked(s.ops.DownloadReport))
	})
}
