package web

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"time"

	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/service"
)

// chartBar is one column of the deliveries chart, in SVG plot units. The
// on-time part sits at the baseline in the accent colour and the rest of the
// day's deliveries stack above it in grey, separated by a 2px gap.
type chartBar struct {
	SlotX, SlotW float64 // the hover target: the whole slot
	CenterX      float64
	OnTimePath   string
	OtherPath    string
	TopY         float64
	Label        string // x-axis label, on every few bars
	Tip          string // "title|line|line" for the tooltip
	Day          time.Time
	Delivered    int64
	OnTime       int64
	Peak         bool
}

type chart struct {
	Bars   []chartBar
	Ticks  []chartTick
	Width  float64
	Height float64
	// Group is what one column covers: groupDay, groupWeek or groupMonth.
	Group string
	Empty bool
}

type chartTick struct {
	Y     float64
	Value int64
}

const chartW, chartH = 720.0, 200.0

// groupLabel names the period a column covers, for the tooltip and table.
func groupLabel(day time.Time, by string) string {
	switch by {
	case groupMonth:
		return day.Format("January 2006")
	case groupWeek:
		return "Week of " + day.Format("Mon 2 Jan 2006")
	}
	return day.Format("Mon 2 Jan 2006")
}

// barPath draws a column with a rounded data end and a square baseline.
func barPath(x, y, w, h float64, round bool) string {
	if h <= 0 {
		return ""
	}
	r := 0.0
	if round {
		r = math.Min(4, math.Min(w/2, h))
	}
	return fmt.Sprintf("M%.1f %.1fV%.1fQ%.1f %.1f %.1f %.1fH%.1fQ%.1f %.1f %.1f %.1fV%.1fZ",
		x, y+h, y+r, x, y, x+r, y, x+w-r, x+w, y, x+w, y+r, y+h)
}

func buildChart(days []service.DailyDeliveries, by string) chart {
	c := chart{Width: chartW, Height: chartH, Group: chartGroup(by, len(days))}
	days = group(days, c.Group)
	var peak int64
	peakAt := -1
	for i, d := range days {
		if d.Delivered > peak {
			peak, peakAt = d.Delivered, i
		}
	}
	c.Empty = peak == 0
	top := niceCeil(peak)
	// Whole-number ticks at even steps: 10 is 0, 2, 4…, not 0, 2, 5, 7.
	steps := int64(4)
	if top%4 != 0 {
		steps = 5
	}
	for i := int64(0); i <= steps; i++ {
		v := top * i / steps
		c.Ticks = append(c.Ticks, chartTick{Y: chartH - float64(v)/float64(top)*chartH, Value: v})
	}
	if len(days) == 0 {
		return c
	}
	const gap = 2.0
	slot := chartW / float64(len(days))
	bw := math.Max(1, math.Min(24, slot-gap))
	every := int(math.Ceil(float64(len(days)) / 8))
	for i, d := range days {
		x := float64(i)*slot + (slot-bw)/2
		hAll := float64(d.Delivered) / float64(top) * chartH
		hOn := float64(d.OnTime) / float64(top) * chartH
		hOther := hAll - hOn
		b := chartBar{
			SlotX: float64(i) * slot, SlotW: slot, CenterX: float64(i)*slot + slot/2, TopY: chartH - hAll,
			Day: d.Day, Delivered: d.Delivered, OnTime: d.OnTime, Peak: i == peakAt,
		}
		switch {
		case hOther > 0 && hOn > 0:
			b.OnTimePath = barPath(x, chartH-hOn, bw, hOn, false)
			b.OtherPath = barPath(x, chartH-hAll, bw, math.Max(1, hOther-gap), true)
		case hOn > 0:
			b.OnTimePath = barPath(x, chartH-hOn, bw, hOn, true)
		default:
			b.OtherPath = barPath(x, chartH-hAll, bw, hAll, true)
		}
		b.Tip = fmt.Sprintf("%s|%d delivered|%d on time", groupLabel(d.Day, c.Group), d.Delivered, d.OnTime)
		if i%every == 0 {
			b.Label = d.Day.Format("2 Jan")
			if c.Group == groupMonth {
				b.Label = d.Day.Format("Jan 2006")
			}
		}
		c.Bars = append(c.Bars, b)
	}
	return c
}

// niceCeil rounds up to 1, 2 or 5 times a power of ten, for axis ticks.
func niceCeil(n int64) int64 {
	if n <= 4 {
		return 4
	}
	p := int64(1)
	for p*10 <= n {
		p *= 10
	}
	for _, m := range []int64{1, 2, 4, 5, 10} {
		if m*p >= n {
			return m * p
		}
	}
	return 10 * p
}

func (s *Server) reports(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	q := r.URL.Query()
	rf := s.reportFilter(q)
	from, to := rf.From, rf.To
	drivers, err := s.svc.Users.Drivers(r.Context(), p.TenantID, false, "")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	driverName := ""
	if id, err := parseID(q.Get("driver")); err == nil {
		for _, d := range drivers {
			if d.ID == id {
				rf.DriverID, driverName = id, d.FullName
			}
		}
	}
	rep, err := s.svc.Reports.Build(r.Context(), p.TenantID, rf)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	by := chartGroup(q.Get("group"), len(rep.Daily))
	if q.Get("format") == "csv" {
		s.reportCSV(w, rep, q.Get("section"), by)
		return
	}
	last := to.AddDate(0, 0, -1)

	// Links keep the filters: the date presets change only the dates, and
	// each CSV covers what the page shows.
	keep := url.Values{}
	keep.Set("from", from.Format("2006-01-02"))
	keep.Set("to", last.Format("2006-01-02"))
	if rf.DriverID.Valid {
		keep.Set("driver", rf.DriverID.String())
	}
	if rf.Origin != "" {
		keep.Set("origin", rf.Origin)
	}
	if rf.Destination != "" {
		keep.Set("destination", rf.Destination)
	}
	if g := q.Get("group"); g == groupDay || g == groupWeek || g == groupMonth {
		keep.Set("group", g)
	}
	link := func(set ...string) string {
		v := url.Values{}
		for k, vs := range keep {
			v[k] = vs
		}
		for i := 0; i+1 < len(set); i += 2 {
			v.Set(set[i], set[i+1])
		}
		return "/app/reports?" + v.Encode()
	}
	csvLinks := map[string]string{}
	for _, section := range []string{"daily", "drivers", "routes", "customers", "cancellations"} {
		csvLinks[section] = link("format", "csv", "section", section)
	}
	presets := reportPresets(s.cfg.Timezone)
	for i := range presets {
		presets[i].Href = link("from", presets[i].From, "to", presets[i].To)
	}
	v := s.view(w, r, "Reports", "reports", map[string]any{
		"R": rep, "Chart": buildChart(rep.Daily, by), "FromInput": from.Format("2006-01-02"), "ToInput": last.Format("2006-01-02"),
		"Last": last, "OnTime": service.OnTimeRate(rep.Summary.OnTime, rep.Summary.WithEta),
		"PODRate": ratio(rep.Summary.WithPod, rep.Summary.Delivered),
		"Presets": presets, "CSV": csvLinks, "Drivers": drivers, "DriverName": driverName,
		"Group": q.Get("group"), "Towns": geo.Places(),
		"Clear": "/app/reports?" + url.Values{"from": {keep.Get("from")}, "to": {keep.Get("to")}}.Encode(),
	})
	s.render(w, r, http.StatusOK, "app/reports", v)
}

func ratio(a, b int64) float64 {
	if b == 0 {
		return -1
	}
	return float64(a) / float64(b)
}
