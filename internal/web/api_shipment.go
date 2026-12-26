package web

import (
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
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
		r.Post("/status", s.ofShipment(s.apiShipmentStatus))
		r.Post("/reopen", s.ofShipment(s.apiShipmentReopen))
		r.Post("/notes", s.idempotent(s.ofShipment(s.apiShipmentNote)))
		r.Post("/pods/{pod}/accept", s.ofShipment(s.apiAcceptPOD))
		r.Post("/pods/{pod}/dismiss", s.ofShipment(s.apiDismissPOD))
		r.Get("/pods/{pod}/media/{n}", s.ofShipment(s.apiPODMedia))
		r.Get("/documents", s.ofShipment(s.apiDocuments))
		r.Post("/documents", documentBody(s.idempotent(s.ofShipment(s.apiAddDocument))))
		r.Get("/documents/{document}", s.ofShipment(s.apiDocument))
		r.Delete("/documents/{document}", s.ofShipment(s.apiDeleteDocument))
		r.Get("/charges", s.ofShipment(s.apiCharges))
		r.Post("/charges", s.idempotent(s.ofShipment(s.apiAddCharge)))
		r.Delete("/charges/{charge}", s.ofShipment(s.apiDeleteCharge))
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
func partID(r *http.Request, name, missing string) (pgtype.UUID, error) {
	id, err := pathID(r, name)
	if err != nil {
		return id, &service.Error{Kind: service.KindNotFound, Message: missing}
	}
	return id, nil
}

// officeActions are what the office may do to a shipment now. readOnly is
// the company's standing: work under way goes on, and new work doesn't.
func officeActions(sh shipments.Shipment, readOnly bool) []string {
	out := []string{}
	for _, a := range domain.Actions(sh.Status) {
		switch {
		case a == domain.ActionReopen && (readOnly || sh.AnonymisedAt.Valid):
		case a == domain.ActionAssign && readOnly && sh.Status == model.StatusPending:
		default:
			out = append(out, a)
		}
	}
	return out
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
	documents, err := s.svc.Shipments.Documents(ctx, p.TenantID, sh.ID)
	if err != nil {
		return err
	}
	charges, total, err := s.svc.Shipments.Charges(ctx, p.TenantID, sh.ID)
	if err != nil {
		return err
	}
	sh = d.Shipment
	in, now := service.InputOf(sh), time.Now()
	out := shipmentOverview{Shipment: s.toAPIShipment(r, sh), ShipmentOverview: api.ShipmentOverview{
		OriginPinned: in.OriginLat != nil, DestinationPinned: sh.DestinationPrecise, DueByOffice: sh.EtaManual, Late: late(sh, now),
		DetailsRemovedAt: timeOf(sh.AnonymisedAt), Trip: tripJSON(d), ToReview: make([]api.DeliveryProof, len(review)),
		Actions: officeActions(sh, service.StandingOf(p, now).ReadOnly()), Moves: []api.StatusOption{}, CancelReasons: []api.CodeLabel{},
		QuickMessages: service.QuickMessages, EventCount: len(d.Events), DocumentCount: len(documents),
	}}
	if len(d.Events) > 0 {
		out.BookedBy = d.Events[0].ActorName // the oldest
	}
	if sh.ActualDelivery.Valid && sh.EstimatedDelivery.Valid {
		onTime := !sh.ActualDelivery.Time.After(sh.EstimatedDelivery.Time)
		out.OnTime = &onTime
	}
	if sh.CustomerConfirmedAt.Valid {
		out.Confirmation = &api.ReceiptAnswer{At: sh.CustomerConfirmedAt.Time.UTC(), Problem: sh.CustomerFeedback}
	}
	if len(charges) > 0 {
		out.ChargesSantim = &total
	}
	if d.Driver != nil {
		out.Driver = &api.TripDriver{Id: d.Driver.ID.Bytes, Name: d.Driver.FullName, Phone: d.Driver.Phone, Connection: connection(d.LastSync.Time), LastSyncAt: timeOf(d.LastSync)}
	}
	if d.Vehicle != nil {
		out.Vehicle = &api.TripVehicle{Id: d.Vehicle.ID.Bytes, Plate: d.Vehicle.PlateNumber, Type: vehicleType(d.Vehicle.VehicleType)}
	}
	if d.POD != nil {
		out.Proof = acceptedProof(sh.ID, *d.POD)
	}
	for i, pod := range review {
		out.ToReview[i] = heldProof(sh.ID, pod, d.POD == nil && !sh.AnonymisedAt.Valid)
	}
	if !model.IsFinalStatus(sh.Status) {
		if sh.DriverID.Valid {
			out.Actions = append(out.Actions, "message")
		}
		out.Actions = append(out.Actions, "note")
	}
	if !service.StandingOf(p, now).ReadOnly() {
		if !sh.AnonymisedAt.Valid {
			out.Actions = append(out.Actions, "add_document")
		}
		out.Actions = append(out.Actions, "add_charge")
	}
	for _, m := range domain.OfficeMoves(sh.Status) {
		out.Moves = append(out.Moves, api.StatusOption{
			Status: m.To, Label: officeCode(text.KindMove, m.Move.Move).Label, Reasons: officeCodes(text.KindReason, m.Reasons), WithoutProof: m.To == model.StatusDelivered,
		})
	}
	if model.CanCancel(sh.Status) {
		out.CancelReasons = officeCodes(text.KindReason, model.CancelReasonsFor(sh.Status))
	}
	writeVersioned(w, http.StatusOK, sh.Version, out)
	return nil
}

// late reports whether a shipment is past its due time and still to be
// delivered.
func late(sh shipments.Shipment, now time.Time) bool {
	return sh.EstimatedDelivery.Valid && !model.IsFinalStatus(sh.Status) && now.After(sh.EstimatedDelivery.Time)
}

// officeCodes are codes of one kind with their words, in their order.
func officeCodes(kind string, codes []string) []api.CodeLabel {
	out := make([]api.CodeLabel, len(codes))
	for i, c := range codes {
		out[i] = officeCode(kind, c)
	}
	return out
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

func acceptedProof(shipment pgtype.UUID, pod db.GetPODByShipmentIDRow) *api.DeliveryProof {
	out := proofJSON(shipment, db.ListReviewPODsRow{
		ID: pod.ID, DriverID: pod.DriverID, RecipientName: pod.RecipientName, RecipientPhone: pod.RecipientPhone, HasSignature: pod.HasSignature, Photos: pod.Photos,
		DeliveryNotes: pod.DeliveryNotes, DeliveryLatitude: pod.DeliveryLatitude, DeliveryLongitude: pod.DeliveryLongitude, LocationVerified: pod.LocationVerified,
		LocationMismatchMeters: pod.LocationMismatchMeters, LocationReason: pod.LocationReason, RecordedAt: pod.RecordedAt, Status: service.PODAccepted, DriverName: pod.DriverName,
	})
	out.SyncedAt = timeOf(pod.SyncedAt)
	return &out
}

// heldProof is a delivery held for review, or dismissed. It can be accepted
// while the shipment has no proof of its own.
func heldProof(shipment pgtype.UUID, pod db.ListReviewPODsRow, acceptable bool) api.DeliveryProof {
	out := proofJSON(shipment, pod)
	why := api.CodeLabel{Code: deref(pod.HeldReason), Label: service.HeldReasonLabel(deref(pod.HeldReason))}
	out.HeldReason, out.ReviewedAt, out.ReviewedBy = &why, timeOf(pod.ReviewedAt), pod.ReviewerName
	if pod.Status == service.PODHeld {
		if acceptable {
			out.Actions = append(out.Actions, "accept")
		}
		out.Actions = append(out.Actions, "dismiss")
	}
	return out
}

func proofJSON(shipment pgtype.UUID, pod db.ListReviewPODsRow) api.DeliveryProof {
	out := api.DeliveryProof{
		Id: pod.ID.Bytes, State: pod.Status, ReceivedBy: pod.RecipientName, ReceivedByPhone: pod.RecipientPhone, RecordedAt: pod.RecordedAt.Time.UTC(),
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
func timelineJSON(e shipments.Event, names map[pgtype.UUID]string) api.TimelineItem {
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
			At: pt.RecordedAt.Time.UTC(), Lat: pt.Latitude, Lng: pt.Longitude, AccuracyM: wide(pt.AccuracyMeters), SpeedKph: wide(pt.SpeedKph), Battery: intOf(pt.BatteryLevel),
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
		out.Plate = &d.Vehicle.PlateNumber
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// ---------------------------------------------------------------------------
// Moves, notes and reviews
// ---------------------------------------------------------------------------

func (s *Server) apiShipmentStatus(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	var in api.StatusMove
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	if !model.IsValidStatus(in.Status) {
		return &service.Error{Kind: service.KindInvalid, Field: "status", Message: "Choose what the shipment is doing now."}
	}
	out, err := s.svc.Shipments.ChangeStatus(ifMatch(r), apiActor(r), sh.ID, service.StatusChange{
		Status: in.Status, Reason: deref(in.Reason), Note: deref(in.Note), By: model.ActorDispatcher,
	})
	if err != nil && !errors.Is(err, model.ErrSameStatus) {
		return err
	}
	s.writeShipment(w, r, http.StatusOK, out)
	return nil
}

func (s *Server) apiShipmentReopen(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	out, err := s.svc.Shipments.Reopen(ifMatch(r), apiActor(r), sh.ID)
	if err != nil {
		return err
	}
	s.writeShipment(w, r, http.StatusOK, out)
	return nil
}

func (s *Server) apiShipmentNote(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	var in api.NewNote
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	if !in.To.Valid() {
		return &service.Error{Kind: service.KindInvalid, Field: "to", Message: "Choose who it is for."}
	}
	texted, err := s.svc.Shipments.Note(r.Context(), apiActor(r), sh.ID, in.Text, in.To == api.NewNoteToDriver, deref(in.Sms), "", time.Time{})
	if err != nil {
		return renameFields(err, map[string]string{"note": "text"})
	}
	writeJSON(w, http.StatusCreated, api.NoteSent{Texted: texted})
	return nil
}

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

// ---------------------------------------------------------------------------
// Documents and charges
// ---------------------------------------------------------------------------

func documentJSON(shipment pgtype.UUID, d shipments.Document) api.ShipmentDocument {
	return api.ShipmentDocument{
		Id: d.ID.Bytes, Name: d.Name, Kind: officeCode(text.KindDocument, d.Kind), ContentType: d.ContentType, SizeBytes: int(d.SizeBytes),
		AddedAt: d.CreatedAt.Time.UTC(), AddedBy: d.UploadedByName, Url: "/api/v1/shipments/" + shipment.String() + "/documents/" + d.ID.String(),
	}
}

func (s *Server) apiDocuments(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	docs, err := s.svc.Shipments.Documents(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	out := api.ShipmentDocuments{
		Documents: make([]api.ShipmentDocument, len(docs)), Kinds: officeCodes(text.KindDocument, domain.DocumentKinds),
		MaxBytes: domain.MaxDocumentBytes, Most: domain.MaxDocumentsPerLoad,
	}
	for i, d := range docs {
		out.Documents[i] = documentJSON(sh.ID, d)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// documentBody bounds a document's body: the file.
func documentBody(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, domain.MaxDocumentBytes)
		next(w, r)
	}
}

func (s *Server) apiAddDocument(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	file, err := io.ReadAll(r.Body)
	if tooLarge(err) {
		return &service.Error{Kind: service.KindTooLarge, Message: "The file is larger than 10 MB. Scan it at a lower resolution, or split it."}
	}
	if err != nil {
		return &service.Error{Kind: service.KindInvalid, Message: "The request body could not be read."}
	}
	q := r.URL.Query()
	doc, err := s.svc.Shipments.AddDocument(r.Context(), apiActor(r), sh.ID, q.Get("kind"), q.Get("name"), file)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, documentJSON(sh.ID, doc))
	return nil
}

func (s *Server) apiDocument(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	id, err := partID(r, "document", "Document not found.")
	if err != nil {
		return err
	}
	disposition := "inline"
	switch r.URL.Query().Get("download") {
	case "", "false":
	case "true":
		disposition = "attachment"
	default:
		return &service.Error{Kind: service.KindInvalid, Field: "download", Message: "Send true or false."}
	}
	doc, rc, err := s.svc.Shipments.OpenDocument(r.Context(), sh.TenantID, sh.ID, id)
	if err != nil {
		return err
	}
	defer rc.Close()
	serveDocument(w, doc, rc, disposition)
	return nil
}

func (s *Server) apiDeleteDocument(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	id, err := partID(r, "document", "Document not found.")
	if err == nil {
		err = s.svc.Shipments.DeleteDocument(r.Context(), apiActor(r), sh.ID, id)
	}
	if err != nil {
		return err
	}
	s.done(w, r, nil)
	return nil
}

// writeCharges answers with a shipment's charges as they are now.
func (s *Server) writeCharges(w http.ResponseWriter, r *http.Request, status int, sh shipments.Shipment) error {
	rows, total, err := s.svc.Shipments.Charges(r.Context(), sh.TenantID, sh.ID)
	if err != nil {
		return err
	}
	out := api.ShipmentCharges{Charges: make([]api.ShipmentCharge, len(rows)), TotalSantim: total}
	for i, c := range rows {
		out.Charges[i] = api.ShipmentCharge{Id: c.ID.Bytes, Description: c.Description, AmountSantim: c.AmountSantim, AddedAt: c.CreatedAt.Time.UTC()}
	}
	writeJSON(w, status, out)
	return nil
}

func (s *Server) apiCharges(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	return s.writeCharges(w, r, http.StatusOK, sh)
}

func (s *Server) apiAddCharge(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	var in api.NewCharge
	if err := decodeJSON(r, &in); err != nil {
		return err
	}
	if err := s.svc.Shipments.AddCharge(r.Context(), apiActor(r), sh.ID, in.Description, in.AmountSantim); err != nil {
		return renameFields(err, map[string]string{"amount": "amount_santim"})
	}
	return s.writeCharges(w, r, http.StatusCreated, sh)
}

func (s *Server) apiDeleteCharge(w http.ResponseWriter, r *http.Request, sh shipments.Shipment) error {
	id, err := partID(r, "charge", "Charge not found.")
	if err == nil {
		err = s.svc.Shipments.DeleteCharge(r.Context(), apiActor(r), sh.ID, id)
	}
	if err != nil {
		return err
	}
	s.done(w, r, nil)
	return nil
}
