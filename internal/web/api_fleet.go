package web

import (
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/driversync"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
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
		r.Get("/broadcasts", s.apiBroadcasts)
		r.Post("/broadcasts", asStaff(s.replays.Once(s.apiSendBroadcast)))

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*service.Principal).CanManageFleet))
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
			r.Use(s.requireAPIRole((*service.Principal).CanManageCompany))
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
func (s *Server) requireAPIRole(allowed func(*service.Principal) bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !allowed(principal(r)) {
				s.apiError(w, r, service.ErrUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// officeCode is a code with the office's words for it.
func officeCode(kind, code string) api.CodeLabel {
	return apihttp.Code(kind, code)
}

// askedTab is the tab a request names, one of codes; none is the first.
func askedTab(r *http.Request, codes []string) (string, error) {
	tab := r.URL.Query().Get("tab")
	switch {
	case tab == "":
		return codes[0], nil
	case !slices.Contains(codes, tab):
		return "", &service.Error{Kind: service.KindInvalid, Field: "tab", Message: "There is no tab " + strconv.Quote(tab) + "."}
	}
	return tab, nil
}

// askedPage reads page and per_page: 50 a page, at most 100.
func askedPage(r *http.Request) (page, perPage int) {
	page, _ = strconv.Atoi(r.URL.Query().Get("page"))
	perPage, _ = strconv.Atoi(r.URL.Query().Get("per_page"))
	if perPage <= 0 || perPage > 100 {
		perPage = 50
	}
	return max(page, 1), perPage
}

// vehicleType is a kind of vehicle with its words; nil when not recorded.
func vehicleType(t fleet.VehicleType) *api.CodeLabel {
	if t == "" {
		return nil
	}
	return new(apihttp.Code(text.KindVehicleType, t))
}

func vehicleRef(id uuid.UUID, plate string) *api.VehicleRef {
	if id == uuid.Nil {
		return nil
	}
	return &api.VehicleRef{Id: id, Plate: plate}
}

func connection(last *time.Time) api.CodeLabel {
	return apihttp.Code(text.KindConnection, driversync.ConnectionAt(last, time.Now()))
}

func intOf[T int16 | int32](v *T) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

// writeRecord answers with a record as page reads it, and its version.
func (s *Server) writeRecord(w http.ResponseWriter, r *http.Request, status int, id uuid.UUID, page func(*http.Request, uuid.UUID) (int32, any, error)) {
	version, out, err := page(r, id)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeVersioned(w, status, version, out)
}

// record answers a GET of the record the path names.
func (s *Server) record(w http.ResponseWriter, r *http.Request, page func(*http.Request, uuid.UUID) (int32, any, error)) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	s.writeRecord(w, r, http.StatusOK, id, page)
}

// renameFields is err with the fields it names as the API calls them, where
// a form calls them otherwise.
func renameFields(err error, names map[string]string) error {
	e, ok := service.AsError(err)
	if !ok || e.Field == "" {
		return err
	}
	name := func(f string) string {
		if n, ok := names[f]; ok {
			return n
		}
		return f
	}
	out := *e
	out.Field, out.Fields = name(e.Field), nil
	for f, m := range e.Fields {
		if out.Fields == nil {
			out.Fields = make(map[string]string, len(e.Fields))
		}
		out.Fields[name(f)] = m
	}
	return &out
}

// ---------------------------------------------------------------------------
// Messages to every driver on the road
// ---------------------------------------------------------------------------

func (s *Server) apiBroadcasts(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	drivers, err := s.svc.Shipments.DriversOnTheRoad(r.Context(), p.TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	sent, err := s.svc.Shipments.Broadcasts(r.Context(), p.TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	now := time.Now()
	out := api.Broadcasts{Recipients: make([]api.BroadcastRecipient, len(drivers)), QuickMessages: service.QuickMessages, Sent: make([]api.Broadcast, len(sent))}
	for i, d := range drivers {
		out.Recipients[i] = api.BroadcastRecipient{
			Id: d.ID, Name: d.FullName, Connection: connection(d.LastSyncAt), LastSyncAt: utc(d.LastSyncAt),
			Loads: int(d.Shipments), BySms: service.TextedToo(d, now),
		}
	}
	for i, b := range sent {
		out.Sent[i] = api.Broadcast{Id: b.ID, Body: b.Body, Sender: b.SenderName, At: b.CreatedAt.UTC(), Drivers: int(b.Recipients), BySms: int(b.BySms)}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiSendBroadcast(w http.ResponseWriter, r *http.Request) {
	var in api.NewBroadcast
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	res, err := s.svc.Shipments.Broadcast(r.Context(), actor(r), in.Body)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.BroadcastSent{Drivers: res.Drivers, BySms: res.BySMS})
}
