package web

import (
	"archive/zip"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/logger"
)

func (s *Server) writePositionsCSV(w http.ResponseWriter, sh shipments.Shipment, track []db.ListShipmentRouteRow) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-locations.csv"`, sh.TrackingNumber))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Recorded", "Latitude", "Longitude", "Accuracy (m)", "Speed (km/h)", "Battery (%)", "Kind"})
	for _, pt := range track {
		battery := ""
		if pt.BatteryLevel != nil {
			battery = strconv.Itoa(int(*pt.BatteryLevel))
		}
		_ = cw.Write([]string{
			pt.RecordedAt.Time.In(s.cfg.Timezone).Format("2006-01-02 15:04:05"),
			strconv.FormatFloat(pt.Latitude, 'f', 6, 64), strconv.FormatFloat(pt.Longitude, 'f', 6, 64),
			numStr(toFloat(pt.AccuracyMeters)), numStr(toFloat(pt.SpeedKph)), battery, "gps_ping",
		})
	}
	cw.Flush()
}

func writeCSV(zw *zip.Writer, name string, header []string, n int, row func(int) []string) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	// A byte-order mark, so Excel reads Amharic names as UTF-8.
	if _, err := w.Write([]byte("\ufeff")); err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	for i := range n {
		_ = cw.Write(row(i))
	}
	cw.Flush()
	return cw.Error()
}

// shipmentCSV exports every shipment matching the filter (FR-031 AC-031.5).
func (s *Server) shipmentCSV(w http.ResponseWriter, r *http.Request, f service.ShipmentFilter) {
	p := principal(r)
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="shipments-%s.csv"`, time.Now().In(s.cfg.Timezone).Format("2006-01-02")))
	_, _ = w.Write([]byte("\xEF\xBB\xBF")) // so Excel reads UTF-8
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"Tracking number", "Status", "Priority", "Created", "Customer", "Customer phone", "Receiver", "Receiver phone",
		"Origin", "Origin address", "Destination", "Destination address", "Driver", "Vehicle",
		"Cargo", "Pieces", "Weight (kg)", "Value (ETB)", "ETA", "Picked up", "Delivered", "On time"})
	loc := s.cfg.Timezone
	ts := func(v any) string {
		t, ok := toTime(v)
		if !ok {
			return ""
		}
		return t.In(loc).Format("2006-01-02 15:04")
	}
	f.PerPage = 200
	for f.Page = 1; f.Page <= 50; f.Page++ {
		rows, err := s.svc.Shipments.Exported(r.Context(), p.TenantID, f)
		if err != nil {
			// The download has started: cut off, it fails in the browser
			// rather than passing for every shipment.
			s.log.ErrorContext(r.Context(), "csv export", logger.Err(err))
			panic(http.ErrAbortHandler)
		}
		for _, row := range rows {
			sh := row.Shipment
			onTime := ""
			if sh.ActualDelivery.Valid && sh.EstimatedDelivery.Valid {
				onTime = "no"
				if !sh.ActualDelivery.Time.After(sh.EstimatedDelivery.Time) {
					onTime = "yes"
				}
			}
			_ = cw.Write([]string{
				sh.TrackingNumber, model.StatusLabel(sh.Status), sh.Priority, ts(sh.CreatedAt),
				csvSafe(sh.CustomerName), sh.CustomerPhone, csvSafe(deref(sh.ConsigneeName)), deref(sh.ConsigneePhone),
				deref(sh.OriginCity), csvSafe(sh.OriginAddress), deref(sh.DestinationCity), csvSafe(sh.DestinationAddress),
				csvSafe(deref(row.DriverName)), deref(row.VehiclePlate),
				csvSafe(deref(sh.CargoDescription)), csvSafe(service.FormatPieces(sh.CargoPieces, sh.CargoUnit)), numStr(toFloat(sh.CargoWeight)), numStr(toFloat(sh.CargoValue)),
				ts(sh.EstimatedDelivery), ts(sh.PickedUpAt), ts(sh.ActualDelivery), onTime,
			})
		}
		if len(rows) < f.PerPage {
			break
		}
	}
	cw.Flush()
}

// csvSafe defuses spreadsheet formula injection: a customer name beginning
// with "=" must not run as a formula when the export is opened.
func csvSafe(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func numStr(f float64) string {
	if f == 0 {
		return ""
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func (s *Server) reportCSV(w http.ResponseWriter, rep *service.Report, section, by string) {
	name := map[string]string{"routes": "routes", "customers": "customers", "daily": "daily", "cancellations": "cancellations"}[section]
	if name == "" {
		name = "drivers"
	}
	file := name
	if name == "daily" {
		file = "deliveries-per-" + by
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="report-%s-%s-to-%s.csv"`,
		file, rep.From.Format("2006-01-02"), rep.To.AddDate(0, 0, -1).Format("2006-01-02")))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	rate := func(a, b int64) string {
		if b == 0 {
			return ""
		}
		return strconv.FormatFloat(float64(a)/float64(b)*100, 'f', 1, 64)
	}
	hrs := func(h float64) string {
		if h <= 0 {
			return ""
		}
		return strconv.FormatFloat(h, 'f', 1, 64)
	}
	switch name {
	case "routes":
		_ = cw.Write([]string{"Origin", "Destination", "Delivered", "On time %", "Average transit (h)"})
		for _, x := range rep.Routes {
			_ = cw.Write([]string{x.OriginCity, x.DestinationCity, strconv.FormatInt(x.Delivered, 10), rate(x.OnTime, x.WithEta), hrs(x.AvgTransitHours)})
		}
	case "customers":
		_ = cw.Write([]string{"Customer", "Phone", "Shipments", "Delivered", "Last shipment"})
		for _, x := range rep.Customers {
			_ = cw.Write([]string{csvSafe(x.CustomerName), x.CustomerPhone, strconv.FormatInt(x.Shipments, 10), strconv.FormatInt(x.Delivered, 10),
				x.LastShipmentAt.Time.In(s.cfg.Timezone).Format("2006-01-02")})
		}
	case "cancellations":
		_ = cw.Write([]string{"Reason", "Cancelled", "After departure"})
		for _, x := range rep.Cancellations {
			_ = cw.Write([]string{csvSafe(model.ReasonLabel(x.Reason)), strconv.FormatInt(x.Total, 10), strconv.FormatInt(x.OnRoad, 10)})
		}
	case "daily":
		// The deliveries as the chart groups them: by day, week or month.
		head := map[string]string{groupDay: "Day", groupWeek: "Week starting", groupMonth: "Month"}[by]
		_ = cw.Write([]string{head, "Delivered", "On time"})
		for _, x := range group(rep.Daily, by) {
			period := x.Day.Format("2006-01-02")
			if by == groupMonth {
				period = x.Day.Format("2006-01")
			}
			_ = cw.Write([]string{period, strconv.FormatInt(x.Delivered, 10), strconv.FormatInt(x.OnTime, 10)})
		}
	default:
		_ = cw.Write([]string{"Driver", "Delivered", "On time %", "Average transit (h)", "Issues"})
		for _, x := range rep.Drivers {
			_ = cw.Write([]string{csvSafe(x.DriverName), strconv.FormatInt(x.Delivered, 10), rate(x.OnTime, x.WithEta), hrs(x.AvgTransitHours), strconv.FormatInt(x.Issues, 10)})
		}
	}
	cw.Flush()
}

// pieces writes an export's piece count, which comes as 0 and "" when there
// is none.
func pieces(n int32, unit string) string {
	return service.FormatPieces(&n, &unit)
}
