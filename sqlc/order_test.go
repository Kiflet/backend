package sqlc_test

import (
	"regexp"
	"strings"
	"testing"
)

// settles are the columns that no two rows of a list share: with one of them last, its
// order is the same from one look to the next.
var settles = regexp.MustCompile(`(^|\.)(id|driver_id|device_id|client_id|seq|plate_number|number)$`)

// TestEveryListHasAnOrder (docs/rewrite.md, section 10): a list that is sorted ends with
// a column that no two of its rows share. Without one, rows of the same moment or the
// same count change places from one look to the next, and a list that is cut off, or
// read a page at a time, shows one twice and another never. One that is settled some
// other way, or needn't be, says why above the query:
//
//	-- name: ReportCancellations :many
//	-- order: a row for each reason.
func TestEveryListHasAnOrder(t *testing.T) {
	lists := 0
	for _, q := range everyQuery(t) {
		by := sortedBy(stripComments(q.body))
		if q.kind != "many" || by == "" {
			continue
		}
		lists++
		if why, ok := said(q.body, "order:"); ok {
			if len(why) < 10 {
				t.Errorf("%s: %s doesn't say what settles its order", q.file, q.name)
			}
			continue
		}
		if !settles.MatchString(by) {
			t.Errorf("%s: %s is sorted last by %q, which two rows may share: add a column that settles it, or say what does with \"-- order: <reason>\"", q.file, q.name, by)
		}
	}
	if lists < 60 {
		t.Errorf("found only %d lists", lists)
	}
}

// sortedBy is the last column that a query's rows are sorted by, "" for none: what is
// inside brackets sorts something else.
func sortedBy(sql string) string {
	var outside strings.Builder
	depth := 0
	for _, r := range sql {
		switch {
		case r == '(':
			depth++
		case r == ')':
			depth--
		case depth == 0:
			outside.WriteRune(r)
		}
	}
	_, by, ok := lastCut(strings.Join(strings.Fields(outside.String()), " "), "ORDER BY ")
	if !ok {
		return ""
	}
	for _, end := range []string{" LIMIT ", " FOR UPDATE", " OFFSET ", " ON CONFLICT ", ";"} {
		by, _, _ = strings.Cut(by+" ", end)
	}
	by = by[strings.LastIndex(by, ",")+1:]
	by = strings.TrimSpace(by)
	return strings.TrimSuffix(strings.TrimSuffix(by, " DESC"), " ASC")
}

// lastCut is strings.Cut at the last sep.
func lastCut(s, sep string) (before, after string, found bool) {
	if i := strings.LastIndex(s, sep); i >= 0 {
		return s[:i], s[i+len(sep):], true
	}
	return s, "", false
}
