package domain

import (
	"maps"
	"slices"
	"strings"

	"github.com/kiflet/backend/internal/modules/shipments"
)

// Drivers without data report by text (FR-019, FR-024):
//
//	ET <ref> <code> [note]     ref is the end of the tracking number
//	<code> [note]              when the driver has one load
//	STOP / START               no more texts, or texts again
//	HELP                       the list of codes

// Keyword is a text that isn't a report.
type Keyword string

// The keywords.
const (
	Stop  Keyword = "STOP"
	Start Keyword = "START"
	Help  Keyword = "HELP"
)

// ReportCode is a digit that stands for a status in a driver's text.
type ReportCode string

var statusOf = map[ReportCode]string{
	"1": shipments.StatusInTransit,
	"2": shipments.StatusDelayed,
	"3": shipments.StatusArrived,
	"4": shipments.StatusDelivered,
	"5": shipments.StatusIssue,
}

// HelpText answers HELP, and whatever can't be read.
const HelpText = "Reply: ET <last 4 of tracking no.> <code> [note]. " +
	"Codes: 1 Departed, 2 Delayed, 3 Arrived, 4 Delivered, 5 Problem. Example: ET 7K3M 1"

// ReportCodes are the codes a driver may text, in order.
func ReportCodes() []ReportCode { return slices.Sorted(maps.Keys(statusOf)) }

// ReportTemplates are the texts that report each status, with {ref} for the
// load's (shipments.ShortRef). The driver app fills one in when a report has
// waited too long for data.
func ReportTemplates() map[string]string {
	out := map[string]string{}
	for code, status := range statusOf {
		out[status] = "ET {ref} " + string(code)
	}
	return out
}

// DriverText is what a driver's text says: a keyword, or a report.
type DriverText struct {
	Keyword Keyword
	// Ref is the end of the load's tracking number, as shipments.NormaliseRef
	// has it; empty when the driver named none.
	Ref    string
	Status string
	Note   string
}

// Reason is the code of why a load is late or has a problem, for a report that
// says so: a text has only the driver's own words for it, its note.
func (t DriverText) Reason() string {
	if t.Status == shipments.StatusDelayed || t.Status == shipments.StatusIssue {
		return "other"
	}
	return ""
}

// ParseDriverText reads a driver's text. It says false of one that is neither
// a keyword nor a report.
func ParseDriverText(body string) (DriverText, bool) {
	words := strings.Fields(body)
	if len(words) == 0 {
		return DriverText{}, false
	}
	first := strings.ToUpper(words[0])
	switch first {
	case "STOP", "UNSUBSCRIBE", "ቁም":
		return DriverText{Keyword: Stop}, true
	case "START", "UNSTOP":
		return DriverText{Keyword: Start}, true
	case "HELP", "?", "እርዳታ":
		return DriverText{Keyword: Help}, true
	}

	var t DriverText
	switch {
	case first == "ET" && len(words) >= 3:
		t.Ref, words = shipments.NormaliseRef(words[1]), words[2:]
	case strings.HasPrefix(first, "ET-") && len(words) >= 2: // the whole tracking number, pasted in
		t.Ref, words = shipments.NormaliseRef(first), words[1:]
	}
	status, ok := statusOf[ReportCode(words[0])]
	if !ok {
		return DriverText{}, false
	}
	t.Status, t.Note = status, strings.Join(words[1:], " ")
	return t, true
}

// Match finds which of a driver's loads, by their tracking numbers, a ref
// means. When it can't tell, it says why, for the driver.
func Match(loads []string, ref string) (index int, why string) {
	switch {
	case len(loads) == 0:
		return -1, "You have no active shipments."
	case ref == "" && len(loads) == 1:
		return 0, ""
	case ref == "":
		refs := make([]string, len(loads))
		for i, number := range loads {
			refs[i] = shipments.ShortRef(number)
		}
		return -1, "You have several shipments. Start with ET and the code, e.g. ET " + refs[0] + " 1. Yours: " +
			strings.Join(refs, ", ")
	}
	index = -1
	for i, number := range loads {
		if !strings.HasSuffix(shipments.NormaliseRef(number), ref) {
			continue
		}
		if index >= 0 {
			return -1, "More than one shipment ends in " + ref + ". Send more characters."
		}
		index = i
	}
	if index < 0 {
		return -1, "No active shipment of yours ends in " + ref + "."
	}
	return index, ""
}
