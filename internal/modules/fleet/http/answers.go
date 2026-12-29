package http

import (
	"time"

	"github.com/oapi-codegen/runtime/types"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/fleet/app"
	"github.com/kiflet/backend/internal/modules/fleet/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// row is a vehicle on the vehicles page.
func (h *Handler) row(v domain.ListedVehicle, caller *identity.Principal) api.VehicleRow {
	return api.VehicleRow{
		Id: v.ID, Plate: v.Plate, Type: typeOf(v.Vehicle), CapacityKg: capacityOf(v.Vehicle),
		Group:     apihttp.Code(text.KindVehicleGroup, v.Group()),
		Drivers:   v.Drivers,
		Insurance: h.paper(v.InsuredUntil), Inspection: h.paper(v.InspectionDue),
		Actions: actions(caller),
	}
}

// detail is a vehicle's page.
func (h *Handler) detail(p app.VehiclePage, caller *identity.Principal) api.VehicleDetail {
	v := p.Vehicle.Vehicle
	out := api.VehicleDetail{
		Id: p.ID, Plate: v.Plate, Type: typeOf(v), CapacityKg: capacityOf(v), InService: v.InService,
		Insurance: h.paper(v.InsuredUntil), Inspection: h.paper(v.InspectionDue),
		Drivers:         make([]api.VehicleDriver, len(p.Drivers)),
		RecentShipments: loadsOf(p.Loads),
		Actions:         actions(caller),
	}
	for i, d := range p.Drivers {
		out.Drivers[i] = api.VehicleDriver{Id: d.ID, Name: d.Name, Active: d.Active}
	}
	return out
}

// loadsOf are the loads that a vehicle or a driver carried.
func loadsOf(loads []fleet.Load) []api.ShipmentLine {
	out := make([]api.ShipmentLine, len(loads))
	for i, l := range loads {
		out[i] = api.ShipmentLine{
			Id: l.ID, TrackingNumber: l.TrackingNumber, Customer: l.Customer, Driver: l.Driver,
			Origin: l.Origin, Destination: l.Destination, Status: apihttp.Code(text.KindStatus, l.Status),
			CreatedAt: l.CreatedAt.UTC(), DeliveredAt: apihttp.UTC(l.DeliveredAt),
		}
	}
	return out
}

// papersDue are the papers that have to be renewed.
func papersDue(due []domain.PaperOnList) []api.VehiclePaperDue {
	out := make([]api.VehiclePaperDue, len(due))
	for i, d := range due {
		out[i] = api.VehiclePaperDue{
			Vehicle: api.VehicleRef{Id: d.Vehicle.ID, Plate: d.Vehicle.Plate},
			Paper:   apihttp.Code(text.KindPaper, d.Paper), State: apihttp.Code(text.KindPaperState, d.State),
			Until: types.Date{Time: d.Until}, OnRoad: d.Vehicle.OnRoad, Drivers: d.Vehicle.Drivers,
		}
	}
	return out
}

// paper is a paper that holds until a day; nil when no day is recorded.
func (h *Handler) paper(until *time.Time) *api.Paper {
	if until == nil {
		return nil
	}
	return &api.Paper{
		Until: types.Date{Time: *until}, State: apihttp.Code(text.KindPaperState, domain.StateOn(until, h.today())),
	}
}

func typeOf(v domain.Vehicle) *api.CodeLabel {
	if v.Type == "" {
		return nil
	}
	return new(apihttp.Code(text.KindVehicleType, v.Type))
}

func capacityOf(v domain.Vehicle) *float64 {
	if v.CapacityKg == 0 {
		return nil
	}
	return new(v.CapacityKg)
}

// actions are what the caller may do with a vehicle.
func actions(caller *identity.Principal) []string {
	if caller.CanManageFleet() {
		return []string{"edit"}
	}
	return []string{}
}

// valueOf is what p points to, or the zero value for a field left out.
func valueOf[T any](p *T) T {
	if p == nil {
		return *new(T)
	}
	return *p
}
