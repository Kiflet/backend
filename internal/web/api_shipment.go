package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
)

// The operations of a shipment's page, for Kiflet/web (docs/migration.md,
// phase 4, wave 5).

func (s *Server) mountShipmentAPI(r chi.Router) {
	r.Route("/shipments/{ref}", func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany, func(next http.Handler) http.Handler {
			return asStaff(next.ServeHTTP)
		})
		r.Get("/overview", s.ops.GetShipmentOverview)
		r.Get("/timeline", s.ops.GetShipmentTimeline)
		r.Get("/trail", s.ops.GetShipmentTrail)
		r.Get("/positions", s.ops.ListShipmentPositions)
		r.Get("/positions.csv", s.ops.DownloadShipmentPositions)
		r.Get("/waybill", s.ops.GetWaybill)
		r.Post("/status", s.ops.ChangeShipmentStatus)
		r.Post("/reopen", s.ops.ReopenShipment)
		r.Post("/notes", s.replays.Once(s.ops.AddShipmentNote))
		r.Post("/pods/{pod}/accept", s.ops.AcceptHeldDelivery)
		r.Post("/pods/{pod}/dismiss", s.ops.DismissHeldDelivery)
		r.Get("/pods/{pod}/media/{n}", s.ops.GetDeliveryPicture)
		r.Get("/documents", s.ops.ListShipmentDocuments)
		r.Post("/documents", documentBody(s.replays.Once(s.ops.AddShipmentDocument)))
		r.Get("/documents/{document}", s.ops.GetShipmentDocument)
		r.Delete("/documents/{document}", s.ops.DeleteShipmentDocument)
		r.Get("/charges", s.ops.ListShipmentCharges)
		r.Post("/charges", s.replays.Once(s.ops.AddShipmentCharge))
		r.Delete("/charges/{charge}", s.ops.DeleteShipmentCharge)
	})
}

// documentBody bounds a document's body: the file.
func documentBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxDocumentBytes)
		next(w, r)
	}
}
