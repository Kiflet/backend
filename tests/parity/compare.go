// Package parity checks that a change to the code changed nothing a client can
// see: it runs the app as an earlier commit had it beside the app as it is now,
// each on its own copy of the same data, sends both the same requests, and
// compares every answer and then every row they stored.
//
// One difference it doesn't look for: the generated server reads a request's body
// before anyone looks for the record, so a body that isn't JSON, sent about a
// record that isn't there, is refused for the body (400), where the old app
// refused it for the record (404).
//
//	make parity
package parity

import (
	"bytes"
	"cmp"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"
)

// near is how far apart two times may be and count as the same: both apps
// are asked together, but not at the same instant.
const near = 30 * time.Second

// pairs says which value of the new app stands for which of the old one's:
// each makes its own IDs, codes and tokens, so the second app's are known
// by where they stand in its answers.
type pairs struct {
	newer, older map[string]string
	learned      []string // the old app's, in the order they were met
}

func newPairs() *pairs {
	return &pairs{newer: map[string]string{}, older: map[string]string{}}
}

// match says whether two made-up values stand for the same thing: always
// the same new one for an old one, and the other way round.
func (p *pairs) match(older, newer string) bool {
	was, known := p.newer[older]
	is, taken := p.older[newer]
	if known || taken {
		return was == newer && is == older
	}
	p.learn(older, newer)
	if shape(older) == "ET-" {
		// Texts name a load by the end of its number.
		p.learn(older[len(older)-endingLength:], newer[len(newer)-endingLength:])
	}
	return true
}

func (p *pairs) learn(older, newer string) {
	p.newer[older], p.older[newer] = newer, older
	p.learned = append(p.learned, older)
}

// unless runs a comparison, and forgets the pairs it met if it finds a
// difference: they may be of two things that aren't the same.
func (p *pairs) unless(compare func() []string) []string {
	before := len(p.learned)
	diffs := compare()
	if len(diffs) > 0 {
		for _, older := range p.learned[before:] {
			delete(p.older, p.newer[older])
			delete(p.newer, older)
		}
		p.learned = p.learned[:before]
	}
	return diffs
}

// known puts the values that stand for a text's own in their place: with
// p.newer, the new app's for the old one's. What is made up is taken whole,
// since a part of an ID may look like the end of a tracking number.
func known(in map[string]string, s string) string {
	return madeUpOrEnding.ReplaceAllStringFunc(s, func(v string) string {
		if to, ok := in[v]; ok {
			return to
		}
		return v
	})
}

// madeUp finds the parts of a text that each app makes up: times, IDs,
// tracking numbers, payment references, API keys and their first letters,
// webhooks' secrets, tokens, and the ETag of the driver app's settings,
// which has the release in it.
var madeUp = regexp.MustCompile(strings.Join([]string{
	`(\d{4}-\d\d-\d\d[T ]\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d(?::\d\d)?))`,
	`[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`,
	`ET-\d{8}-[0-9A-Z]{10}`,
	`(?:PAY|MOCK)-[0-9A-Z]+`,
	`kf_[a-z0-9]{6,}`,
	`whsec_[A-Za-z0-9+/=]+`,
	`[A-Za-z0-9_-]{20,}`,
	`"[0-9a-f]{16}"`,
}, "|"))

// endingLength is how much of a tracking number a text names a load by.
const endingLength = 4

// madeUpOrEnding finds, besides, what may be the end of a tracking number.
var madeUpOrEnding = regexp.MustCompile(madeUp.String() + `|\b[0-9A-Z]{4}\b`)

// text says whether two texts are the same but for what each app makes up.
func (p *pairs) text(older, newer string) bool {
	if older == newer || known(p.newer, older) == newer {
		return true
	}
	older = madeUpOrEnding.ReplaceAllStringFunc(older, func(v string) string {
		if len(v) > endingLength { // made up: compared below
			return v
		}
		return cmp.Or(p.newer[v], v)
	})
	olds, news := madeUp.FindAllStringIndex(older, -1), madeUp.FindAllStringIndex(newer, -1)
	if len(olds) != len(news) {
		return false
	}
	from, to := 0, 0
	for i := range olds {
		o, n := olds[i], news[i]
		if older[from:o[0]] != newer[to:n[0]] || !p.value(older[o[0]:o[1]], newer[n[0]:n[1]]) {
			return false
		}
		from, to = o[1], n[1]
	}
	return older[from:] == newer[to:]
}

// value says whether two made-up values can stand for each other: times
// near each other, and anything else of the same shape.
func (p *pairs) value(older, newer string) bool {
	if older == newer {
		return true
	}
	if at, ok := parseTime(older); ok {
		then, ok := parseTime(newer)
		return ok && at.Sub(then).Abs() <= near
	}
	return len(older) == len(newer) && shape(older) == shape(newer) && p.match(older, newer)
}

func parseTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999-07", "2006-01-02 15:04:05.999999-07"} {
		if at, err := time.Parse(layout, s); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}

// shape is what a made-up value starts with, which says what it is.
func shape(s string) string {
	for _, prefix := range []string{"ET-", "PAY-", "MOCK-", "kf_", "whsec_"} {
		if strings.HasPrefix(s, prefix) {
			return prefix
		}
	}
	if strings.Count(s, "-") == 4 && len(s) == 36 {
		return "id"
	}
	return "token"
}

// secrets are the fields whose value is made up and too short to be known
// by its look: a new driver's PIN, a new person's password.
var secrets = []string{".credential.value", ".value"}

// json lists the differences between two JSON answers, each with where it
// is.
func (p *pairs) json(older, newer []byte) []string {
	o, oerr := decode(older)
	n, nerr := decode(newer)
	if oerr != nil || nerr != nil {
		return p.lines(string(older), string(newer))
	}
	return p.tree("", o, n)
}

// lines is the first line that differs between two texts that aren't JSON:
// a CSV file, a page, a picture.
func (p *pairs) lines(older, newer string) []string {
	older, newer = settledFile(older), settledFile(newer)
	if p.text(older, newer) {
		return nil
	}
	was, is := strings.Split(older, "\n"), strings.Split(newer, "\n")
	for i := range min(len(was), len(is)) {
		if !p.text(was[i], is[i]) {
			return []string{fmt.Sprintf("line %d: %.300q, was %.300q", i+1, is[i], was[i])}
		}
	}
	return []string{fmt.Sprintf("%d lines, was %d", len(is), len(was))}
}

func decode(b []byte) (v any, err error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("more than one value: %w", err)
	}
	return v, nil
}

func (p *pairs) tree(at string, older, newer any) (diffs []string) {
	differs := func() []string {
		return []string{fmt.Sprintf("%s: %.200s, was %.200s", strings.TrimPrefix(at, "."), show(newer), show(older))}
	}
	if slices.Contains(measured, at) {
		return nil
	}
	switch o := older.(type) {
	case map[string]any:
		n, ok := newer.(map[string]any)
		if !ok {
			return differs()
		}
		if wordedNow(n) && o["code"] == n["code"] {
			return nil
		}
		for _, k := range slices.Sorted(maps.Keys(o)) {
			if v, ok := n[k]; ok {
				if dayOfADriver(o, k) {
					continue
				}
				diffs = append(diffs, p.tree(at+"."+k, o[k], v)...)
			} else {
				diffs = append(diffs, fmt.Sprintf("%s: gone, was %.200s", strings.TrimPrefix(at+"."+k, "."), show(o[k])))
			}
		}
		for _, k := range slices.Sorted(maps.Keys(n)) {
			if _, ok := o[k]; !ok && !addedSince(o, k) {
				diffs = append(diffs, fmt.Sprintf("%s: new, %.200s", strings.TrimPrefix(at+"."+k, "."), show(n[k])))
			}
		}
		return diffs
	case []any:
		n, ok := newer.([]any)
		if !ok {
			return differs()
		}
		if at == ".actions" {
			n = slices.DeleteFunc(slices.Clone(n), wordedNow)
		}
		if len(o) != len(n) {
			return []string{fmt.Sprintf("%s: %d items, was %d", strings.TrimPrefix(at, "."), len(n), len(o))}
		}
		if t, ok := ties[at]; ok {
			o, n = t.items(o), t.items(n)
		}
		for i := range o {
			diffs = append(diffs, p.tree(fmt.Sprintf("%s[%d]", at, i), o[i], n[i])...)
		}
		return diffs
	case string:
		n, ok := newer.(string)
		if ok && (p.text(o, n) || slices.Contains(secrets, at) && len(o) == len(n)) {
			return nil
		}
		return differs()
	case json.Number:
		n, ok := newer.(json.Number)
		if ok && (o == n || lasted.MatchString(at) && closeBy(o, n)) {
			return nil
		}
		return differs()
	default:
		if older == newer {
			return nil
		}
		return differs()
	}
}

// measured are the fields that say how the server is at that moment, and
// which release and which migrations it runs.
var measured = []string{
	".version", ".database.schema_needed", ".database.schema_version",
	".database.reply_ms", ".database.size_bytes", ".database.connections_open", ".database.connections_used",
}

// onPurpose are the faults of the old app that have been put right since, each
// by itself, by the operation and the only difference it makes to what that answers.
var onPurpose = map[string]string{
	// Someone added to the team without a role.
	"POST /team": `error.fields.role: new, "Choose a role."`,
}

// refusedNow are the readings that the old app answered as if a parameter that it
// couldn't read wasn't there, and that are refused since: the parameter, and what the refusal says of it.
var refusedNow = map[string]struct{ field, message string }{
	"/shipments?driver_id=wrong": {"driver_id", "Write driver_id as the ID of one of your drivers."},
	"/shipments?priority=wrong":  {"priority", "Choose a priority."},
	"/shipments?sort=wrong":      {"sort", `The list can't be sorted by "wrong".`},
}

// worded are the audited actions that the old app had no words for: its log gave
// their codes, and its filter didn't offer them.
var worded = map[string]string{
	"charge_added":          "Added a charge to a shipment",
	"charge_removed":        "Removed a charge from a shipment",
	"document_added":        "Added a document to a shipment",
	"document_removed":      "Removed a document from a shipment",
	"licence_reminder_sent": "Reminded a driver of their licence",
}

// wordedNow says whether v is one of those actions with its words.
func wordedNow(v any) bool {
	action, ok := v.(map[string]any)
	if !ok {
		return false
	}
	code, ok := action["code"].(string)
	return ok && worded[code] != "" && action["label"] == worded[code]
}

// dayOfADriver says whether field is one of a driver's figures that the old app counted
// from midnight in UTC, and that are counted from midnight in Addis Ababa since: which loads are between the two depends on the hour.
func dayOfADriver(figures map[string]any, field string) bool {
	_, driver := figures["delivered_in_all"]
	return driver && (field == "delivered_today" || field == "delivered_this_month")
}

// added are the fields that answers have had since the old app, each with one that was
// there beside it, which says whose answer it is.
var added = map[string]string{
	"actions":      "shipments_30_days", // a company in the operator's list
	"status_note":  "quick_messages",    // a load's page
	"status_since": "quick_messages",
}

// addedSince says whether field is one of those, missing from what the old app answered.
func addedSince(older map[string]any, field string) bool {
	beside, ok := added[field]
	_, its := older[beside]
	return ok && its
}

// unexpected are the differences in an operation's answer but for the one made
// on purpose, and whether that was among them.
func unexpected(operation string, diffs []string) (rest []string, mended bool) {
	expected, changed := onPurpose[operation]
	for _, d := range diffs {
		if changed && d == expected {
			mended = true
		} else {
			rest = append(rest, d)
		}
	}
	return rest, mended
}

// tie is a list whose order says nothing about items with the same count:
// Postgres gives those in the order it met them, which differs between two
// databases that hold the same rows. An item is told by its first fields.
type tie struct {
	header string // of the list as a CSV file
	column int    // the count's place in it
	count  string
	by     []string // what tells the items apart
}

// ties are the reports' lists, by where they are in the report's answer.
var ties = map[string]tie{
	".customers": {header: "Customer,Phone,Shipments,", column: 2, count: "shipments", by: []string{"name", "phone"}},
	".routes":    {header: "Origin,Destination,Delivered,", column: 2, count: "delivered", by: []string{"origin", "destination"}},
}

// settle puts the items with the same count, which are next to each other,
// in one order. The counts stay in the order they came.
func settle[T any](items []T, count, name func(T) string) []T {
	items = slices.Clone(items)
	for from := 0; from < len(items); {
		to := from + 1
		for to < len(items) && count(items[to]) == count(items[from]) {
			to++
		}
		slices.SortStableFunc(items[from:to], func(a, b T) int { return strings.Compare(name(a), name(b)) })
		from = to
	}
	return items
}

func (t tie) items(items []any) []any {
	field := func(item any, name string) string {
		m, _ := item.(map[string]any)
		return show(m[name])
	}
	return settle(items,
		func(item any) string { return field(item, t.count) },
		func(item any) string { return field(item, t.by[0]) + field(item, t.by[1]) })
}

// countIn is the count in a row of the CSV file; a row it can't read, such
// as the empty one at the end, is its own.
func (t tie) countIn(row string) string {
	fields, err := csv.NewReader(strings.NewReader(row)).Read()
	if err != nil || len(fields) <= t.column {
		return row
	}
	return fields[t.column]
}

// settledFile is a CSV file of one of these lists with its ties settled,
// and any other text as it is.
func settledFile(text string) string {
	for _, t := range ties {
		if !strings.HasPrefix(strings.TrimPrefix(text, "\ufeff"), t.header) {
			continue
		}
		header, rest, _ := strings.Cut(text, "\n")
		rows := settle(strings.SplitAfter(rest, "\n"), t.countIn, func(row string) string { return row })
		return header + "\n" + strings.Join(rows, "")
	}
	return text
}

// lasted finds the fields that say how long something took, in hours.
var lasted = regexp.MustCompile(`_hours$`)

func closeBy(older, newer json.Number) bool {
	o, oerr := older.Float64()
	n, nerr := newer.Float64()
	return oerr == nil && nerr == nil && math.Abs(o-n) <= near.Hours()
}

func show(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
