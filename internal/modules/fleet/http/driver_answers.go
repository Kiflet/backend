package http

import (
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
)

// clockRight is how far off a phone's clock is still right.
const clockRight = 2 * time.Minute

func placesOf(p fleet.Places) api.PlanPlaces {
	return api.PlanPlaces{Used: int(p.Used), Allowed: int(p.Allowed), Plan: p.Plan}
}

// onRoster are drivers on the drivers page.
func (h *Handler) onRoster(drivers []domain.ListedDriver, caller *identity.Principal) []api.RosterDriver {
	out := make([]api.RosterDriver, len(drivers))
	for i, d := range drivers {
		out[i] = h.rosterDriver(d, caller)
	}
	return out
}

func (h *Handler) rosterDriver(d domain.ListedDriver, caller *identity.Principal) api.RosterDriver {
	out := api.RosterDriver{
		Id: d.ID, Name: d.Name, Phone: d.Phone, Group: apihttp.Code(text.KindDriverGroup, d.Group()),
		ActiveLoads: int(d.Loads), Vehicle: vehicleOf(d), Licence: h.paper(d.LicenceUntil),
		Connection: h.connection(d.LastSyncAt()), LastSyncAt: apihttp.UTC(d.LastSyncAt()), Actions: []string{},
	}
	if d.App != nil {
		out.Battery, out.LocationOff = intOf(d.App.Battery), d.App.LocationOff
	}
	if d.Load != nil {
		out.CurrentLoad = &api.CurrentLoad{
			Id: d.Load.ID, TrackingNumber: d.Load.TrackingNumber, Status: apihttp.Code(text.KindStatus, d.Load.Status),
		}
	}
	if seen := d.LastSeen(h.today()); seen != nil {
		out.LastSeen = &api.LastSeenAt{Town: seen.Town, Inside: seen.Inside, At: seen.At.UTC()}
	}
	if caller.CanManageFleet() {
		out.Actions = append(out.Actions, "edit")
		if d.Active && h.remindable(d) {
			out.Actions = append(out.Actions, "remind_licence")
		}
	}
	return out
}

// remindable is whether a driver has a licence to renew, and a phone to be told
// so on.
func (h *Handler) remindable(d domain.ListedDriver) bool {
	return d.Phone != nil && domain.StateOn(d.LicenceUntil, h.today()).Urgent()
}

// driverDetail is a driver's page.
func (h *Handler) driverDetail(p app.DriverPage, caller *identity.Principal) api.DriverDetail {
	out := api.DriverDetail{
		Id: p.ID, Name: p.Name, Phone: p.Phone, Active: p.Active, DetailsRemovedAt: apihttp.UTC(p.DetailsRemovedAt),
		Group: apihttp.Code(text.KindDriverGroup, p.Now.Group()), Licence: h.paper(p.Now.LicenceUntil),
		Vehicle: vehicleOf(p.Now), LastSignInAt: apihttp.UTC(p.LastSignIn),
		Figures: api.DriverFigures{
			ActiveLoads: int(p.Record.Active), DeliveredToday: int(p.Record.DeliveredToday),
			DeliveredThisMonth: int(p.Record.DeliveredThisMonth), DeliveredInAll: int(p.Record.DeliveredInAll),
		},
		Last30Days:      recordOf(p.Record.Lately),
		RecentShipments: loadsOf(p.Loads),
		Reports:         make([]api.DriverReport, len(p.Reports)),
		Actions:         h.driverActions(p, caller),
	}
	for i := range out.RecentShipments {
		out.RecentShipments[i].Driver = &p.Name
	}
	if at := p.Position; at != nil {
		out.Position = &api.DriverPosition{Lat: at.Lat, Lng: at.Lng, SpeedKph: at.SpeedKph, At: at.At.UTC()}
	}
	for i, r := range p.Reports {
		out.Reports[i] = api.DriverReport{Id: r.ID, At: r.CreatedAt.UTC()}
		if r.App.Version != "" {
			out.Reports[i].AppVersion = &r.App.Version
		}
	}
	if p.Now.App != nil && p.DetailsRemovedAt == nil {
		out.App = h.driverApp(p)
	}
	return out
}

func recordOf(w fleet.Work) api.DriverRecord {
	out := api.DriverRecord{
		Delivered: int(w.Delivered), OnTime: int(w.OnTime), WithDueTime: int(w.WithDueTime), Issues: int(w.Issues),
		OnTimeRate: w.OnTimeRate(),
	}
	if w.AverageHours > 0 {
		out.AverageTransitHours = &w.AverageHours
	}
	return out
}

// driverApp is the driver's app, and what the phone it is on says of itself.
func (h *Handler) driverApp(p app.DriverPage) *api.DriverApp {
	a := p.Now.App
	out := &api.DriverApp{
		Connection: h.connection(&a.LastSyncAt), LastSyncAt: a.LastSyncAt.UTC(), Battery: intOf(a.Battery),
		LocationOff: a.LocationOff, PowerSaving: a.PowerSaving, Waiting: int(a.Waiting), StorageKb: intOf(a.StorageKB),
		Language: p.Now.Language, Facts: []api.PhoneFact{},
	}
	if a.ClockOff.Abs() > clockRight {
		out.ClockOffBySeconds = new(int(a.ClockOff / time.Second))
	}
	if len(p.Phones) > 0 {
		out.Facts = phoneFacts(p.Phones, h.today())
	}
	return out
}

// driverActions are what the caller may do about a driver. To deactivate one who
// carries loads is offered, and refused with the reason.
func (h *Handler) driverActions(p app.DriverPage, caller *identity.Principal) []string {
	if !caller.CanManageFleet() || p.DetailsRemovedAt != nil {
		return []string{}
	}
	out := []string{"edit", "reset_pin"}
	if !p.Active {
		out = append(out, "reactivate")
		if caller.CanManageCompany() {
			out = append(out, "anonymise")
		}
		return out
	}
	out = append(out, "deactivate")
	if h.remindable(p.Now) {
		out = append(out, "remind_licence")
	}
	return out
}

// pin is the PIN that a driver was just given, to show this once.
func (h *Handler) pin(to identity.Added) api.Credential {
	c := api.Credential{
		Kind: "pin", Value: &to.Value, SignInAs: valueOf(to.Phone), SignInAt: h.site + "/driver/",
	}
	if to.Texted {
		c.TextedTo = new(phone.Mask(valueOf(to.Phone)))
	}
	return c
}

func (h *Handler) connection(last *time.Time) api.CodeLabel {
	return apihttp.Code(text.KindConnection, driversync.ConnectionAt(last, h.today()))
}

// vehicleOf is the vehicle a driver usually takes.
func vehicleOf(d domain.ListedDriver) *api.VehicleRef {
	if d.Vehicle == nil {
		return nil
	}
	return &api.VehicleRef{Id: d.Vehicle.ID, Plate: d.Vehicle.Plate}
}

func intOf(n *int32) *int {
	if n == nil {
		return nil
	}
	return new(int(*n))
}
