package domain

import (
	"slices"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/modules/shipments"
)

func TestParseDriverText(t *testing.T) {
	for body, want := range map[string]DriverText{
		"ET 7K3M 1":                      {Ref: "7K3M", Status: shipments.StatusInTransit},
		"et 7k3m 2 flat tyre near Awash": {Ref: "7K3M", Status: shipments.StatusDelayed, Note: "flat tyre near Awash"},
		"  ET   9QX2  4 ":                {Ref: "9QX2", Status: shipments.StatusDelivered},
		"ET-20261028-7K3M9QX2PA 3":       {Ref: "ET202610287K3M9QX2PA", Status: shipments.StatusArrived},
		"5 accident":                     {Status: shipments.StatusIssue, Note: "accident"},
		"1":                              {Status: shipments.StatusInTransit},
		"STOP":                           {Keyword: Stop},
		"stop please":                    {Keyword: Stop},
		"ቁም":                             {Keyword: Stop},
		"START":                          {Keyword: Start},
		"help":                           {Keyword: Help},
		"?":                              {Keyword: Help},
	} {
		if got, ok := ParseDriverText(body); !ok || got != want {
			t.Errorf("%q: %+v, %v; want %+v", body, got, ok, want)
		}
	}
	for _, body := range []string{"", "  ", "hello", "ET 7K3M", "ET 7K3M 9", "ET-20261028-7K3M9QX2PA", "6 something"} {
		if got, ok := ParseDriverText(body); ok {
			t.Errorf("%q was read as %+v", body, got)
		}
	}
}

// TestReportTemplates: the texts the driver app fills in are read back as the
// same report, for each status a driver may report.
func TestReportTemplates(t *testing.T) {
	templates := ReportTemplates()
	if codes := ReportCodes(); !slices.Equal(codes, []ReportCode{"1", "2", "3", "4", "5"}) || len(templates) != len(codes) {
		t.Errorf("%d templates for the codes %q", len(templates), codes)
	}
	for _, status := range []string{
		shipments.StatusInTransit, shipments.StatusDelayed, shipments.StatusArrived, shipments.StatusDelivered,
		shipments.StatusIssue,
	} {
		body := strings.ReplaceAll(templates[status], "{ref}", shipments.ShortRef("ET-2026-7K3M"))
		if got, ok := ParseDriverText(body); !ok || got.Status != status || got.Ref != "7K3M" {
			t.Errorf("%s: %q was read as %+v, %v", status, body, got, ok)
		}
	}
}

func TestMatch(t *testing.T) {
	const a, b, c = "ET-20261028-AAAA11K3M7", "ET-20261028-BBBB22Q9X2", "ET-20261029-CCCC33Q9X2"
	for name, tt := range map[string]struct {
		loads []string
		ref   string
		want  int
		why   string
	}{
		"the only load, unnamed":      {[]string{a}, "", 0, ""},
		"one of several, unnamed":     {[]string{a, b}, "", -1, "Yours: K3M7, Q9X2"},
		"one of several, by its end":  {[]string{a, b}, "Q9X2", 1, ""},
		"none ends so":                {[]string{a, b}, "ZZZZ", -1, "No active shipment of yours ends in ZZZZ."},
		"two end so":                  {[]string{b, c}, "Q9X2", -1, "Send more characters."},
		"two end so, with more of it": {[]string{b, c}, "33Q9X2", 1, ""},
		"no loads":                    {nil, "Q9X2", -1, "You have no active shipments."},
	} {
		got, why := Match(tt.loads, tt.ref)
		if got != tt.want || !strings.Contains(why, tt.why) || (tt.why == "") != (why == "") {
			t.Errorf("%s: %d, %q; want %d, %q", name, got, why, tt.want, tt.why)
		}
	}
}

func TestReason(t *testing.T) {
	for body, want := range map[string]string{"1": "", "2 rain": "other", "3": "", "4": "", "5 flat tyre": "other", "HELP": ""} {
		if said, _ := ParseDriverText(body); said.Reason() != want {
			t.Errorf("%q: the reason %q, want %q", body, said.Reason(), want)
		}
	}
}
