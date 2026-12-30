//go:build parity

package parity

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
)

const (
	// nothing is an ID that nothing has, and malformed is none.
	nothing   = "00000000-0000-4000-8000-000000000000"
	malformed = "x"
)

// examples finds the paths of real records for the operations on one, each with
// its company, by the start of their path: every one the demo company, the
// operator and the other companies have.
var examples = map[string]string{
	"/shipments/{ref}/pods/{pod}/media/{n}": `SELECT '/shipments/' || p.shipment_id || '/pods/' || p.id || '/media/' || n, p.tenant_id
		FROM proof_of_deliveries p, generate_series(0, 1) n ORDER BY p.recorded_at DESC, n LIMIT 20`,
	"/shipments/{ref}/pods/{pod}":           `SELECT '/shipments/' || shipment_id || '/pods/' || id, tenant_id FROM proof_of_deliveries ORDER BY recorded_at DESC LIMIT 5`,
	"/shipments/{ref}/documents/{document}": `SELECT '/shipments/' || shipment_id || '/documents/' || id, tenant_id FROM shipment_documents`,
	"/shipments/{ref}/charges/{charge}":     `SELECT '/shipments/' || shipment_id || '/charges/' || id, tenant_id FROM shipment_charges`,
	"/shipments/{ref}":                      `SELECT '/shipments/' || id, tenant_id FROM shipments UNION ALL (SELECT '/shipments/' || tracking_number, tenant_id FROM shipments LIMIT 2)`,
	"/drivers/{id}/reports/{report}":        `SELECT '/drivers/' || driver_id || '/reports/' || id, tenant_id FROM driver_diagnostics`,
	"/drivers/{id}":                         `SELECT '/drivers/' || id, tenant_id FROM users WHERE role = 'driver'`,
	"/vehicles/{id}":                        `SELECT '/vehicles/' || id, tenant_id FROM vehicles`,
	"/team/{id}":                            `SELECT '/team/' || id, tenant_id FROM users WHERE role <> 'driver'`,
	"/tickets/{id}":                         `SELECT '/tickets/' || id, tenant_id FROM support_tickets`,
	"/webhooks/{id}/deliveries/{delivery}":  `SELECT '/webhooks/' || endpoint_id || '/deliveries/' || id, tenant_id FROM webhook_deliveries LIMIT 5`,
	"/webhooks/{id}":                        `SELECT '/webhooks/' || id, tenant_id FROM webhook_endpoints`,
	"/invoices/{id}":                        `SELECT '/invoices/' || id, tenant_id FROM invoices`,
	"/payments/{id}":                        `SELECT '/payments/' || id, tenant_id FROM payments`,
	"/platform/companies/{id}":              `SELECT '/platform/companies/' || id, id FROM tenants`,
	"/platform/invoices/{id}":               `SELECT '/platform/invoices/' || id, tenant_id FROM invoices`,
	"/platform/payments/{id}":               `SELECT '/platform/payments/' || id, tenant_id FROM payments`,
	"/alerts/{id}":                          `SELECT '/alerts/' || id, tenant_id FROM alerts LIMIT 5`,
	"/views/{id}":                           `SELECT '/views/' || id, tenant_id FROM saved_filters`,
	"/api-keys/{id}":                        `SELECT '/api-keys/' || id, tenant_id FROM api_keys`,
	"/track/{number}":                       `SELECT '/track/' || tracking_number, tenant_id FROM shipments`,
}

// tokens are the operations on a link that was sent to someone, whose
// token no table has.
var tokens = map[string]string{
	"/confirm/{token}":           "0921000002",
	"/confirm/{token}/media/{n}": "0921000002",
}

// paths are the paths of an operation: with real records first, then with
// one that doesn't exist and one that can't.
func (r *run) paths(t *testing.T, template string) (real, wrong []string) {
	t.Helper()
	if !strings.Contains(template, "{") {
		return []string{template}, nil
	}
	fill := func(with string) string { return placeholder.ReplaceAllString(template, with) }
	wrong = []string{fill(nothing), fill(malformed)}
	if to, ok := tokens[template]; ok {
		older, newer := r.old.link(t, to), r.new.link(t, to)
		if !r.pairs.match(older, newer) {
			t.Fatalf("%s: the link sent to %s isn't the one sent before", template, to)
		}
		return []string{strings.NewReplacer("{token}", older, "{n}", "0").Replace(template)}, wrong
	}
	longest := ""
	for prefix := range examples {
		if (template == prefix || strings.HasPrefix(template, prefix+"/")) && len(prefix) > len(longest) {
			longest = prefix
		}
	}
	rest := strings.TrimPrefix(template, longest)
	if longest == "" || strings.Contains(rest, "{") {
		return nil, wrong
	}
	// Those of the operation's owner first: the wrong bodies are sent about the
	// first, and one the caller can't see would be refused whatever they are.
	rows, err := r.old.db.Query(t.Context(), `
		SELECT path FROM (SELECT *, row_number() OVER () AS n FROM (`+examples[longest]+`) e (path, company)) example
		ORDER BY company IS DISTINCT FROM (SELECT tenant_id FROM users WHERE email = $1), n`, inOffice[owner(template)])
	if err != nil {
		t.Fatalf("%s: %v", longest, err)
	}
	defer rows.Close()
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			t.Fatal(err)
		}
		real = append(real, path+rest)
	}
	if rows.Err() != nil || len(real) == 0 {
		t.Fatalf("%s: no example (%v)", longest, rows.Err())
	}
	return real, wrong
}

// inOffice is somebody of the company whose records an owner's are.
var inOffice = map[string]string{"admin": "demo@kiflet.et", "rival": "rahel@rival.example"}

// owner is who an operation is for, of those who can call it.
func owner(template string) string {
	switch {
	case strings.HasPrefix(template, "/platform/"):
		return "platform"
	case strings.HasPrefix(template, "/driver/"):
		return "driver"
	case template == "/track/mine":
		return "customer"
	case strings.HasPrefix(template, "/invoices"), strings.HasPrefix(template, "/payments"), strings.HasPrefix(template, "/tickets"):
		return "rival"
	}
	return "admin"
}

// reading asks for everything there is to read: every record as its owner,
// a few as everyone else, and each operation with every value of its
// parameters.
func (r *run) reading(t *testing.T) {
	type ask struct{ by, path string }
	asks := make(chan ask)
	var readers sync.WaitGroup
	for range 8 {
		readers.Go(func() {
			for a := range asks {
				r.read(t, a.by, a.path)
			}
		})
	}
	refused := maps.Clone(refusedNow)
	for op, def := range r.operations {
		method, template, _ := strings.Cut(op, " ")
		// The specification may be corrected, in a pull request of its own;
		// make api-breaking and the contract tests check it.
		if method != http.MethodGet || template == "/openapi.json" {
			continue
		}
		real, wrong := r.paths(t, template)
		for _, by := range callers {
			some := real
			if by != owner(template) {
				some = real[:min(len(real), 3)]
			}
			for _, path := range append(some, wrong...) {
				asks <- ask{by, path}
			}
		}
		if len(real) == 0 {
			continue
		}
		for _, p := range def.Parameters {
			if p.Value.In != openapi3.ParameterInQuery {
				continue
			}
			for _, v := range values(p.Value) {
				path := query(real[0], p.Value.Name, v)
				if p.Value.Name == "sort" && strings.HasPrefix(v, "tracking") {
					// The numbers of new loads are made at random, and sort
					// as they fall: only those the seed booked.
					yesterday := time.Now().AddDate(0, 0, -1)
					path += "&to=" + yesterday.Format(time.DateOnly) + "&created_to=" + yesterday.UTC().Format(time.RFC3339)
				}
				asks <- ask{owner(template), path}
				delete(refused, path)
			}
		}
	}
	close(asks)
	readers.Wait()
	for path := range refused {
		t.Errorf("GET %s is to be refused, and wasn't asked", path)
	}
}

// read compares one reading. A difference has to show twice: a list may be
// read on one app a second before the clock moves on, and on the other
// after.
func (r *run) read(t *testing.T, by, path string) {
	if _, ok := refusedNow[path]; ok {
		r.readRefused(t, by, path)
		return
	}
	var diffs []string
	for range 3 {
		older, newer := r.send(t, by, r.both(http.MethodGet, path, nil, nil))
		if diffs = r.compare(older, newer); len(diffs) == 0 {
			return
		}
	}
	t.Errorf("GET %s as %q:\n\t%s", path, by, strings.Join(diffs[:min(len(diffs), 8)], "\n\t"))
}

// readRefused checks a reading that the old app answered and the new one refuses.
func (r *run) readRefused(t *testing.T, by, path string) {
	older, newer := r.send(t, by, r.both(http.MethodGet, path, nil, nil))
	var said struct {
		Error struct {
			Fields map[string]string `json:"fields"`
		} `json:"error"`
	}
	err := json.Unmarshal(newer.body, &said)
	want := refusedNow[path]
	if older.status != http.StatusOK || newer.status != http.StatusBadRequest || err != nil ||
		len(said.Error.Fields) != 1 || said.Error.Fields[want.field] != want.message {
		t.Errorf("GET %s as %q: status %d, was %d, and says %.300s: want it refused now with %q",
			path, by, newer.status, older.status, newer.body, want.message)
	}
}

// values are what a parameter is tried with: each of its codes, or a few
// of its kind, and one that is wrong.
func values(p *openapi3.Parameter) (out []string) {
	schema := p.Schema.Value
	if schema.Type.Is(openapi3.TypeArray) {
		schema = schema.Items.Value
	}
	for _, v := range schema.Enum {
		out = append(out, strings.Trim(pretty(v), `"`))
	}
	switch {
	case len(out) > 0:
	case schema.Type.Is(openapi3.TypeInteger):
		out = []string{"1", "2", "0", "-1", "7", "1000000"}
	case schema.Type.Is(openapi3.TypeBoolean):
		out = []string{"true", "false"}
	default:
		out = words[p.Name]
		if out == nil {
			out = []string{"Addis Ababa", "Adama", "2026-12-20", "2026-12-20T10:00:00Z", "2027-01-05", nothing}
		}
	}
	return append(out, "", "wrong")
}

// words are what the parameters that take a word are tried with.
var words = map[string][]string{
	"tab": {
		"all", "active", "open", "late", "unassigned", "pending", "assigned", "moving", "in_transit", "delivered", "cancelled", "resolved", "critical",
		"on_road", "available", "free", "offline", "papers", "inactive", "deactivated", "out_of_service", "waiting", "answered", "closed", "issues", "today",
	},
	"board":    {"active", "late", "unassigned", "all"},
	"status":   {"pending", "assigned", "in_transit", "delayed", "issue", "arrived", "delivered", "cancelled", "pending,delivered"},
	"q":        {"a", "ET-", "Cement", "0912", "Dawit", "%", "_", `"`, "ሀ"},
	"type":     {"driver_offline", "issue_reported", "eta_exceeded", "delivery_held", "delivered", "driver_message"},
	"severity": {"critical", "warning", "info"},
	"action":   {"login", "shipment.create", "settings.update"},
	"ip":       {"10.0.0.1", "127.0.0.1"},
	// Whatever is no ID is refused alike: "wrong" is tried of every parameter.
	"driver_id": {nothing},
}

// refusals sends every operation that changes something what it must
// refuse: from people who may not, on records that don't exist, and with
// bodies that are no JSON, that leave everything out, and with each field
// of another type or far too long. They go one at a time, so that both apps
// see them in the same order.
//
// What the old app got wrong and the new one has right is the only difference
// there may be, and it has to be there (onPurpose).
func (r *run) refusals(t *testing.T) {
	r.mended = map[string]bool{}
	defer func() {
		for operation, change := range onPurpose {
			if !r.mended[operation] {
				t.Errorf("%s answers as it did before: want %s", operation, change)
			}
		}
	}()
	for op, def := range r.operations {
		method, template, _ := strings.Cut(op, " ")
		if method == http.MethodGet {
			continue
		}
		real, wrong := r.paths(t, template)
		kind, bodies := wrongBodies(def)
		header := map[string]string{"Content-Type": kind}
		for _, by := range callers {
			for _, path := range wrong {
				r.refuse(t, by, method, path, bodies[0], header)
			}
			// Without a body, a real record would be changed, or the
			// caller signed out.
			if by == "" || kind != "" {
				if len(real) > 0 {
					r.refuse(t, by, method, real[0], bodies[0], header)
				}
			}
		}
		if len(real) == 0 {
			real = wrong
		}
		if kind != "" {
			for _, body := range bodies {
				r.refuse(t, owner(template), method, real[0], body, header)
			}
		}
	}
}

func (r *run) refuse(t *testing.T, by, method, path, body string, header map[string]string) {
	older, newer := r.send(t, by, r.both(method, path, []byte(body), header))
	diffs, mended := unexpected(method+" "+path, r.compare(older, newer))
	if mended {
		r.mended[method+" "+path] = true
	}
	if len(diffs) > 0 {
		t.Errorf("%s %s as %q with %.80q:\n\t%s", method, path, by, body, strings.Join(diffs[:min(len(diffs), 8)], "\n\t"))
	}
}

// wrongBodies are an operation's kind of body and what it is sent instead
// of a right one, an empty object first.
func wrongBodies(op *openapi3.Operation) (kind string, bodies []string) {
	if op.RequestBody == nil {
		return "", []string{""}
	}
	for k, media := range op.RequestBody.Value.Content {
		if k != "application/json" {
			return strings.NewReplacer("image/*", "image/png", "*/*", "application/pdf").Replace(k), []string{"x", ""}
		}
		bodies = []string{`{}`, `{`, `[]`, `null`, `"x"`, ``, `{} {}`, `{"unknown":1}`}
		fields := map[string]*openapi3.Schema{}
		gather(media.Schema.Value, fields)
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			f := fields[name]
			switch {
			case f.Type.Is(openapi3.TypeString):
				bodies = append(bodies, `{"`+name+`":5}`, `{"`+name+`":""}`, `{"`+name+`":"`+strings.Repeat("long ", 1200)+`"}`)
			case f.Type.Is(openapi3.TypeInteger), f.Type.Is(openapi3.TypeNumber):
				bodies = append(bodies, `{"`+name+`":"5"}`, `{"`+name+`":-1}`, `{"`+name+`":1.5}`, `{"`+name+`":1e30}`)
			default:
				bodies = append(bodies, `{"`+name+`":"x"}`, `{"`+name+`":5}`, `{"`+name+`":{}}`, `{"`+name+`":[5]}`)
			}
			bodies = append(bodies, `{"`+name+`":null}`)
		}
		return k, bodies
	}
	return "", []string{""}
}

func gather(s *openapi3.Schema, into map[string]*openapi3.Schema) {
	for name, f := range s.Properties {
		into[name] = f.Value
	}
	for _, part := range s.AllOf {
		gather(part.Value, into)
	}
}
