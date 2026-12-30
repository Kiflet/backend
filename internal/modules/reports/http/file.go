package http

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/spreadsheet"
	"github.com/kiflet/backend/internal/platform/text"
)

// errNoTable is a file asked for without saying of which table.
var errNoTable = apperror.Invalid("section", "Choose one of the report's tables.")

// DownloadReport is one table of the report, as a spreadsheet.
func (h *Handler) DownloadReport(
	ctx context.Context, r api.DownloadReportRequestObject,
) (api.DownloadReportResponseObject, error) {
	p := r.Params
	if !p.Section.Valid() {
		return nil, errNoTable
	}
	page, by, err := h.report(ctx, api.GetReportParams{
		From: p.From, To: p.To, Driver: p.Driver, Origin: p.Origin, Destination: p.Destination,
		Group: (*api.GetReportParamsGroup)(p.Group),
	})
	if err != nil {
		return nil, err
	}
	var out table
	switch p.Section {
	case api.Daily:
		out = chartTable(page.Days, by)
	case api.Drivers:
		out = driversTable(page.Drivers)
	case api.Routes:
		out = routesTable(page.Routes)
	case api.Customers:
		out = customersTable(page.Customers)
	case api.Cancellations:
		out = cancellationsTable(page.Cancellations)
	}
	out.period = page.Filter.Period
	return out, nil
}

// table is one of them.
type table struct {
	name    string
	period  domain.Period
	columns []string
	rows    [][]string
}

// VisitDownloadReportResponse writes it. It says nothing of being kept, as it never has.
func (t table) VisitDownloadReportResponse(w http.ResponseWriter) error {
	w.Header().Del("Cache-Control")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="report-%s-%s-to-%s.csv"`,
		t.name, t.period.From.Format(time.DateOnly), t.period.Last().Format(time.DateOnly)))
	if err := t.write(w); err != nil {
		return apihttp.Unfinished(fmt.Errorf("a table of a report: %w", err))
	}
	return nil
}

func (t table) write(w http.ResponseWriter) error {
	file, err := spreadsheet.New(w, t.columns...)
	if err != nil {
		return err
	}
	for _, row := range t.rows {
		if err := file.Row(row...); err != nil {
			return err
		}
	}
	return file.Close()
}

// chartTable is the deliveries as the chart groups them.
func chartTable(days []domain.Column, by domain.Group) table {
	column, layout := "Day", time.DateOnly
	switch by {
	case domain.ByDay:
	case domain.ByWeek:
		column = "Week starting"
	case domain.ByMonth:
		column, layout = "Month", "2006-01"
	}
	return table{
		name: "deliveries-per-" + string(by), columns: []string{column, "Delivered", "On time"},
		rows: each(by.By(days), func(c domain.Column) []string {
			return []string{c.Start.Format(layout), count(c.Delivered), count(c.OnTime)}
		}),
	}
}

func driversTable(drivers []domain.Driver) table {
	return table{
		name: "drivers", columns: []string{"Driver", "Delivered", "On time %", "Average transit (h)", "Issues"},
		rows: each(drivers, func(d domain.Driver) []string {
			return []string{
				spreadsheet.Text(d.Name), count(d.Delivered), percent(d.Trips), hours(d.Trips), count(d.Issues),
			}
		}),
	}
}

func routesTable(routes []domain.Route) table {
	return table{
		name: "routes", columns: []string{"Origin", "Destination", "Delivered", "On time %", "Average transit (h)"},
		rows: each(routes, func(r domain.Route) []string {
			return []string{r.Origin, r.Destination, count(r.Delivered), percent(r.Trips), hours(r.Trips)}
		}),
	}
}

func customersTable(customers []domain.Customer) table {
	return table{
		name: "customers", columns: []string{"Customer", "Phone", "Shipments", "Delivered", "Last shipment"},
		rows: each(customers, func(c domain.Customer) []string {
			return []string{
				spreadsheet.Text(c.Name), c.Phone, count(c.Booked), count(c.Delivered),
				c.LastBooked.Format(time.DateOnly),
			}
		}),
	}
}

func cancellationsTable(cancelled []domain.Cancellation) table {
	return table{
		name: "cancellations", columns: []string{"Reason", "Cancelled", "After departure"},
		rows: each(cancelled, func(c domain.Cancellation) []string {
			reason := apihttp.Code(text.KindReason, c.Reason).Label
			return []string{spreadsheet.Text(reason), count(c.Loads), count(c.OnRoad)}
		}),
	}
}

func count(n int64) string { return strconv.FormatInt(n, 10) }

// percent is empty when nothing was due at a time.
func percent(t domain.Trips) string {
	rate := t.OnTimeRate()
	if rate == nil {
		return ""
	}
	return oneDecimal(*rate * 100)
}

// hours are empty when nothing was delivered.
func hours(t domain.Trips) string {
	average := t.AverageHours()
	if average == nil {
		return ""
	}
	return oneDecimal(*average)
}

func oneDecimal(v float64) string { return strconv.FormatFloat(v, 'f', 1, 64) }
