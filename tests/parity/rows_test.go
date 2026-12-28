//go:build parity

package parity

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// rows compares what the two apps stored: every table, row by row, but for
// what each makes up. What is kept as JSON (history, webhooks, idempotency
// keys, the audit log) is compared field by field like the rest, since old
// and new processes read each other's during a deploy.
func (r *run) rows(t *testing.T) {
	older, newer := r.tables(t, r.old), r.tables(t, r.new)
	ids := map[string]int{}
	for _, tables := range []map[string][]string{older, newer} {
		mine := map[string]bool{}
		for _, rows := range tables {
			for _, row := range rows {
				for _, v := range madeUp.FindAllString(row, -1) {
					mine[v] = true
				}
			}
		}
		for v := range mine {
			ids[v]++
		}
	}
	// What only one app has, and no answer said, is known by its shape.
	id := func(v string) string {
		if _, ok := r.pairs.newer[v]; ok || ids[v] == 2 {
			return v
		}
		return "<" + shape(v) + ">"
	}

	total := 0
	for _, table := range slices.Sorted(maps.Keys(older)) {
		for i, row := range newer[table] {
			newer[table][i] = known(r.pairs.older, row)
		}
		o, n := stored(older[table], id), stored(newer[table], id)
		total += len(older[table])
		var diffs []string
		for row, times := range o {
			if len(n[row]) != len(times) {
				diffs = append(diffs, fmt.Sprintf("%d, was %d of %s", len(n[row]), len(times), row))
				continue
			}
			for i := range times {
				if !together(times[i], n[row][i]) {
					diffs = append(diffs, fmt.Sprintf("times %v, were %v, in %s", n[row][i], times[i], row))
				}
			}
		}
		for row, times := range n {
			if _, ok := o[row]; !ok {
				diffs = append(diffs, fmt.Sprintf("%d, was 0 of %s", len(times), row))
			}
		}
		if len(diffs) > 0 {
			slices.Sort(diffs)
			t.Errorf("%s: %d differences\n\t%.6000s", table, len(diffs), strings.Join(diffs[:min(len(diffs), 6)], "\n\t"))
		}
	}
	t.Logf("%d rows in %d tables", total, len(older))
}

// tables reads every row of the app's database, as JSON.
func (r *run) tables(t *testing.T, a *app) map[string][]string {
	t.Helper()
	names, err := a.db.Query(t.Context(), `SELECT relname::text FROM pg_class
		WHERE relnamespace = 'public'::regnamespace AND relkind IN ('r', 'p') AND NOT relispartition
		AND relname NOT IN ('spatial_ref_sys', 'goose_db_version', 'parity_made')`)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for names.Next() {
		var name string
		if err := names.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out[name] = nil
	}
	if names.Err() != nil {
		t.Fatal(names.Err())
	}
	for name := range out {
		rows, err := a.db.Query(t.Context(), `SELECT to_jsonb(r)::text FROM "`+name+`" r`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var row string
			if err := rows.Scan(&row); err != nil {
				t.Fatal(err)
			}
			out[name] = append(out[name], row)
		}
		if rows.Err() != nil {
			t.Fatal(rows.Err())
		}
	}
	return out
}

var (
	// hashed finds the columns whose value is made with a salt or a key.
	hashed = regexp.MustCompile(`"([a-z_]*(?:hash|secret|sealed)[a-z_]*)": "(?:[^"\\]|\\.)*"`)
	// credentials are masked in the texts and email that carried one.
	credentials = regexp.MustCompile(`temporary password \S+|\d`)
)

// stored puts the rows of a table that are the same together, with the
// times each has: rows with the same text but for their times are one row
// made several times.
func stored(rows []string, id func(string) string) map[string][][]time.Time {
	out := map[string][][]time.Time{}
	for _, row := range rows {
		row = hashed.ReplaceAllString(row, `"$1": "<made with a key>"`)
		var times []time.Time
		row = madeUp.ReplaceAllStringFunc(row, func(v string) string {
			if at, ok := parseTime(v); ok {
				times = append(times, at)
				return "<time>"
			}
			return id(v)
		})
		if strings.Contains(row, `"sensitive": true`) {
			var fields map[string]any
			if json.Unmarshal([]byte(row), &fields) == nil {
				fields["body"] = credentials.ReplaceAllString(fmt.Sprint(fields["body"]), "#")
				row = pretty(fields)
			}
		}
		out[row] = append(out[row], times)
	}
	for _, times := range out {
		slices.SortFunc(times, func(a, b []time.Time) int { return slices.CompareFunc(a, b, time.Time.Compare) })
	}
	return out
}

func together(a, b []time.Time) bool {
	return slices.EqualFunc(a, b, func(a, b time.Time) bool { return a.Sub(b).Abs() <= near })
}
