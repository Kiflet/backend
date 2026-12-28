package web

import (
	"fmt"
	"html/template"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/payments"
)

// invoiceKind names what an invoice is for.
func invoiceKind(kind string) string {
	return text.Label(text.English, text.Office, text.KindInvoiceKind, kind)
}

// mark escapes s and wraps each occurrence of term in it, ignoring case,
// in <mark>, to show what a search matched (FR-009 AC-009.5).
//
//nolint:gosec // G203: every rune of term and s is escaped; only <mark> is added
func mark(term, s string) template.HTML {
	t := []rune(strings.TrimSpace(term))
	if len(t) == 0 {
		return template.HTML(template.HTMLEscapeString(s))
	}
	r := []rune(s)
	var b strings.Builder
	for i := 0; i < len(r); {
		if i+len(t) <= len(r) && strings.EqualFold(string(r[i:i+len(t)]), string(t)) {
			b.WriteString("<mark>" + template.HTMLEscapeString(string(r[i:i+len(t)])) + "</mark>")
			i += len(t)
			continue
		}
		b.WriteString(template.HTMLEscapeString(string(r[i])))
		i++
	}
	return template.HTML(b.String())
}

func (s *Server) funcs() template.FuncMap {
	loc := s.cfg.Timezone
	return template.FuncMap{
		"asset":     func(p string) string { return "/static/" + p + "?v=" + s.version },
		"icon":      icon,
		"tripStage": tripStage,
		"pieces":    service.FormatPieces,
		"docKind":   service.DocumentKindLabel,
		"fileSize":  fileSize,
		"santim":    santim,
		"paper":     s.paper,
		"day":       service.FormatDay,
		"contains":  strings.Contains,
		"clock": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return ""
			}
			return t.In(loc).Format("15:04")
		},
		// section is the part of the dashboard a page belongs to, for the
		// breadcrumb: its name and address.
		"section": func(nav string) navSection { return navSections[nav] },
		"year":    func() int { return time.Now().In(loc).Year() },

		"statusLabel":   model.StatusLabel,
		"reasonLabel":   model.ReasonLabel,
		"roleLabel":     model.RoleLabel,
		"planName":      model.PlanName,
		"alertLabel":    service.AlertLabel,
		"aboutCustomer": service.AboutCustomer,
		"heldReason":    service.HeldReasonLabel,
		"vehicleType":   service.VehicleTypeLabel,
		"reasonsFor":    model.ReasonsFor,
		"isFinal":       model.IsFinalStatus,
		"isOnRoad":      model.IsOnRoad,
		"shortRef":      service.ShortRef,

		// when formats a moment in the operating time zone; "—" for none.
		"when": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return "—"
			}
			return formatWhen(t, loc)
		},
		"date": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return "—"
			}
			return t.In(loc).Format("2 Jan 2006")
		},
		"isoDate": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return ""
			}
			return t.In(loc).Format("2006-01-02")
		},
		// localInput formats for <input type="datetime-local">.
		"localInput": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return ""
			}
			return t.In(loc).Format("2006-01-02T15:04")
		},
		"rfc3339": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return ""
			}
			return t.UTC().Format(time.RFC3339)
		},
		"ago": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return "never"
			}
			return relative(time.Since(t))
		},
		"until": func(v any) string {
			t, ok := toTime(v)
			if !ok {
				return ""
			}
			d := time.Until(t)
			switch {
			case d > -time.Minute && d < time.Minute:
				return "now"
			case d < 0:
				return span(-d) + " late"
			}
			return "in " + span(d)
		},
		"isActive": model.IsActiveStatus,
		// newestFirst lists up to n of a trip's positions, newest first.
		"newestFirst": func(n int, pts []db.ListShipmentRouteRow) []db.ListShipmentRouteRow {
			out := make([]db.ListShipmentRouteRow, 0, min(n, len(pts)))
			for i := len(pts) - 1; i >= 0 && len(out) < n; i-- {
				out = append(out, pts[i])
			}
			return out
		},
		"device": device,
		// storage writes a size in kilobytes the way a phone's settings do.
		"storage": func(kb *int32) string {
			if kb == nil {
				return ""
			}
			switch k := float64(*kb); {
			case k >= 1024*1024:
				return fmt.Sprintf("%.1f GB", k/1024/1024)
			case k >= 1024:
				return fmt.Sprintf("%.0f MB", k/1024)
			default:
				return fmt.Sprintf("%.0f KB", k)
			}
		},
		"late": func(eta any, status string) bool {
			t, ok := toTime(eta)
			return ok && !model.IsFinalStatus(status) && time.Now().After(t)
		},
		// lateBy says how far past its ETA a load is: "+50 min", "+3 h".
		"lateBy": func(eta any) string {
			t, ok := toTime(eta)
			if !ok {
				return ""
			}
			switch d := time.Since(t); {
			case d < time.Minute:
				return ""
			case d < time.Hour:
				return fmt.Sprintf("+%d min", int(d.Minutes()))
			case d < 48*time.Hour:
				return fmt.Sprintf("+%d h", int(d.Hours()))
			default:
				return fmt.Sprintf("+%d days", int(d.Hours()/24))
			}
		},
		"alertIcon": func(t string) string {
			if i, ok := alertIcons[t]; ok {
				return i
			}
			return "bell"
		},
		"statusIcon": func(st string) string { return statusIcons[st] },
		"connState": func(v any) string {
			t, _ := toTime(v)
			return service.ConnectionState(t, time.Now())
		},

		"str": func(p *string) string {
			if p == nil {
				return ""
			}
			return *p
		},
		"uuid": func(u pgtype.UUID) string {
			if !u.Valid {
				return ""
			}
			return u.String()
		},
		"num": func(n pgtype.Numeric) float64 {
			f, err := n.Float64Value()
			if err != nil || !f.Valid {
				return 0
			}
			return f.Float64
		},
		"hasNum": func(v any) bool {
			switch n := v.(type) {
			case pgtype.Numeric:
				return n.Valid
			case *float32:
				return n != nil
			}
			return false
		},
		"int32": func(p *int32) string {
			if p == nil {
				return ""
			}
			return strconv.Itoa(int(*p))
		},
		"bool": func(p *bool) bool { return p != nil && *p },
		"i64": func(p *int64) int64 {
			if p == nil {
				return 0
			}
			return *p
		},
		// wholeBirr is an optional santim amount in birr, for a form field.
		"wholeBirr": func(p *int64) string {
			if p == nil {
				return ""
			}
			return strconv.FormatInt(*p/100, 10)
		},
		"i32": func(p *int32) int32 {
			if p == nil {
				return 0
			}
			return *p
		},
		// birr writes santim, hundredths of a birr, as "ETB 2,875.00".
		// birr and etb join the currency to the number with a no-break
		// space, so an amount never wraps between the two.
		"birr": func(santim int64) string { return "ETB\u00a0" + payments.FormatETB(santim) },
		// etb writes santim as whole birr, for figures read at a glance.
		"etb":       func(santim int64) string { return "ETB\u00a0" + grouped((santim+50)/100) },
		"cycleName": model.CycleName,
		// share is used as a percentage of limit, from 0 to 100.
		"share": func(used, limit any) int {
			l := toFloat(limit)
			if l <= 0 {
				return 0
			}
			return int(math.Min(100, math.Round(toFloat(used)*100/l)))
		},
		// past reports whether a moment has gone by.
		"past": func(v any) bool {
			t, ok := toTime(v)
			return ok && time.Now().After(t)
		},
		"invoiceKind":  invoiceKind,
		"invoiceLines": service.InvoiceLines,
		"money": func(v any) string {
			f := toFloat(v)
			return "ETB " + grouped(int64(math.Round(f)))
		},
		"grouped": func(v any) string { return grouped(int64(math.Round(toFloat(v)))) },
		"kg": func(v any) string {
			f := toFloat(v)
			if f >= 1000 {
				return strconv.FormatFloat(f/1000, 'f', 1, 64) + " t"
			}
			return strconv.FormatFloat(f, 'f', 0, 64) + " kg"
		},
		"pct": func(v float64) string {
			if v < 0 {
				return "—"
			}
			return strconv.Itoa(int(math.Round(v*100))) + "%"
		},
		"rate": func(a, b int64) float64 { return service.OnTimeRate(a, b) },
		"hours": func(h float64) string {
			switch {
			case h <= 0:
				return "—"
			case h < 48:
				return strconv.FormatFloat(h, 'f', 1, 64) + " h"
			default:
				return strconv.FormatFloat(h/24, 'f', 1, 64) + " days"
			}
		},
		"distance": func(v any) string {
			f := toFloat(v)
			if f < 1000 {
				return strconv.Itoa(int(f)) + " m"
			}
			return strconv.FormatFloat(f/1000, 'f', 1, 64) + " km"
		},
		"maskPhone": phone.Mask,
		"telURL": func(p string) template.URL {
			return template.URL("tel:" + strings.ReplaceAll(p, " ", "")) //nolint:gosec // G203: the scheme is fixed, so no javascript: URL can come out
		},
		"local": func(t time.Time) time.Time { return t.In(loc) },
		"firstName": func(name string) string {
			if f := strings.Fields(name); len(f) > 0 {
				return f[0]
			}
			return name
		},
		"initials": func(name string) string {
			var out []rune
			for _, f := range strings.Fields(name) {
				out = append(out, []rune(f)[0])
				if len(out) == 2 {
					break
				}
			}
			return strings.ToUpper(string(out))
		},

		"in": func(v string, list []string) bool {
			for _, x := range list {
				if x == v {
					return true
				}
			}
			return false
		},
		"field": func(form url.Values, name, def string) string {
			if form != nil {
				if v, ok := form[name]; ok && len(v) > 0 {
					return v[0]
				}
			}
			return def
		},
		"checked": func(form url.Values, name string, def bool) bool {
			if len(form) > 0 {
				return form.Get(name) != ""
			}
			return def
		},
		// has reports whether a field sent several times, such as a
		// group of checkboxes, holds value.
		"has": func(form url.Values, name, value string) bool {
			for _, v := range form[name] {
				if v == value {
					return true
				}
			}
			return false
		},
		"bytes": func(v any) string { return humanBytes(toFloat(v)) },
		"millis": func(d time.Duration) string {
			if d < 10*time.Millisecond {
				return fmt.Sprintf("%.1f ms", float64(d.Microseconds())/1000)
			}
			return fmt.Sprintf("%d ms", d.Milliseconds())
		},
		"span": span,
		"add":  func(a, b int) int { return a + b },
		"sub":  func(a, b int) int { return a - b },
		"mul":  func(a, b float64) float64 { return a * b },
		"div": func(a, b float64) float64 {
			if b == 0 {
				return 0
			}
			return a / b
		},
		"float": toFloat,
		"seq": func(n int) []int {
			out := make([]int, n)
			for i := range out {
				out[i] = i
			}
			return out
		},
		"dict": func(kv ...any) map[string]any {
			m := make(map[string]any, len(kv)/2)
			for i := 0; i+1 < len(kv); i += 2 {
				m[fmt.Sprint(kv[i])] = kv[i+1]
			}
			return m
		},
		"list": func(v ...string) []string { return v },
		// withQuery returns the current query with one key replaced, for
		// pagination and sort links.
		"withQuery": func(q url.Values, key, value string) string {
			c := url.Values{}
			for k, v := range q {
				c[k] = v
			}
			if value == "" {
				c.Del(key)
			} else {
				c.Set(key, value)
			}
			if key != "page" {
				c.Del("page")
			}
			return "?" + c.Encode()
		},
		"safeHTML": func(s string) template.HTML { return template.HTML(s) }, //nolint:gosec // only for trusted config strings
		"lower":    strings.ToLower,
		"upper":    strings.ToUpper,
		"title": func(s string) string {
			if s == "" {
				return s
			}
			return strings.ToUpper(s[:1]) + s[1:]
		},
		"join": strings.Join,
		// bareURL drops the scheme, for addresses people read and type.
		"bareURL": func(u string) string {
			return strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
		},
		"truncate": func(n int, s string) string { return truncateText(s, n) },
		"mark":     mark,
	}
}

// humanBytes is a size for people: "820 MB", "12.4 GB".
func humanBytes(n float64) string {
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	i := 0
	for n >= 1024 && i < len(units)-1 {
		n /= 1024
		i++
	}
	if i == 0 || n >= 100 {
		return fmt.Sprintf("%.0f %s", n, units[i])
	}
	return fmt.Sprintf("%.1f %s", n, units[i])
}

func grouped(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

type navSection struct{ Label, URL string }

// navSections names each View.Nav for the breadcrumb.
var navSections = map[string]navSection{
	"dashboard":        {"Overview", "/app"},
	"shipments":        {"Shipments", "/app/shipments"},
	"drivers":          {"Drivers", "/app/drivers"},
	"vehicles":         {"Vehicles", "/app/vehicles"},
	"alerts":           {"Alerts", "/app/alerts"},
	"reports":          {"Reports", "/app/reports"},
	"team":             {"Team", "/app/team"},
	"billing":          {"Billing", "/app/billing"},
	"settings":         {"Settings", "/app/settings"},
	"help":             {"Help", "/app/help"},
	"account":          {"Your account", "/app/account"},
	"platform":         {"Companies", "/app/platform"},
	"platform-billing": {"Billing", "/app/platform/billing"},
	"platform-support": {"Support", "/app/platform/support"},
	"platform-audit":   {"Audit log", "/app/platform/audit"},
	"platform-health":  {"System health", "/app/platform/health"},
}

// alertIcons are the icons of the alert types.
var alertIcons = map[string]string{
	service.AlertIssueReported:      "triangle-alert",
	service.AlertDelayReported:      "clock",
	service.AlertDriverOffline:      "wifi-off",
	service.AlertETAExceeded:        "clock",
	service.AlertPODLocation:        "map-pin",
	service.AlertDeliveredNoPOD:     "signature",
	service.AlertCustomerIssue:      "message-square-text",
	service.AlertDriverMessage:      "message-circle",
	service.AlertSyncConflict:       "history",
	service.AlertDeliveryOnCanceled: "x",
	service.AlertDeliveryHeld:       "shield",
	service.AlertPickupOverdue:      "timer",
	service.AlertDriverLimitNear:    "users",
	service.AlertSMSQuotaNear:       "mail",
	service.AlertSMSPaused:          "mail",
	service.AlertDelivered:          "package-check",
	service.AlertRouteDeviation:     "route",
	service.AlertLicenceDue:         "id-card",
	service.AlertInsuranceDue:       "calendar-clock",
	service.AlertInspectionDue:      "calendar-clock",
}

// statusIcons are the icons on the status badges.
var statusIcons = map[string]string{
	model.StatusPending:   "circle-dashed",
	model.StatusAssigned:  "user-round-check",
	model.StatusInTransit: "truck",
	model.StatusDelayed:   "clock",
	model.StatusArrived:   "map-pin",
	model.StatusDelivered: "circle-check-big",
	model.StatusIssue:     "triangle-alert",
	model.StatusCancelled: "x",
}

// formatWhen writes a moment as the dashboard does, in the operating time
// zone: "Mon 2 Jan, 15:04", with the year when it isn't this one.
func formatWhen(t time.Time, loc *time.Location) string {
	t = t.In(loc)
	if t.Year() == time.Now().In(loc).Year() {
		return t.Format("Mon 2 Jan, 15:04")
	}
	return t.Format("2 Jan 2006, 15:04")
}

// fileSize writes a size in bytes as people read it: 840 KB, 2.4 MB.
func fileSize(n int32) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d bytes", n)
	case n < 1<<20:
		return fmt.Sprintf("%d KB", (n+512)>>10)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	}
}

// santim turns an amount in birr into santim, for birr.
func santim(v any) int64 {
	return int64(math.Round(toFloat(v) * 100))
}
