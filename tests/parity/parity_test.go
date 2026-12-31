//go:build parity

package parity

import (
	"archive/zip"
	"bytes"
	"crypto/md5" //nolint:gosec // a file's digest, as the API takes it
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

// callers are everyone who asks for everything: nobody, the people and
// programs the steps signed in, and a company that must see nothing of the
// demo company's.
var callers = []string{"", "admin", "dispatcher", "manager", "rival", "platform", "driver", "key", "customer"}

// run is one comparison: the two apps, and what is known of each.
type run struct {
	t        *testing.T
	spec     *openapi3.T
	old, new *app
	// kept are the values the steps kept, and cookies each caller's.
	kept    map[*app]map[string]string
	cookies map[*app]map[string]map[string]string

	mu    sync.Mutex // guards pairs, in the readings that run at once
	pairs *pairs
	asked atomic.Int64
	// mended are the operations whose answer had its difference made on purpose.
	mended map[string]bool
}

// TestParity (operations): the app as it is answers as it did before the
// rewrite, and stores the same rows.
func TestParity(t *testing.T) {
	spec, err := openapi3.NewLoader().LoadFromFile("../../api/openapi/v1.yaml")
	if err != nil {
		t.Fatal(err)
	}
	r := &run{t: t, spec: spec, pairs: newPairs(), kept: map[*app]map[string]string{}, cookies: map[*app]map[string]map[string]string{}}
	r.old, r.new = startApps(t)
	now := time.Now().UTC()
	digest := md5.Sum([]byte(png)) //nolint:gosec // see the import
	for _, a := range []*app{r.old, r.new} {
		r.kept[a] = map[string]string{
			"now": now.Format(time.RFC3339), "earlier": now.Add(-10 * time.Minute).Format(time.RFC3339), "before": now.Add(-20 * time.Minute).Format(time.RFC3339),
			"tomorrow": now.AddDate(0, 0, 1).Format(time.DateOnly), "in_a_week": now.AddDate(0, 0, 7).Format(time.DateOnly),
			"in_ten_days": now.AddDate(0, 0, 10).Format(time.DateOnly), "in_two_weeks": now.AddDate(0, 0, 14).Format(time.DateOnly),
			"in_half_a_year": now.AddDate(0, 6, 0).Format(time.DateOnly),
			"png":            base64.StdEncoding.EncodeToString([]byte(png)), "png_size": strconv.Itoa(len(png)), "png_md5": hex.EncodeToString(digest[:]), "png_md5_64": base64.StdEncoding.EncodeToString(digest[:]),
		}
		r.cookies[a] = map[string]map[string]string{}
	}

	// In this order: the day makes what is read, and the refusals come
	// last, since a request that should be refused may not be.
	done := false
	t.Run("a day", func(t *testing.T) { done = r.day(t) })
	if !done {
		return
	}
	t.Run("reading", func(t *testing.T) { r.reading(t) })
	t.Run("refusals", func(t *testing.T) { r.refusals(t) })
	t.Run("rows", func(t *testing.T) { r.rows(t) })
	t.Logf("%d requests to each", r.asked.Load())
}

// day goes through the steps, and says whether it reached the last.
func (r *run) day(t *testing.T) (done bool) {
	t.Helper()
	worked := map[string]bool{}
	for i, s := range steps {
		for _, a := range []*app{r.old, r.new} {
			if s.sql != "" {
				if _, err := a.db.Exec(t.Context(), s.sql); err != nil {
					t.Fatalf("step %d: %s: %v", i, s.sql, err)
				}
			}
			if s.code != "" {
				r.kept[a]["code"] = a.code(t, s.code)
			}
			if s.link != "" {
				r.kept[a]["link"] = a.link(t, s.link)
			}
		}
		method, path, _ := strings.Cut(s.do, " ")
		of := map[*app]request{}
		for _, a := range []*app{r.old, r.new} {
			q := request{method: method, path: apiPath(r.fill(a, path)), body: []byte(r.fill(a, s.body)), header: map[string]string{}}
			for k, v := range s.header {
				q.header[k] = r.fill(a, v)
			}
			of[a] = q
		}
		older, newer := r.send(t, s.by, of)
		if older.status != s.want {
			t.Fatalf("step %d, %s as %q: the old app answers %d, want %d: %.400s", i, s.do, s.by, older.status, s.want, older.body)
		}
		if diffs := r.compare(older, newer); len(diffs) > 0 {
			t.Errorf("step %d, %s as %q:\n\t%s", i, s.do, s.by, strings.Join(diffs, "\n\t"))
		}
		r.keep(t, r.old, s.keep, older)
		r.keep(t, r.new, s.keep, newer)
		if op, _ := r.operation(method, of[r.old].path); op != "" && older.status < 300 {
			worked[op] = true
		}
	}
	for op := range r.operations {
		if !strings.HasPrefix(op, "GET ") && !worked[op] {
			t.Errorf("%s: no step uses it with success", op)
		}
	}
	return true
}

var placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)

// fill puts what an app's earlier answers held in the place of {name}.
func (r *run) fill(a *app, s string) string {
	return placeholder.ReplaceAllStringFunc(s, func(m string) string {
		v, ok := r.kept[a][m[1:len(m)-1]]
		if !ok {
			r.t.Fatalf("nothing kept as %s", m)
		}
		return v
	})
}

// keep remembers values of an answer, each named as in "load=id".
func (r *run) keep(t *testing.T, a *app, names string, from answer) {
	t.Helper()
	for field := range strings.FieldsSeq(names) {
		name, at, _ := strings.Cut(field, "=")
		v, err := decode(from.body)
		if err != nil {
			t.Fatalf("keeping %s: %v", field, err)
		}
		for key := range strings.SplitSeq(at, ".") {
			switch in := v.(type) {
			case map[string]any:
				v = in[key]
			case []any:
				if n, err := strconv.Atoi(key); err == nil && n < len(in) {
					v = in[n]
				} else {
					v = nil
				}
			default:
				v = nil
			}
		}
		if v == nil {
			t.Fatalf("keeping %s: the %s app's answer has none: %.600s", field, a.name, from.body)
		}
		r.kept[a][name] = fmt.Sprint(v)
	}
}

// apiPath is where a path of the specification is served. The checkout and
// the uploads are given as whole URLs.
func apiPath(path string) string {
	path = strings.TrimPrefix(path, "http://"+address)
	if strings.HasPrefix(path, "/dev/") || strings.HasPrefix(path, "/api/") {
		return path
	}
	return "/api/v1" + path
}

// send sends both apps their request at once, as a caller, and keeps the
// cookies each sets.
func (r *run) send(t *testing.T, by string, of map[*app]request) (older, newer answer) {
	t.Helper()
	n := r.asked.Add(1)
	out := map[*app]*answer{r.old: &older, r.new: &newer}
	var sent sync.WaitGroup
	for a, q := range of {
		header := map[string]string{
			"X-Forwarded-For": fmt.Sprintf("10.%d.%d.%d", n>>16&255, n>>8&255, n&255), "X-Request-Id": fmt.Sprintf("parity-%d", n),
			"User-Agent": "Mozilla/5.0 (X11; Linux x86_64) Firefox/147.0",
		}
		if len(q.body) > 0 {
			header["Content-Type"] = "application/json"
		}
		switch by {
		case "driver":
			header["Authorization"] = "Bearer " + r.kept[a]["driver_token"]
		case "key":
			header["Authorization"] = "Bearer " + r.kept[a]["key"]
		default:
			var kept []string
			for name, value := range r.cookies[a][by] {
				kept = append(kept, name+"="+value)
			}
			if len(kept) > 0 {
				header["Cookie"] = strings.Join(kept, "; ")
			}
		}
		maps.Copy(header, q.header)
		q.header = header
		sent.Go(func() {
			var err error
			if *out[a], err = a.send(q); err != nil {
				t.Errorf("%s %s to the %s app: %v", q.method, q.path, a.name, err)
			}
		})
	}
	sent.Wait()
	if older.status == http.StatusTooManyRequests {
		t.Errorf("%s %s as %q: too many requests, so nothing is compared", of[r.old].method, of[r.old].path, by)
	}
	for a, got := range out {
		for _, line := range got.header.Values("Set-Cookie") {
			c, err := http.ParseSetCookie(line)
			if err != nil {
				t.Errorf("the %s app's cookie %q: %v", a.name, line, err)
				continue
			}
			if r.cookies[a][by] == nil {
				r.cookies[a][by] = map[string]string{}
			}
			if r.cookies[a][by][c.Name] = c.Value; c.MaxAge < 0 {
				delete(r.cookies[a][by], c.Name)
			}
		}
	}
	return older, newer
}

// unlike are the headers that aren't compared as they are: the moment, what
// is left of a limit when many ask at once, and cookies, which are
// compared by their parts.
var unlike = []string{"Date", "Content-Length", "X-Ratelimit-Remaining", "X-Ratelimit-Reset", "Set-Cookie"}

// compare lists what differs between two answers.
func (r *run) compare(older, newer answer) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.pairs.unless(func() []string { return r.differences(older, newer) })
}

func (r *run) differences(older, newer answer) (diffs []string) {
	if older.status != newer.status {
		diffs = append(diffs, fmt.Sprintf("status: %d, was %d", newer.status, older.status))
	}
	for name := range maps.Keys(merged(older.header, newer.header)) {
		if o, n := strings.Join(older.header.Values(name), "; "), strings.Join(newer.header.Values(name), "; "); !slices.Contains(unlike, name) && !r.pairs.text(o, n) {
			diffs = append(diffs, fmt.Sprintf("%s: %q, was %q", name, n, o))
		}
	}
	diffs = append(diffs, r.compareCookies(older.header.Values("Set-Cookie"), newer.header.Values("Set-Cookie"))...)
	if strings.HasPrefix(older.header.Get("Content-Type"), "application/zip") && newer.status == older.status {
		return append(diffs, r.compareFiles(older.body, newer.body)...)
	}
	return append(diffs, r.pairs.json(older.body, newer.body)...)
}

func merged(a, b http.Header) http.Header {
	all := maps.Clone(a)
	maps.Copy(all, b)
	return all
}

func (r *run) compareCookies(older, newer []string) (diffs []string) {
	if len(older) != len(newer) {
		return []string{fmt.Sprintf("cookies: %q, was %q", newer, older)}
	}
	for i := range older {
		o, oerr := http.ParseSetCookie(older[i])
		n, nerr := http.ParseSetCookie(newer[i])
		if oerr != nil || nerr != nil || !r.pairs.text(o.Value, n.Value) || o.Expires.Sub(n.Expires).Abs() > near {
			diffs = append(diffs, fmt.Sprintf("cookie: %q, was %q", newer[i], older[i]))
			continue
		}
		o.Value, o.Expires, n.Value, n.Expires = "", time.Time{}, "", time.Time{}
		if o.String() != n.String() {
			diffs = append(diffs, fmt.Sprintf("cookie: %q, was %q", newer[i], older[i]))
		}
	}
	return diffs
}

// compareFiles compares two ZIP files by what is in them.
func (r *run) compareFiles(older, newer []byte) (diffs []string) {
	o, n := r.unzip(older), r.unzip(newer)
	if len(o) != len(n) {
		diffs = append(diffs, fmt.Sprintf("the file holds %d files, was %d", len(n), len(o)))
	}
	for i := range min(len(o), len(n)) {
		if !r.pairs.text(o[i].name, n[i].name) {
			diffs = append(diffs, fmt.Sprintf("file %d is %s, was %s", i, n[i].name, o[i].name))
		}
		for _, d := range r.pairs.json(o[i].body, n[i].body) {
			diffs = append(diffs, o[i].name+": "+d)
		}
	}
	return diffs
}

type zipped struct {
	name string
	body []byte
}

func (r *run) unzip(b []byte) (files []zipped) {
	z, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		r.t.Fatal(err)
	}
	for _, f := range z.File {
		in, err := f.Open()
		if err != nil {
			r.t.Fatal(err)
		}
		body, err := io.ReadAll(in)
		if err != nil {
			r.t.Fatal(err)
		}
		files = append(files, zipped{f.Name, body})
	}
	return files
}

// operations is every operation of the specification, as "GET /me".
func (r *run) operations(yield func(string, *openapi3.Operation) bool) {
	paths := r.spec.Paths.Map()
	for _, path := range slices.Sorted(maps.Keys(paths)) {
		ops := paths[path].Operations()
		for _, method := range slices.Sorted(maps.Keys(ops)) {
			if !yield(method+" "+path, ops[method]) {
				return
			}
		}
	}
}

// operation is the operation a request goes to: the one with the fewest
// placeholders that fits its path.
func (r *run) operation(method, path string) (name string, found *openapi3.Operation) {
	path, _, _ = strings.Cut(strings.TrimPrefix(path, "/api/v1"), "?")
	has := strings.Split(path, "/")
	fewest := len(has)
	for op, def := range r.operations {
		m, template, _ := strings.Cut(op, " ")
		want := strings.Split(template, "/")
		if m != method || len(want) != len(has) {
			continue
		}
		open, fits := 0, true
		for i := range want {
			if strings.HasPrefix(want[i], "{") {
				open++
			} else if want[i] != has[i] {
				fits = false
			}
		}
		if fits && open < fewest {
			name, found, fewest = op, def, open
		}
	}
	return name, found
}

// both is a request with the old app's path and body, for each app.
func (r *run) both(method, path string, body []byte, header map[string]string) map[*app]request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return map[*app]request{
		r.old: {method: method, path: apiPath(path), body: body, header: header},
		r.new: {method: method, path: apiPath(known(r.pairs.newer, path)), body: body, header: header},
	}
}

func query(path, name, value string) string { return path + "?" + url.Values{name: {value}}.Encode() }

func pretty(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
