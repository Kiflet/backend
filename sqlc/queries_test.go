package sqlc_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// queryName starts a query: "-- name: GetShipment :one".
var queryName = regexp.MustCompile(`(?m)^-- name: (\w+) :(\w+)`)

// query is one that sqlc generates a method from. kind is one, many or exec.
type query struct{ file, name, kind, body string }

// everyQuery are the queries of the app: internal/db's, the modules', and those of the
// platform packages that keep something.
func everyQuery(t *testing.T) []query {
	t.Helper()
	files, err := filepath.Glob("queries/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	stores, err := filepath.Glob("../internal/*/*/store/queries/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, stores...)
	if len(files) < 20 {
		t.Fatalf("found only %d queries files", len(files))
	}
	var queries []query
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		starts := queryName.FindAllStringSubmatchIndex(src, -1)
		for i, m := range starts {
			end := len(src)
			if i+1 < len(starts) {
				end = starts[i+1][0]
			}
			queries = append(queries, query{file: f, name: src[m[2]:m[3]], kind: src[m[4]:m[5]], body: src[m[1]:end]})
		}
	}
	return queries
}

// said finds "-- <what> <reason>" on the lines straight after a query's name.
func said(body, what string) (string, bool) {
	_, rest, _ := strings.Cut(body, "\n")
	for line := range strings.Lines(rest) {
		comment, ok := strings.CutPrefix(strings.TrimSpace(line), "-- ")
		if !ok {
			break
		}
		if why, ok := strings.CutPrefix(comment, what); ok {
			return strings.TrimSpace(why), true
		}
	}
	return "", false
}

// stripComments drops "--" comments, so a comment that mentions tenant_id
// doesn't count as scoping the query.
func stripComments(sql string) string {
	var b strings.Builder
	for line := range strings.Lines(sql) {
		code, _, _ := strings.Cut(line, "--")
		b.WriteString(code)
		b.WriteString("\n")
	}
	return b.String()
}
