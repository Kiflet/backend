package web

import (
	"math"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/service"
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
		r.Post("/pods/{pod}/accept", s.ofShipment(s.apiAcceptPOD))
		r.Post("/pods/{pod}/dismiss", s.ofShipment(s.apiDismissPOD))
		r.Get("/pods/{pod}/media/{n}", s.ofShipment(s.apiPODMedia))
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
// do refuses. A version mismatch comes with the shipment as it is now.
func (s *Server) ofShipment(do func(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sh, err := s.apiFind(r)
		if err == nil {
			err = do(w, r, sh)
		}
		if err != nil {
			s.apiChangeError(w, r, sh.ID, err)
		}
	}
}

// partID is the ID of a part of a shipment in the path.
func partID(r *http.Request, name, missing string) (uuid.UUID, error) {
	id, err := pathID(r, name)
	if err != nil {
		return id, &service.Error{Kind: service.KindNotFound, Message: missing}
	}
	return id, nil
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

// ---------------------------------------------------------------------------
// Reviews of proofs of delivery
// ---------------------------------------------------------------------------

const noDelivery = "Delivery record not found."

func (s *Server) apiAcceptPOD(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	pod, err := partID(r, "pod", noDelivery)
	if err != nil {
		return err
	}
	out, err := s.svc.Shipments.AcceptHeldPOD(r.Context(), apiActor(r), sh.ID, pod)
	if err != nil {
		return err
	}
	s.writeShipment(w, r, http.StatusOK, out)
	return nil
}

func (s *Server) apiDismissPOD(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	pod, err := partID(r, "pod", noDelivery)
	if err != nil {
		return err
	}
	if err := s.svc.Shipments.DismissHeldPOD(r.Context(), apiActor(r), sh.ID, pod); err != nil {
		return err
	}
	s.done(w, r, nil)
	return nil
}

func (s *Server) apiPODMedia(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	pod, err := partID(r, "pod", noDelivery)
	if err != nil {
		return err
	}
	key, err := s.svc.Shipments.ShipmentPODMedia(r.Context(), sh.TenantID, sh.ID, pod, mediaNumber(r))
	if err != nil {
		return err
	}
	s.serveMedia(w, r, key)
	return nil
}

// documentBody bounds a document's body: the file.
func documentBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxDocumentBytes)
		next(w, r)
	}
}
