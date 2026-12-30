package http

import (
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// filterOf is what a request narrows the office's list by. One it can't read is
// refused and not passed over, since every load would pass for those asked for.
func (h *Handler) filterOf(p api.GetShipmentBoardParams) (app.Filter, error) {
	f := app.Filter{
		Statuses: database.OrZero(p.Status),
		Priority: string(database.OrZero(p.Priority)),
		Origin:   database.OrZero(p.Origin), Destination: database.OrZero(p.Destination),
		Search: database.OrZero(p.Q),
		Sort:   string(database.OrZero(p.Sort)),
	}
	tab, err := apihttp.Tab(p.Tab, domain.Tabs)
	if err != nil {
		return f, err
	}
	if err := checkStatuses(f.Statuses); err != nil {
		return f, err
	}
	if len(f.Statuses) == 0 {
		f.Statuses = domain.TabStatuses(tab)
	}
	if f.DriverID, err = chosen("driver", p.Driver); err != nil {
		return f, err
	}
	if f.VehicleID, err = chosen("vehicle", p.Vehicle); err != nil {
		return f, err
	}
	if f.From, err = h.dayOf("from", p.From); err != nil {
		return f, err
	}
	if f.Until, err = h.dayOf("to", p.To); err != nil {
		return f, err
	}
	if f.Until != nil { // that day is included
		f.Until = new(f.Until.AddDate(0, 0, 1))
	}
	return f, checkPriorityAndSort(f)
}

func checkPriorityAndSort(f app.Filter) error {
	if f.Priority != "" && !slices.Contains(domain.Priorities, f.Priority) {
		return apperror.Invalid("priority", "Choose a priority.")
	}
	if f.Sort != "" && !slices.Contains(domain.Sorts, f.Sort) {
		return apperror.Invalid("sort", "The list can't be sorted by "+strconv.Quote(f.Sort)+".")
	}
	return nil
}

func checkStatuses(asked []string) error {
	for _, status := range asked {
		if !domain.IsValidStatus(status) {
			return apperror.Invalid("status", "Unknown status "+strconv.Quote(status)+".")
		}
	}
	return nil
}

// chosen is the ID of the driver or the vehicle that a list is narrowed to, and
// zero for none.
func chosen(what string, asked *string) (uuid.UUID, error) {
	if database.OrZero(asked) == "" {
		return uuid.Nil, nil
	}
	id, err := uuid.Parse(*asked)
	if err != nil {
		return uuid.Nil, apperror.Invalid(what, "Choose one of your "+what+"s.")
	}
	return id, nil
}

// dayOf is when a day begins where the companies are, and nil for none.
func (h *Handler) dayOf(field string, asked *string) (*time.Time, error) {
	if database.OrZero(asked) == "" {
		return nil, nil //nolint:nilnil // no day is what was asked for
	}
	day, err := time.ParseInLocation(time.DateOnly, *asked, h.zone)
	if err != nil {
		return nil, apperror.Invalid(field, "Write the day as 2026-11-20.")
	}
	return &day, nil
}
