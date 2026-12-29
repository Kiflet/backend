package web

import (
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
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
		r.Get("/overview", s.ofShipment(s.apiShipmentOverview))
		r.Get("/timeline", s.ofShipment(s.apiShipmentTimeline))
		r.Get("/trail", s.ofShipment(s.apiShipmentTrail))
		r.Get("/positions", s.ofShipment(s.apiShipmentPositions))
		r.Get("/positions.csv", s.ofShipment(s.apiShipmentPositionsCSV))
		r.Get("/waybill", s.ofShipment(s.apiWaybill))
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
// The page
// ---------------------------------------------------------------------------

// shipmentOverview is the overview with its shipment as every operation
// sends one.
type shipmentOverview struct {
	api.ShipmentOverview
	Shipment apiShipment `json:"shipment"`
}

func (s *Server) apiShipmentOverview(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	ctx, p := r.Context(), principal(r)
	d, err := s.svc.Shipments.Overview(ctx, p.TenantID, sh.ID)
	if err != nil {
		return err
	}
	review, err := s.svc.Shipments.ReviewPODs(ctx, p.TenantID, sh.ID)
	if err != nil {
		return err
	}
	documents, err := s.papers.Documents(ctx, p.TenantID, sh.ID)
	if err != nil {
		return err
	}
	charges, total, err := s.papers.Charges(ctx, p.TenantID, sh.ID)
	if err != nil {
		return err
	}
	sh = d.Shipment
	now := time.Now()
	out := shipmentOverview{Shipment: s.toAPIShipment(r, sh), ShipmentOverview: api.ShipmentOverview{
		OriginPinned: shipments.OriginPinned(sh), DestinationPinned: sh.DestinationPrecise, DueByOffice: sh.EtaManual, Late: domain.Late(sh.Status, sh.EstimatedDelivery, now),
		DetailsRemovedAt: utc(sh.AnonymisedAt), Trip: tripJSON(d), ToReview: make([]api.DeliveryProof, len(review)),
		Actions: domain.OfficeActions(sh.Status, domain.Standing{ReadOnly: service.StandingOf(p, now).ReadOnly(), Forgotten: sh.AnonymisedAt != nil}), Moves: []api.StatusOption{}, CancelReasons: []api.CodeLabel{},
		QuickMessages: service.QuickMessages, EventCount: len(d.Events), DocumentCount: len(documents),
	}}
	if len(d.Events) > 0 {
		out.BookedBy = d.Events[0].ActorName // the oldest
	}
	if sh.ActualDelivery != nil && sh.EstimatedDelivery != nil {
		onTime := !sh.ActualDelivery.After(*sh.EstimatedDelivery)
		out.OnTime = &onTime
	}
	if sh.CustomerConfirmedAt != nil {
		out.Confirmation = &api.ReceiptAnswer{At: sh.CustomerConfirmedAt.UTC(), Problem: sh.CustomerFeedback}
	}
	if len(charges) > 0 {
		out.ChargesSantim = &total
	}
	if d.Driver != nil {
		out.Driver = &api.TripDriver{Id: d.Driver.ID, Name: d.Driver.FullName, Phone: d.Driver.Phone, Connection: connection(d.LastSync), LastSyncAt: utc(d.LastSync)}
	}
	if d.Vehicle != nil {
		out.Vehicle = &api.TripVehicle{Id: d.Vehicle.ID, Plate: d.Vehicle.Plate, Type: vehicleType(d.Vehicle.Type)}
	}
	if d.POD != nil {
		out.Proof = acceptedProof(sh.ID, *d.POD)
	}
	for i, pod := range review {
		out.ToReview[i] = heldProof(sh.ID, pod, d.POD == nil && sh.AnonymisedAt == nil)
	}
	if !model.IsFinalStatus(sh.Status) {
		if sh.DriverID != nil {
			out.Actions = append(out.Actions, "message")
		}
		out.Actions = append(out.Actions, "note")
	}
	if !service.StandingOf(p, now).ReadOnly() {
		if sh.AnonymisedAt == nil {
			out.Actions = append(out.Actions, "add_document")
		}
		out.Actions = append(out.Actions, "add_charge")
	}
	for _, m := range domain.OfficeMoves(sh.Status) {
		out.Moves = append(out.Moves, api.StatusOption{
			Status: m.To, Label: officeCode(text.KindMove, m.Move.Move).Label, Reasons: apihttp.Codes(text.KindReason, m.Reasons), WithoutProof: m.To == model.StatusDelivered,
		})
	}
	if model.CanCancel(sh.Status) {
		out.CancelReasons = apihttp.Codes(text.KindReason, model.CancelReasonsFor(sh.Status))
	}
	writeVersioned(w, http.StatusOK, sh.Version, out)
	return nil
}

func tripJSON(d *service.ShipmentDetail) api.Trip {
	t := tripFrom(d)
	out := api.Trip{Stages: make([]api.TripStage, len(t.Steps)), Progress: t.Progress, ToleranceM: geo.DeliveryTolerance(d.Shipment.DestinationPrecise)}
	for i, st := range t.Steps {
		out.Stages[i] = api.TripStage{Code: st.Code, Label: st.Label, Done: st.Done, Current: st.Current}
		if st.Done {
			out.Stages[i].At = utcSet(st.At)
		}
	}
	if t.HasKm {
		out.TotalKm, out.LeftKm = &t.KmTotal, &t.KmLeft
	}
	if n := len(d.Route); t.Active && n > 0 {
		last := d.Route[n-1]
		out.LastSeen = &api.LastSeen{Lat: last.Latitude, Lng: last.Longitude, At: t.LastAt.UTC(), Near: t.Near, NearKm: t.NearKm, Battery: intOf(t.Battery)}
		if t.HasSpeed && t.Fresh && tripStage(d.Shipment.Status) == tripStage(model.StatusInTransit) {
			out.LastSeen.SpeedKph = &t.SpeedKPH
		}
	}
	return out
}

func acceptedProof(shipment uuid.UUID, pod db.GetPODByShipmentIDRow) *api.DeliveryProof {
	out := proofJSON(shipment, db.ListReviewPODsRow{
		ID: pod.ID, DriverID: pod.DriverID, RecipientName: pod.RecipientName, RecipientPhone: pod.RecipientPhone, HasSignature: pod.HasSignature, Photos: pod.Photos,
		DeliveryNotes: pod.DeliveryNotes, DeliveryLatitude: pod.DeliveryLatitude, DeliveryLongitude: pod.DeliveryLongitude, LocationVerified: pod.LocationVerified,
		LocationMismatchMeters: pod.LocationMismatchMeters, LocationReason: pod.LocationReason, RecordedAt: pod.RecordedAt, Status: service.PODAccepted, DriverName: pod.DriverName,
	})
	out.SyncedAt = utc(pod.SyncedAt)
	return &out
}

// heldProof is a delivery held for review, or dismissed. It can be accepted
// while the shipment has no proof of its own.
func heldProof(shipment uuid.UUID, pod db.ListReviewPODsRow, acceptable bool) api.DeliveryProof {
	out := proofJSON(shipment, pod)
	why := api.CodeLabel{Code: deref(pod.HeldReason), Label: service.HeldReasonLabel(deref(pod.HeldReason))}
	out.HeldReason, out.ReviewedAt, out.ReviewedBy = &why, utc(pod.ReviewedAt), pod.ReviewerName
	if pod.Status == service.PODHeld {
		if acceptable {
			out.Actions = append(out.Actions, "accept")
		}
		out.Actions = append(out.Actions, "dismiss")
	}
	return out
}

func proofJSON(shipment uuid.UUID, pod db.ListReviewPODsRow) api.DeliveryProof {
	out := api.DeliveryProof{
		Id: pod.ID, State: pod.Status, ReceivedBy: pod.RecipientName, ReceivedByPhone: pod.RecipientPhone, RecordedAt: pod.RecordedAt.UTC(),
		Driver: pod.DriverName, Notes: deref(pod.DeliveryNotes), LocationVerified: pod.LocationVerified, DistanceM: numberOf(pod.LocationMismatchMeters), Media: []api.DeliveryPicture{}, Actions: []string{},
	}
	if pod.LocationReason != nil && !deref(pod.LocationVerified) {
		why := officeCode(text.KindReason, *pod.LocationReason)
		out.LocationReason = &why
	}
	if pod.DeliveryLatitude != 0 || pod.DeliveryLongitude != 0 {
		out.Lat, out.Lng = &pod.DeliveryLatitude, &pod.DeliveryLongitude
	}
	file := func(kind string, n int32) {
		out.Media = append(out.Media, api.DeliveryPicture{Kind: kind, Url: "/api/v1/shipments/" + shipment.String() + "/pods/" + pod.ID.String() + "/media/" + strconv.Itoa(int(n))})
	}
	if pod.HasSignature {
		file("signature", 0)
	}
	for _, n := range pod.Photos {
		file("photo", n)
	}
	return out
}

// wide is a position's measure as JSON has numbers, to a tenth: a float32
// widened as it is reads 42.29999923706055.
func wide(v *float32) *float64 {
	if v == nil {
		return nil
	}
	n := math.Round(float64(*v)*10) / 10
	return &n
}

// numberOf is a measure, nil when there is none.
func numberOf(n pgtype.Numeric) *float64 {
	if !n.Valid {
		return nil
	}
	v := toFloat(n)
	return &v
}

func (s *Server) apiShipmentTimeline(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	events, err := s.svc.Shipments.Events(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	names := s.driverNames(r.Context(), sh.TenantID)
	out := api.ShipmentTimeline{Items: make([]api.TimelineItem, len(events))}
	for i, e := range events { // oldest first
		out.Items[len(events)-1-i] = timelineJSON(e, names)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// timelineJSON is an event in the office's words, with the drivers' names.
func timelineJSON(e shipments.Event, names map[uuid.UUID]string) api.TimelineItem {
	it := timelineFrom(e, names)
	out := api.TimelineItem{
		Kind: it.Kind, Title: it.Title, Detail: it.Detail, Note: it.Note, By: it.Actor, Source: officeCode(text.KindSource, e.Source), At: it.At.UTC(), Lat: it.Lat, Lng: it.Lng,
	}
	if it.Status != "" {
		out.Status = &it.Status
	}
	return out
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

// waybill is the waybill with its shipment as every operation sends one.
type waybill struct {
	api.Waybill
	Shipment apiShipment `json:"shipment"`
}

func (s *Server) apiWaybill(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	d, err := s.svc.Shipments.Overview(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	tenant, err := s.svc.Tenants.Get(r.Context(), sh.TenantID)
	if err != nil {
		return err
	}
	out := waybill{Shipment: s.toAPIShipment(r, d.Shipment), Waybill: api.Waybill{Company: api.WaybillCompany{Name: tenant.Name, Phone: tenant.ContactPhone, Email: tenant.ContactEmail}}}
	if d.Driver != nil {
		out.Driver = &api.WaybillDriver{Name: d.Driver.FullName, Phone: d.Driver.Phone}
	}
	if d.Vehicle != nil {
		out.Plate = &d.Vehicle.Plate
	}
	writeJSON(w, http.StatusOK, out)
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
