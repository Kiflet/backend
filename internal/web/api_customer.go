package web

import (
	"cmp"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/customer"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the pages customers see, for Kiflet/web: tracking a
// load, finding a phone's loads, and confirming a delivery. The customer
// module (internal/modules/customer) has the rules.

// mountCustomerAPI adds them to /api/v1.
func (s *Server) mountCustomerAPI(r chi.Router, lookup, strict func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly)
		r.With(lookup).Get("/track/{number}", s.apiTrack)
		r.With(strict).Post("/track/phone", s.apiTrackPhone)
		r.With(strict).Post("/track/phone/verify", s.apiTrackPhoneVerify)
		r.With(lookup).Get("/track/mine", s.apiTrackMine)
		r.With(lookup).Get("/confirm/{token}", s.apiConfirmation)
		r.With(strict).Post("/confirm/{token}", s.apiConfirmationAnswer)
		r.With(lookup).Get("/confirm/{token}/media/{n}", s.apiConfirmationMedia)
	})
}

// appOnly keeps an operation tagged app for Kiflet/web (docs/architecture.md,
// section 11, "Who may call what"): a request with an Authorization header,
// an API key or a driver's token, is refused, so that no integration comes
// to rely on what changes with the web app.
func appOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			writeJSONError(w, r, http.StatusForbidden, "forbidden", "This operation is for Kiflet's own pages. The ones for API keys are in the API's documentation.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// askedLang is the language chosen with ?lang=, or "".
func askedLang(r *http.Request) string {
	if l := r.URL.Query().Get("lang"); text.Valid(l) {
		return l
	}
	return ""
}

// customerLang is the language to answer a customer's call in when no
// company is known to go by: the one chosen, else the browser's, else
// English. The pages' cookie isn't read: the web app sends what its reader
// chose.
func customerLang(r *http.Request) string {
	return cmp.Or(askedLang(r), text.Accept(r.Header.Get("Accept-Language")), text.English)
}

// customerCall reports whether the request is for one of these operations.
func customerCall(r *http.Request) bool {
	return strings.HasPrefix(r.URL.Path, "/api/v1/track/") || strings.HasPrefix(r.URL.Path, "/api/v1/confirm/")
}

// statusCode is a status in the customer's words.
func statusCode(lang, status string) api.CodeLabel {
	return api.CodeLabel{Code: status, Label: text.Status(lang, status)}
}

func (s *Server) apiTrack(w http.ResponseWriter, r *http.Request) {
	t, err := s.svc.Customers.Track(r.Context(), chi.URLParam(r, "number"), askedLang(r))
	if err != nil {
		s.apiErrorIn(w, r, customerLang(r), err)
		return
	}
	out := api.TrackedShipment{
		TrackingNumber: t.TrackingNumber, Language: t.Lang,
		Carrier: api.Carrier{Name: t.CompanyName, Phone: t.CompanyPhone},
		Status:  api.CodeLabel{Code: t.Status, Label: t.StatusLabel}, Late: t.Late,
		Origin: trackedPlace(t.Origin, t.OriginLat, t.OriginLng), Destination: trackedPlace(t.Destination, t.DestLat, t.DestLng),
		ExpectedAt: utc(t.ETA), DeliveredAt: utc(t.DeliveredAt), Confirmed: t.Confirmed, ConfirmByText: t.ConfirmByText,
		Steps: make([]api.TrackingStep, len(t.Steps)), Updates: make([]api.TrackingUpdate, len(t.Updates)),
	}
	if t.KmLeft > 0 {
		out.KmLeft = &t.KmLeft
	}
	if p := t.LastSeen; p != nil {
		out.LastSeen = &api.RoughPosition{Place: p.Near, Lat: p.Lat, Lng: p.Lng, At: p.At.UTC()}
	}
	for i, st := range t.Steps {
		state := api.Next
		switch {
		case st.Current:
			state = api.Now
		case st.Done:
			state = api.Done
		}
		out.Steps[i] = api.TrackingStep{Code: st.Code, Label: st.Label, State: state, At: utc(st.At)}
	}
	for i, u := range t.Updates {
		out.Updates[i] = api.TrackingUpdate{At: u.At.UTC(), Event: api.CodeLabel{Code: u.Code, Label: u.Label}, Detail: u.Detail}
	}
	writeJSON(w, http.StatusOK, out)
}

// trackedPlace is a town with its coordinates, when it is one we know.
func trackedPlace(town string, lat, lng float64) api.TrackedPlace {
	p := api.TrackedPlace{Town: town}
	if lat != 0 || lng != 0 {
		p.Lat, p.Lng = &lat, &lng
	}
	return p
}

// utc is a time as the API sends it.
func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (s *Server) apiTrackPhone(w http.ResponseWriter, r *http.Request) {
	lang := customerLang(r)
	var in api.RequestTrackingCodeJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	p, err := s.svc.Customers.RequestCode(r.Context(), in.Phone, lang)
	if err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"phone": p})
}

func (s *Server) apiTrackPhoneVerify(w http.ResponseWriter, r *http.Request) {
	lang := customerLang(r)
	var in api.VerifyTrackingCodeJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	token, err := s.svc.Customers.VerifyCode(r.Context(), in.Phone, in.Code)
	if err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	s.setLookupCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expires_at": time.Now().Add(customer.LookupTTL).UTC()})
}

func (s *Server) apiTrackMine(w http.ResponseWriter, r *http.Request) {
	lang := customerLang(r)
	p, ok := s.lookupPhone(r)
	if !ok {
		s.apiErrorIn(w, r, lang, customer.ErrLookupExpired)
		return
	}
	loads, err := s.svc.Customers.Loads(r.Context(), p)
	if err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	out := make([]api.TrackedShipmentSummary, len(loads))
	for i, l := range loads {
		out[i] = api.TrackedShipmentSummary{
			TrackingNumber: l.TrackingNumber, Carrier: l.CompanyName, Status: statusCode(lang, l.Status),
			Origin: l.Origin, Destination: l.Destination,
			BookedAt: l.BookedAt.UTC(), ExpectedAt: utc(l.ETA), DeliveredAt: utc(l.DeliveredAt),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"language": lang, "phone": phone.Mask(p), "shipments": out})
}

func (s *Server) apiConfirmation(w http.ResponseWriter, r *http.Request) {
	d, err := s.svc.Customers.Delivery(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		s.apiErrorIn(w, r, customerLang(r), err)
		return
	}
	writeJSON(w, http.StatusOK, deliveryConfirmation(cmp.Or(askedLang(r), d.Lang), d))
}

func (s *Server) apiConfirmationAnswer(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	// The answer is in the language the page is in.
	d, err := s.svc.Customers.Delivery(r.Context(), token)
	if err != nil {
		s.apiErrorIn(w, r, customerLang(r), err)
		return
	}
	lang := cmp.Or(askedLang(r), d.Lang)
	var in api.DeliveryAnswer
	if err := decodeJSON(r, &in); err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	if in.Answer != api.Received && in.Answer != api.Problem {
		s.apiErrorIn(w, r, lang, &service.Error{Kind: service.KindInvalid, Field: "answer", Message: "The answer is received or problem."})
		return
	}
	var note string
	if in.Note != nil {
		note = *in.Note
	}
	if err := s.svc.Customers.Answer(r.Context(), token, in.Answer == api.Received, note); err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	if d, err = s.svc.Customers.Delivery(r.Context(), token); err != nil {
		s.apiErrorIn(w, r, lang, err)
		return
	}
	writeJSON(w, http.StatusOK, deliveryConfirmation(lang, d))
}

func deliveryConfirmation(lang string, d *customer.Delivery) api.DeliveryConfirmation {
	out := api.DeliveryConfirmation{
		TrackingNumber: d.TrackingNumber, Language: lang,
		Carrier: api.Carrier{Name: d.CompanyName, Phone: d.CompanyPhone}, Status: statusCode(lang, d.Status),
		Origin: d.Origin, Destination: d.Destination, Cargo: d.Cargo, DeliveredAt: utc(d.DeliveredAt),
		ConfirmedAt: utc(d.ConfirmedAt), Problem: d.Problem,
		Media: []api.DeliveryMedia{}, Actions: []api.DeliveryConfirmationActions{},
	}
	for _, a := range d.Actions() {
		out.Actions = append(out.Actions, api.DeliveryConfirmationActions(a))
	}
	if p := d.Proof; p != nil {
		out.ReceivedBy = p.ReceivedBy
		if p.Signature {
			out.Media = append(out.Media, api.DeliveryMedia{N: 0, Kind: api.Signature})
		}
		for _, n := range p.Photos {
			out.Media = append(out.Media, api.DeliveryMedia{N: n, Kind: api.Photo})
		}
	}
	return out
}

func (s *Server) apiConfirmationMedia(w http.ResponseWriter, r *http.Request) {
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil {
		n = -1 // no picture has it
	}
	picture, err := s.svc.Customers.ProofFile(r.Context(), chi.URLParam(r, "token"), n)
	if err == nil {
		err = apihttp.WritePicture(w, picture.ContentType, picture.Content)
	}
	if err != nil {
		s.apiErrorIn(w, r, customerLang(r), err)
	}
}
