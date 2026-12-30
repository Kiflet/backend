package web

import (
	"math"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// The operations of a shipment's page, for Kiflet/web (docs/migration.md,
// phase 4, wave 5).

// listedPositions is how many positions the page lists; the CSV has all.
const listedPositions = 200

func (s *Server) mountShipmentAPI(r chi.Router) {
	r.Route("/shipments/{ref}", func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany, func(next http.Handler) http.Handler {
			return asStaff(next.ServeHTTP)
		})
		r.Get("/overview", s.ops.GetShipmentOverview)
		r.Get("/timeline", s.ops.GetShipmentTimeline)
		r.Get("/trail", s.ofShipment(s.apiShipmentTrail))
		r.Get("/positions", s.ofShipment(s.apiShipmentPositions))
		r.Get("/positions.csv", s.ofShipment(s.apiShipmentPositionsCSV))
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

// ofShipment finds the company's shipment the path names, and answers what
// do refuses.
func (s *Server) ofShipment(do func(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sh, err := s.apiFind(r)
		if err == nil {
			err = do(w, r, sh)
		}
		if err != nil {
			s.apiError(w, r, err)
		}
	}
}

// ---------------------------------------------------------------------------
// The GPS trail
// ---------------------------------------------------------------------------

// wide is a position's measure as JSON has numbers, to a tenth: a float32
// widened as it is reads 42.29999923706055.
func wide(v *float32) *float64 {
	if v == nil {
		return nil
	}
	n := math.Round(float64(*v)*10) / 10
	return &n
}

func (s *Server) apiShipmentTrail(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	pts, capped, err := s.svc.Shipments.Trail(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	route, gaps := trail(pts)
	out := api.Trail{Points: route, Gaps: make([]api.TrailGap, len(gaps)), Capped: capped}
	for i, g := range gaps {
		out.Gaps[i] = api.TrailGap{At: g.At, Minutes: g.Minutes}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) apiShipmentPositions(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	pts, capped, err := s.svc.Shipments.Trail(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	out := api.TripPositions{Positions: []api.TripPosition{}, Total: len(pts), Capped: capped}
	for i := len(pts) - 1; i >= 0 && len(out.Positions) < listedPositions; i-- {
		pt := pts[i]
		out.Positions = append(out.Positions, api.TripPosition{
			At: pt.RecordedAt.UTC(), Lat: pt.Latitude, Lng: pt.Longitude, AccuracyM: wide(pt.AccuracyMeters), SpeedKph: wide(pt.SpeedKph), Battery: intOf(pt.BatteryLevel),
		})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) apiShipmentPositionsCSV(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	sh, pts, err := s.svc.Shipments.Positions(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	s.writePositionsCSV(w, sh, pts)
	return nil
}

// documentBody bounds a document's body: the file.
func documentBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxDocumentBytes)
		next(w, r)
	}
}
