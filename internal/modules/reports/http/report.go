package http

import (
	"context"
	"net/http"
	"time"

	"github.com/oapi-codegen/runtime/types"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/app"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
)

// Asked reads what a report is asked for: the driver whom no one chose, which the page's form
// sends as an empty one, is every driver, and what can't be read is refused in the report's
// own words.
func Asked(report http.HandlerFunc) http.HandlerFunc {
	return apihttp.WithoutEmpty("driver", apihttp.Refusing(map[string]error{
		"driver": app.ErrNotYourDriver, "section": errNoTable,
	}, report)).ServeHTTP
}

// GetReport is how the company's deliveries went in a period. The web draws the chart.
func (h *Handler) GetReport(ctx context.Context, r api.GetReportRequestObject) (api.GetReportResponseObject, error) {
	page, by, err := h.report(ctx, r.Params)
	if err != nil {
		return nil, err
	}
	sum := page.Summary
	return api.GetReport200JSONResponse{
		From: dayOf(page.Filter.From), To: dayOf(page.Filter.Last()), Group: string(by),
		Summary: api.ReportSummary{
			Booked: int(sum.Booked), Delivered: int(sum.Delivered), OnTime: int(sum.OnTime),
			WithDueTime: int(sum.WithDueTime), OnTimeRate: sum.OnTimeRate(), AverageTransitHours: sum.AverageHours(),
			WithProof: int(sum.WithProof), Issues: int(sum.Issues), Cancelled: int(sum.Cancelled),
		},
		Presets: each(page.Presets, func(p domain.Preset) api.ReportPreset {
			return api.ReportPreset{Label: p.Label, From: dayOf(p.First), To: dayOf(p.Last)}
		}),
		Options: optionsOf(page.Choices),
		Periods: each(by.By(page.Days), func(c domain.Column) api.ReportPeriod {
			return api.ReportPeriod{Start: dayOf(c.Start), Delivered: int(c.Delivered), OnTime: int(c.OnTime)}
		}),
		Drivers:       each(page.Drivers, driverRow),
		Routes:        each(page.Routes, routeRow),
		Customers:     each(page.Customers, customerRow),
		Cancellations: each(page.Cancellations, cancellationRow),
	}, nil
}

// report is the one asked for, and what a column of its chart covers.
func (h *Handler) report(ctx context.Context, p api.GetReportParams) (app.Page, domain.Group, error) {
	page, err := h.Reports.Build(ctx, identity.PrincipalFrom(ctx).TenantID, app.Asked{
		From: database.OrZero(p.From), To: database.OrZero(p.To), DriverID: database.OrZero(p.Driver),
		Origin: database.OrZero(p.Origin), Destination: database.OrZero(p.Destination),
	})
	return page, domain.GroupOf(string(database.OrZero(p.Group)), len(page.Days)), err
}

// optionsOf is what a report can be narrowed to.
func optionsOf(drivers []fleet.DriverName) api.ReportOptions {
	return api.ReportOptions{
		Drivers: each(drivers, func(d fleet.DriverName) api.ReportDriverOption {
			return api.ReportDriverOption{Id: d.ID, Name: d.Name}
		}),
		Towns: each(geo.Places(), func(p geo.Place) string { return p.Name }),
	}
}

func driverRow(d domain.Driver) api.ReportDriverRow {
	return api.ReportDriverRow{
		Id: d.ID, Name: d.Name, Delivered: int(d.Delivered), Issues: int(d.Issues),
		OnTimeRate: d.OnTimeRate(), AverageTransitHours: d.AverageHours(),
	}
}

func routeRow(r domain.Route) api.ReportRouteRow {
	return api.ReportRouteRow{
		Origin: r.Origin, Destination: r.Destination, Delivered: int(r.Delivered),
		OnTimeRate: r.OnTimeRate(), AverageTransitHours: r.AverageHours(),
	}
}

func customerRow(c domain.Customer) api.ReportCustomerRow {
	return api.ReportCustomerRow{
		Name: c.Name, Phone: c.Phone, Shipments: int(c.Booked), Delivered: int(c.Delivered),
		LastShipmentAt: c.LastBooked.UTC(),
	}
}

func cancellationRow(c domain.Cancellation) api.ReportCancellationRow {
	return api.ReportCancellationRow{
		Reason: apihttp.Code(text.KindReason, c.Reason), Cancelled: int(c.Loads), AfterDeparture: int(c.OnRoad),
	}
}

func dayOf(t time.Time) types.Date { return types.Date{Time: t} }

// each is a list as the API has it, which is never null.
func each[From, To any](list []From, as func(From) To) []To {
	out := make([]To, len(list))
	for i, one := range list {
		out[i] = as(one)
	}
	return out
}
