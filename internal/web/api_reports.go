package web

import (
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oapi-codegen/runtime/types"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/service"
)

// The operations of the reports page, for Kiflet/web (docs/migration.md,
// phase 4, wave 3). The figures are the Go page's; the web draws the chart.

func (s *Server) mountReportsAPI(r chi.Router) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireCompany)
		r.Get("/reports", s.apiReport)
		r.Get("/reports.csv", s.apiReportCSV)
	})
}

// apiBuildReport builds the report a request asks for, with every driver of
// the company, to choose from. It answers the request itself when it can't.
func (s *Server) apiBuildReport(w http.ResponseWriter, r *http.Request) (rep *service.Report, drivers []db.ListDriversWithStatusRow, ok bool) {
	p, q := principal(r), r.URL.Query()
	rf := s.reportFilter(q)
	drivers, err := s.svc.Users.Drivers(r.Context(), p.TenantID, false, "")
	if err != nil {
		s.apiError(w, r, err)
		return nil, nil, false
	}
	// A driver who isn't the company's is refused: a report of everyone's
	// loads would pass for theirs.
	if asked := q.Get("driver"); asked != "" {
		id, err := parseID(asked)
		if err != nil || !slices.ContainsFunc(drivers, func(d db.ListDriversWithStatusRow) bool { return d.ID == id }) {
			s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "driver", Message: "Choose one of your drivers."})
			return nil, nil, false
		}
		rf.DriverID = id
	}
	if rep, err = s.svc.Reports.Build(r.Context(), p.TenantID, rf); err != nil {
		s.apiError(w, r, err)
		return nil, nil, false
	}
	return rep, drivers, true
}

func (s *Server) apiReport(w http.ResponseWriter, r *http.Request) {
	rep, drivers, ok := s.apiBuildReport(w, r)
	if !ok {
		return
	}
	sum := rep.Summary
	by := chartGroup(r.URL.Query().Get("group"), len(rep.Daily))
	out := api.Report{
		From: types.Date{Time: rep.From}, To: types.Date{Time: rep.To.AddDate(0, 0, -1)}, Group: by,
		Summary: api.ReportSummary{
			Booked: int(sum.Created), Delivered: int(sum.Delivered), OnTime: int(sum.OnTime), WithDueTime: int(sum.WithEta),
			OnTimeRate: onTimeRate(sum.OnTime, sum.WithEta), AverageTransitHours: transitHours(sum.AvgTransitHours),
			WithProof: int(sum.WithPod), Issues: int(sum.Issues), Cancelled: int(sum.Cancelled),
		},
		Presets: []api.ReportPreset{}, Periods: []api.ReportPeriod{}, Drivers: []api.ReportDriverRow{}, Routes: []api.ReportRouteRow{},
		Customers: []api.ReportCustomerRow{}, Cancellations: []api.ReportCancellationRow{},
	}
	out.Options.Drivers, out.Options.Towns = []api.ReportDriverOption{}, []string{}
	for _, p := range reportPresets(s.cfg.Timezone) {
		out.Presets = append(out.Presets, api.ReportPreset{Label: p.Label, From: day(p.From), To: day(p.To)})
	}
	for _, d := range drivers {
		out.Options.Drivers = append(out.Options.Drivers, api.ReportDriverOption{Id: d.ID.Bytes, Name: d.FullName})
	}
	for _, p := range geo.Places() {
		out.Options.Towns = append(out.Options.Towns, p.Name)
	}
	for _, d := range group(rep.Daily, by) {
		out.Periods = append(out.Periods, api.ReportPeriod{Start: types.Date{Time: d.Day}, Delivered: int(d.Delivered), OnTime: int(d.OnTime)})
	}
	for _, x := range rep.Drivers {
		out.Drivers = append(out.Drivers, api.ReportDriverRow{
			Id: x.DriverID.Bytes, Name: x.DriverName, Delivered: int(x.Delivered), Issues: int(x.Issues),
			OnTimeRate: onTimeRate(x.OnTime, x.WithEta), AverageTransitHours: transitHours(x.AvgTransitHours),
		})
	}
	for _, x := range rep.Routes {
		out.Routes = append(out.Routes, api.ReportRouteRow{
			Origin: x.OriginCity, Destination: x.DestinationCity, Delivered: int(x.Delivered),
			OnTimeRate: onTimeRate(x.OnTime, x.WithEta), AverageTransitHours: transitHours(x.AvgTransitHours),
		})
	}
	for _, x := range rep.Customers {
		out.Customers = append(out.Customers, api.ReportCustomerRow{
			Name: x.CustomerName, Phone: x.CustomerPhone, Shipments: int(x.Shipments), Delivered: int(x.Delivered), LastShipmentAt: x.LastShipmentAt.Time.UTC(),
		})
	}
	for _, x := range rep.Cancellations {
		out.Cancellations = append(out.Cancellations, api.ReportCancellationRow{
			Reason: api.CodeLabel{Code: x.Reason, Label: model.ReasonLabel(x.Reason)}, Cancelled: int(x.Total), AfterDeparture: int(x.OnRoad),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// reportSections are the report's tables that can be downloaded.
var reportSections = []string{"daily", "drivers", "routes", "customers", "cancellations"}

func (s *Server) apiReportCSV(w http.ResponseWriter, r *http.Request) {
	section := r.URL.Query().Get("section")
	if !slices.Contains(reportSections, section) {
		s.apiError(w, r, &service.Error{Kind: service.KindInvalid, Field: "section", Message: "Choose one of the report's tables."})
		return
	}
	rep, _, ok := s.apiBuildReport(w, r)
	if !ok {
		return
	}
	s.reportCSV(w, rep, section, chartGroup(r.URL.Query().Get("group"), len(rep.Daily)))
}

// day is a date the server wrote, as 2026-12-25.
func day(s string) types.Date {
	t, _ := time.Parse(time.DateOnly, s)
	return types.Date{Time: t}
}

// onTimeRate is the share of deliveries on time, or nil when none was due
// at a time.
func onTimeRate(onTime, withDue int64) *float64 {
	if withDue == 0 {
		return nil
	}
	v := service.OnTimeRate(onTime, withDue)
	return &v
}

func transitHours(h float64) *float64 {
	if h <= 0 {
		return nil
	}
	return &h
}
