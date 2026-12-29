package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
)

// The operations of the shipments page, the booking form and the import,
// for Kiflet/web (docs/migration.md, phase 4, wave 5). Booking one, editing
// it and its moves are the public API's operations, which take the
// dashboard's session too (requireCaller).

func (s *Server) mountShipmentsAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.With(apihttp.ReadablePages).Get("/shipments/board", s.ops.GetShipmentBoard)
		r.Get("/shipments.csv", s.ops.DownloadShipments)
		r.Get("/shipments/filters", s.ops.GetShipmentFilters)
		r.Get("/shipments/options", s.ops.GetShipmentOptions)
		r.Get("/estimate", s.ops.GetEstimate)
		r.Post("/shipments/assign", asStaff(s.ops.AssignShipments))
		r.Get("/shipments/import", s.ops.GetImportGuide)
		r.Get("/shipments/import/template.csv", s.ops.DownloadImportTemplate)
		r.Post("/shipments/import", importBody(s.ops.CheckImport))
		r.Post("/shipments/import/confirm", asStaff(importBody(s.replays.Once(s.ops.ConfirmImport))))
		r.Get("/views", asStaff(s.ops.ListViews))
		r.Post("/views", asStaff(s.ops.SaveView))
		r.Delete("/views/{id}", asStaff(s.ops.DeleteView))
	})
}

// requireCaller lets in a company's own system with its API key, or someone
// signed in to the dashboard (docs/architecture.md, section 11, "Who may
// call what"). A request with an Authorization header is known by it alone.
// perKey limits a key's requests.
func (s *Server) requireCaller(perKey func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		system := perKey(s.requireAPIKey(next))
		person := s.requireSession(s.requireOwnPassword(s.requireCompany(asStaff(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, apihttp.MaxBody)
			next.ServeHTTP(w, r)
		}))))
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, err := r.Cookie(identityhttp.CookieName); err == nil && r.Header.Get("Authorization") == "" {
				person.ServeHTTP(w, r)
				return
			}
			system.ServeHTTP(w, r)
		})
	}
}

// importBody bounds an import's body: the file.
func importBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxImportBytes)
		next(w, r)
	}
}
