package web

import (
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/oapi-codegen/runtime/types"

	"github.com/kiflet/backend/internal/db"
	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	fleet "github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the pages about drivers, vehicles, the office's staff
// and messages to every driver, for Kiflet/web (docs/migration.md, phase 4,
// wave 4).

func (s *Server) mountFleetAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)

		// Everyone in the office sees the fleet, and may write to the
		// drivers on the road.
		r.Get("/drivers/roster", s.apiRoster)
		r.Get("/drivers/{id}", s.apiDriver)
		r.Get("/drivers/{id}/reports/{report}", s.apiDriverReport)
		r.With(apihttp.ReadablePages).Get("/vehicles", s.ops.ListVehicles)
		r.Get("/vehicles/{id}", s.ops.GetVehicle)
		r.Get("/broadcasts", s.apiBroadcasts)
		r.Post("/broadcasts", asStaff(s.replays.Once(s.apiSendBroadcast)))

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*service.Principal).CanManageFleet))
			r.Get("/drivers/options", s.apiDriverOptions)
			r.Post("/drivers", asStaff(s.replays.Once(s.apiCreateDriver)))
			r.Patch("/drivers/{id}", s.apiUpdateDriver)
			r.Post("/drivers/{id}/active", s.apiPersonActive(true))
			r.Post("/drivers/{id}/reset", s.apiPersonReset(true))
			r.Post("/drivers/{id}/licence-reminder", asStaff(s.ops.RemindLicence))
			r.Get("/vehicles/options", s.ops.GetVehicleOptions)
			r.Post("/vehicles", asStaff(s.replays.Once(s.ops.CreateVehicle)))
			r.Patch("/vehicles/{id}", asStaff(s.ops.UpdateVehicle))
		})

		r.Group(func(r chi.Router) {
			r.Use(s.requireAPIRole((*service.Principal).CanManageCompany))
			r.Post("/drivers/{id}/anonymise", s.apiPersonAnonymise(true))
			r.Get("/team", s.apiTeam)
			r.Post("/team", asStaff(s.replays.Once(s.apiInviteStaff)))
			r.Get("/team/{id}", s.apiStaff)
			r.Patch("/team/{id}", s.apiUpdateStaff)
			r.Post("/team/{id}/active", s.apiPersonActive(false))
			r.Post("/team/{id}/reset", s.apiPersonReset(false))
			r.Post("/team/{id}/anonymise", s.apiPersonAnonymise(false))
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

// licence is a driver's licence, which holds until a day; nil when no day is
// recorded.
func (s *Server) licence(until *time.Time) *api.Paper {
	if until == nil {
		return nil
	}
	return &api.Paper{Until: types.Date{Time: *until}, State: apihttp.Code(text.KindPaperState, s.licenceState(until))}
}

func (s *Server) licenceState(until *time.Time) fleet.PaperState {
	return fleet.StateOn(until, time.Now().In(s.cfg.Timezone))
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
	return officeCode(text.KindConnection, service.ConnectionState(database.OrZero(last), time.Now()))
}

func intOf[T int16 | int32](v *T) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

// ---------------------------------------------------------------------------
// Drivers
// ---------------------------------------------------------------------------

func (s *Server) places(r *http.Request) (api.PlanPlaces, error) {
	used, allowed, plan, err := s.svc.Tenants.DriverPlaces(r.Context(), principal(r).TenantID)
	return api.PlanPlaces{Used: int(used), Allowed: int(allowed), Plan: plan}, err
}

func (s *Server) rosterDriver(p *service.Principal, d driverRow) api.RosterDriver {
	out := api.RosterDriver{
		Id: d.ID, Name: d.FullName, Phone: d.Phone, Group: apihttp.Code(text.KindDriverGroup, d.Group),
		ActiveLoads: int(d.ActiveShipments), Vehicle: vehicleRef(database.OrZero(d.VehicleID), deref(d.VehiclePlate)),
		Connection: connection(d.LastSyncAt), LastSyncAt: utc(d.LastSyncAt), Battery: intOf(d.BatteryLevel),
		LocationOff: deref(d.TrackingPaused), Licence: s.licence(d.LicenceExpiresOn), Actions: []string{},
	}
	if d.CurrentShipmentID != uuid.Nil {
		out.CurrentLoad = &api.CurrentLoad{Id: d.CurrentShipmentID, TrackingNumber: d.CurrentTracking, Status: officeCode(text.KindStatus, d.CurrentStatus)}
	}
	if town, inside, ok := lastTown(d.ListDriversWithStatusRow); ok {
		out.LastSeen = &api.LastSeenAt{Town: town, Inside: inside, At: database.OrZero(d.PositionAt).UTC()}
	}
	if p.CanManageFleet() {
		out.Actions = append(out.Actions, "edit")
		if d.IsActive && d.Phone != nil && d.Licence.Urgent() {
			out.Actions = append(out.Actions, "remind_licence")
		}
	}
	return out
}

func (s *Server) apiRoster(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	codes := []string{"all"}
	for _, g := range fleet.DriverGroups {
		codes = append(codes, string(g))
	}
	tab, err := askedTab(r, codes)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	all, err := s.svc.Users.Drivers(r.Context(), p.TenantID, false, strings.TrimSpace(r.URL.Query().Get("q")))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.DriverRoster{Drivers: []api.RosterDriver{}, LicencesDue: []api.RosterDriver{}, Actions: []string{"message_drivers"}}
	if out.Places, err = s.places(r); err != nil {
		s.apiError(w, r, err)
		return
	}
	counts := map[string]int{}
	var shown, due []driverRow
	for _, d := range s.driverRows(all) {
		counts[string(d.Group)]++
		if d.Group != fleet.DriverInactive {
			counts["all"]++
			if d.Licence.Urgent() {
				due = append(due, d)
			}
		}
		if string(d.Group) == tab || tab == "all" && d.Group != fleet.DriverInactive {
			shown = append(shown, d)
		}
	}
	sort.SliceStable(due, func(i, j int) bool {
		return database.OrZero(due[i].LicenceExpiresOn).Before(database.OrZero(due[j].LicenceExpiresOn))
	})
	for _, d := range due {
		out.LicencesDue = append(out.LicencesDue, s.rosterDriver(p, d))
	}
	out.Page, out.PerPage = askedPage(r)
	out.Total, out.Tabs = len(shown), apihttp.Tabs(text.KindDriverGroup, codes, counts)
	for _, d := range apihttp.OnPage(shown, out.Page, out.PerPage) {
		out.Drivers = append(out.Drivers, s.rosterDriver(p, d))
	}
	if p.CanManageFleet() && !service.StandingOf(p, time.Now()).ReadOnly() {
		out.Actions = append(out.Actions, "add_driver")
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) apiDriverOptions(w http.ResponseWriter, r *http.Request) {
	vehicles, err := s.svc.Fleet.InService(r.Context(), s.pool, principal(r).TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.DriverOptions{Vehicles: make([]api.VehicleOption, len(vehicles))}
	if out.Places, err = s.places(r); err != nil {
		s.apiError(w, r, err)
		return
	}
	for i, v := range vehicles {
		out.Vehicles[i] = api.VehicleOption{Id: v.ID, Plate: v.Plate, Type: vehicleType(v.Type)}
	}
	writeJSON(w, http.StatusOK, out)
}

// driverPage is a driver as the API answers with them, and their version.
func (s *Server) driverPage(r *http.Request, id uuid.UUID) (int32, any, error) {
	p := principal(r)
	d, err := s.svc.Users.Driver(r.Context(), p.TenantID, id)
	if err != nil {
		return 0, nil, err
	}
	u, perf := d.Driver, d.Performance
	out := api.DriverDetail{
		Id: u.ID, Name: u.FullName, Phone: u.Phone, Active: u.IsActive, DetailsRemovedAt: utc(u.AnonymisedAt),
		Group:   apihttp.Code(text.KindDriverGroup, fleet.GroupDriver(u.IsActive, d.Counts.Active, d.Status.OnDuty)),
		Licence: s.licence(u.LicenceExpiresOn),
		Figures: api.DriverFigures{
			ActiveLoads: int(d.Counts.Active), DeliveredToday: int(d.Counts.Today), DeliveredThisMonth: int(d.Counts.Month), DeliveredInAll: int(d.Counts.Total),
		},
		Last30Days: api.DriverRecord{
			Delivered: int(perf.Delivered), OnTime: int(perf.OnTime), WithDueTime: int(perf.WithEta), Issues: int(perf.WithIssues),
			OnTimeRate: onTimeRate(perf.OnTime, perf.WithEta), AverageTransitHours: transitHours(perf.AvgHours),
		},
		LastSignInAt: utc(u.LastLoginAt), RecentShipments: make([]api.ShipmentLine, len(d.Recent)),
		Reports: make([]api.DriverReport, len(d.Reports)), Actions: driverActions(p, u, s.licenceState(u.LicenceExpiresOn).Urgent()),
	}
	if d.Vehicle != nil {
		out.Vehicle = vehicleRef(d.Vehicle.ID, d.Vehicle.Plate)
	}
	if l := d.Location; l != nil {
		out.Position = &api.DriverPosition{Lat: l.Latitude, Lng: l.Longitude, At: l.RecordedAt.UTC()}
		if l.SpeedKph != nil {
			kph := float64(*l.SpeedKph)
			out.Position.SpeedKph = &kph
		}
	}
	for i, sh := range d.Recent {
		out.RecentShipments[i] = api.ShipmentLine{
			Id: sh.ID, TrackingNumber: sh.TrackingNumber, Customer: sh.CustomerName, Driver: &u.FullName,
			Origin: deref(sh.OriginCity), Destination: deref(sh.DestinationCity), Status: officeCode(text.KindStatus, sh.Status),
			CreatedAt: sh.CreatedAt.UTC(), DeliveredAt: utc(sh.ActualDelivery),
		}
	}
	for i, rep := range d.Reports {
		out.Reports[i] = api.DriverReport{Id: rep.ID, At: rep.CreatedAt.UTC()}
		if rep.App.Version != "" {
			out.Reports[i].AppVersion = &rep.App.Version
		}
	}
	if m := d.Device; m != nil && u.AnonymisedAt == nil {
		out.App = &api.DriverApp{
			Connection: connection(m.LastSyncAt), LastSyncAt: database.OrZero(m.LastSyncAt).UTC(), Battery: intOf(m.BatteryLevel),
			LocationOff: m.TrackingPaused, PowerSaving: m.PowerSaving, Waiting: int(deref(m.PendingSyncCount)),
			StorageKb: intOf(m.StorageUsedKb), Language: u.Language, Facts: []api.PhoneFact{},
		}
		// Two minutes either way is a clock that is right.
		if off := deref(m.ClockOffsetSeconds); off > 120 || off < -120 {
			out.App.ClockOffBySeconds = intOf(&off)
		}
		for _, f := range phoneFacts(d.Phones, time.Now()) {
			out.App.Facts = append(out.App.Facts, api.PhoneFact{Name: f.Name, Value: f.Value, Warn: f.Warn})
		}
	}
	return u.Version, out, nil
}

// driverActions are what someone may do about a driver. Deactivating one
// who carries loads is offered and refused with the reason.
func driverActions(p *service.Principal, u db.User, licenceDue bool) []string {
	out := []string{}
	if !p.CanManageFleet() || u.AnonymisedAt != nil {
		return out
	}
	out = append(out, "edit", "reset_pin")
	if !u.IsActive {
		out = append(out, "reactivate")
		if p.CanManageCompany() {
			out = append(out, "anonymise")
		}
		return out
	}
	out = append(out, "deactivate")
	if licenceDue && u.Phone != nil {
		out = append(out, "remind_licence")
	}
	return out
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

func (s *Server) apiDriver(w http.ResponseWriter, r *http.Request) { s.record(w, r, s.driverPage) }

func (s *Server) apiDriverReport(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	report, rerr := pathID(r, "report")
	if err != nil || rerr != nil {
		s.apiNotFound(w, r)
		return
	}
	raw, err := s.svc.Users.Diagnostics(r.Context(), principal(r).TenantID, id, report)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, raw)
}

// apiDriverChange is a driver's details, or some of them: a field left out
// stays as it is, and null removes the vehicle or the licence's date.
type apiDriverChange struct {
	FullName  *string          `json:"full_name"`
	Phone     *string          `json:"phone"`
	VehicleID optional[string] `json:"vehicle_id"`
	Licence   optional[string] `json:"licence_expires_on"`
}

func (in apiDriverChange) apply(to *service.PersonInput) {
	set(&to.FullName, in.FullName)
	set(&to.Phone, in.Phone)
	setOptional(&to.VehicleID, in.VehicleID)
	setOptional(&to.LicenceExpires, in.Licence)
}

// set changes to when there is a value to change it to.
func set[T any](to *T, v *T) {
	if v != nil {
		*to = *v
	}
}

// setOptional changes to when the field was sent; null empties it.
func setOptional[T any](to *T, v optional[T]) {
	if v.Set {
		*to = deref(v.Value)
	}
}

func (s *Server) apiCreateDriver(w http.ResponseWriter, r *http.Request) {
	var in apiDriverChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	var person service.PersonInput
	in.apply(&person)
	acct, err := s.svc.Users.CreateDriver(r.Context(), principal(r), person, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeAdded(w, acct, "/api/v1/drivers/")
}

func (s *Server) apiUpdateDriver(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in apiDriverChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	if _, err := s.svc.Users.UpdateDriver(ifMatch(r), principal(r), id, in.apply, clientInfo(r)); err != nil {
		s.changeRefused(w, r, err, func() (int32, any, error) { return s.driverPage(r, id) })
		return
	}
	s.writeRecord(w, r, http.StatusOK, id, s.driverPage)
}

// ---------------------------------------------------------------------------
// What drivers and staff have in common
// ---------------------------------------------------------------------------

// credential is a PIN or password just issued, to show this once.
func (s *Server) credential(u db.User, value string, texted bool) api.Credential {
	c := api.Credential{Kind: "password", Value: &value, SignInAs: deref(u.Email), SignInAt: s.cfg.PublicURL + "/login"}
	if u.Role == model.RoleDriver {
		c.Kind, c.SignInAs, c.SignInAt = "pin", deref(u.Phone), s.cfg.PublicURL+"/driver/"
	}
	if c.SignInAs == "" {
		c.SignInAs = deref(u.Phone)
	}
	if texted {
		to := phone.Mask(deref(u.Phone))
		c.TextedTo = &to
	}
	return c
}

// writeAdded answers with someone just added and how they sign in. The
// credential is shown this once, so a replay's answer, which is kept for a
// day, is without it.
func (s *Server) writeAdded(w http.ResponseWriter, acct *service.NewAccount, path string) {
	out := api.PersonAdded{Id: acct.User.ID, Name: acct.User.FullName, Credential: s.credential(acct.User, acct.Credential, acct.Texted)}
	kept := out
	kept.Credential.Value = nil
	apihttp.KeepForReplays(w, kept)
	w.Header().Set("Location", path+acct.User.ID.String())
	writeJSON(w, http.StatusCreated, out)
}

// personOf is the driver, or the member of staff, a path names; someone of
// the other kind isn't found. ok is false when it has answered.
func (s *Server) personOf(w http.ResponseWriter, r *http.Request, driver bool) (u db.User, ok bool) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return u, false
	}
	u, err = s.svc.Users.Get(r.Context(), principal(r).TenantID, id)
	if err != nil {
		s.apiError(w, r, err)
		return u, false
	}
	if (u.Role == model.RoleDriver) != driver {
		s.apiNotFound(w, r)
		return u, false
	}
	return u, true
}

func (s *Server) personPage(driver bool) func(*http.Request, uuid.UUID) (int32, any, error) {
	if driver {
		return s.driverPage
	}
	return s.staffPage
}

func (s *Server) apiPersonActive(driver bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.personOf(w, r, driver)
		if !ok {
			return
		}
		var in struct {
			Active *bool `json:"active"`
		}
		err := decodeJSON(r, &in)
		if err == nil && in.Active == nil {
			err = &service.Error{Kind: service.KindInvalid, Field: "active", Message: "Say whether they can sign in: true or false."}
		}
		if err == nil {
			err = s.svc.Users.SetActive(r.Context(), principal(r), u.ID, *in.Active, clientInfo(r))
		}
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		s.writeRecord(w, r, http.StatusOK, u.ID, s.personPage(driver))
	}
}

func (s *Server) apiPersonReset(driver bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.personOf(w, r, driver)
		if !ok {
			return
		}
		value, texted, err := s.svc.Auth.ResetCredential(r.Context(), principal(r), u.ID, clientInfo(r))
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, s.credential(u, value, texted))
	}
}

func (s *Server) apiPersonAnonymise(driver bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.personOf(w, r, driver)
		if !ok {
			return
		}
		if _, err := s.svc.Data.AnonymisePerson(r.Context(), principal(r), u.ID, clientInfo(r)); err != nil {
			s.apiError(w, r, err)
			return
		}
		s.writeRecord(w, r, http.StatusOK, u.ID, s.personPage(driver))
	}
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
// The office's staff
// ---------------------------------------------------------------------------

func teamMember(p *service.Principal, u db.User) api.TeamMember {
	out := api.TeamMember{
		Id: u.ID, Name: u.FullName, Email: u.Email, Phone: u.Phone, Role: officeCode(text.KindRole, u.Role), You: u.ID == p.UserID,
		Active: u.IsActive, InvitedAt: u.CreatedAt.UTC(), LastSignInAt: utc(u.LastLoginAt), DetailsRemovedAt: utc(u.AnonymisedAt),
		Actions: []string{},
	}
	switch {
	case u.AnonymisedAt != nil:
	case out.You:
		out.Actions = append(out.Actions, "edit")
	case u.IsActive:
		out.Actions = append(out.Actions, "edit", "change_role", "reset_password", "deactivate")
	default:
		out.Actions = append(out.Actions, "edit", "change_role", "reset_password", "reactivate", "anonymise")
	}
	return out
}

func (s *Server) apiTeam(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	staff, err := s.svc.Users.Staff(r.Context(), p.TenantID)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	members, waiting, former := groupStaff(staff, r.URL.Query().Get("q"))
	out := api.Team{Roles: make([]api.RoleOption, len(model.StaffRoles))}
	for list, people := range map[*[]api.TeamMember][]db.User{&out.Members: members, &out.Waiting: waiting, &out.Former: former} {
		*list = make([]api.TeamMember, len(people))
		for i, u := range people {
			(*list)[i] = teamMember(p, u)
		}
	}
	for i, role := range model.StaffRoles {
		l := officeCode(text.KindRole, role)
		out.Roles[i] = api.RoleOption{Code: role, Label: l.Label, Can: text.Label(text.English, text.Office, text.KindRoleHelp, role)}
	}
	writeJSON(w, http.StatusOK, out)
}

// staffPage is someone on the staff as the API answers with them, and
// their version. A driver isn't found.
func (s *Server) staffPage(r *http.Request, id uuid.UUID) (int32, any, error) {
	p := principal(r)
	u, err := s.svc.Users.Get(r.Context(), p.TenantID, id)
	if err == nil && u.Role == model.RoleDriver {
		err = &service.Error{Kind: service.KindNotFound, Message: "Person not found."}
	}
	if err != nil {
		return 0, nil, err
	}
	return u.Version, teamMember(p, u), nil
}

func (s *Server) apiStaff(w http.ResponseWriter, r *http.Request) { s.record(w, r, s.staffPage) }

func (s *Server) apiInviteStaff(w http.ResponseWriter, r *http.Request) {
	var in api.NewStaff
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	acct, err := s.svc.Users.CreateStaff(r.Context(), principal(r), service.PersonInput{
		FullName: in.FullName, Email: deref(in.Email), Phone: deref(in.Phone), Role: in.Role,
	}, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.writeAdded(w, acct, "/api/v1/team/")
}

func (s *Server) apiUpdateStaff(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.StaffChange
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	change := func(to *service.PersonInput) {
		set(&to.FullName, in.FullName)
		set(&to.Email, in.Email)
		set(&to.Phone, in.Phone)
		set(&to.Role, in.Role)
	}
	if _, err := s.svc.Users.UpdateStaff(ifMatch(r), principal(r), id, change, clientInfo(r)); err != nil {
		s.changeRefused(w, r, err, func() (int32, any, error) { return s.staffPage(r, id) })
		return
	}
	s.writeRecord(w, r, http.StatusOK, id, s.staffPage)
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
