package parity

import (
	"slices"
	"strings"
	"testing"
)

// TestPairs: what the two apps make up may differ, the same way
// everywhere, and nothing else may.
func TestPairs(t *testing.T) {
	const (
		oldID, newID     = "0a1b2c3d-0000-4000-8000-00000000000a", "0a1b2c3d-0000-4000-8000-00000000000b"
		otherID          = "0a1b2c3d-0000-4000-8000-00000000000c"
		oldLoad, newLoad = "ET-20261228-ABCDEFGH23", "ET-20261228-23ABCDEFGH"
	)
	t.Run("a difference teaches nothing", func(t *testing.T) {
		p := newPairs()
		compare := func(older, newer string) []string {
			return p.unless(func() []string { return p.json([]byte(older), []byte(newer)) })
		}
		if got := compare(`{"id":"`+oldID+`","n":1}`, `{"id":"`+newID+`","n":2}`); len(got) != 1 {
			t.Errorf("differences: %q, want one", got)
		}
		if got := compare(`["`+oldID+`"]`, `["`+otherID+`"]`); len(got) > 0 {
			t.Errorf("differences: %q, want none", got)
		}
	})
	for _, tt := range []struct {
		name, older, newer string
		want               string // part of the one difference, or "" for none
	}{
		{"the same", `{"a":1,"b":[true,null]}`, `{"b":[true,null],"a":1}`, ""},
		{"an ID each", `{"id":"` + oldID + `","again":"` + oldID + `"}`, `{"id":"` + newID + `","again":"` + newID + `"}`, ""},
		{"an ID that changes", `{"id":"` + oldID + `","z":"` + oldID + `"}`, `{"id":"` + newID + `","z":"` + otherID + `"}`, "z:"},
		{"two IDs become one", `["` + oldID + `","` + newID + `"]`, `["` + otherID + `","` + otherID + `"]`, "[1]:"},
		{"an ID in a text", `{"t":"Load ` + oldLoad + ` is late"}`, `{"t":"Load ` + newLoad + ` is late"}`, ""},
		{"words around an ID", `{"t":"Load ` + oldLoad + ` is late"}`, `{"t":"Load ` + newLoad + ` was late"}`, "t:"},
		{"the end of a load's number", `["` + oldLoad + `","new shipment GH23"]`, `["` + newLoad + `","new shipment EFGH"]`, ""},
		{"another end", `["` + oldLoad + `","new shipment GH23"]`, `["` + newLoad + `","new shipment ABCD"]`, "[1]:"},
		{"times a moment apart", `{"at":"2026-12-28T10:00:00Z"}`, `{"at":"2026-12-28T10:00:01.5Z"}`, ""},
		{"times in two zones", `{"at":"2026-12-28T10:00:00Z"}`, `{"at":"2026-12-28T13:00:00+03:00"}`, ""},
		{"times apart", `{"at":"2026-12-28T10:00:00Z"}`, `{"at":"2026-12-28T10:05:00Z"}`, "at:"},
		{"how long it took", `{"transit_hours":0.0071}`, `{"transit_hours":0.0072}`, ""},
		{"a place", `{"lat":9.0071}`, `{"lat":9.0072}`, "lat:"},
		{"a missing field", `{"a":1,"b":null}`, `{"a":1}`, "b: gone"},
		{"a new field", `{"a":1}`, `{"a":1,"b":null}`, "b: new"},
		{"null for a list", `{"a":[]}`, `{"a":null}`, "a: null"},
		{"a number's last digit", `{"a":1.0}`, `{"a":1}`, "a: 1"},
		{"a shorter list", `{"a":[1,2]}`, `{"a":[1]}`, "a: 1 items, was 2"},
		{"a new driver's PIN", `{"credential":{"value":"1234"}}`, `{"credential":{"value":"9876"}}`, ""},
		{"a PIN elsewhere", `{"pin":{"value":"1234"}}`, `{"pin":{"value":"9876"}}`, "pin.value:"},
		{
			"customers with as many shipments", `{"customers":[{"name":"B","shipments":2},{"name":"A","shipments":2},{"name":"C","shipments":1}]}`,
			`{"customers":[{"name":"A","shipments":2},{"name":"B","shipments":2},{"name":"C","shipments":1}]}`, "",
		},
		{
			"another customer with as many", `{"customers":[{"name":"B","shipments":2},{"name":"A","shipments":2}]}`,
			`{"customers":[{"name":"A","shipments":2},{"name":"C","shipments":2}]}`, "customers[1].name:",
		},
		{"a new migration", `{"database":{"schema_version":1,"tables":2}}`, `{"database":{"schema_version":2,"tables":2}}`, ""},
		{"not JSON", "a,b\n1,2\n", "a,b\n1,3\n", "line 2:"},
		{
			"customers with as many shipments, as a file", "\ufeffCustomer,Phone,Shipments,Delivered\nB,1,2,1\n\"A, sons\",2,2,1\nC,3,1,1\n",
			"\ufeffCustomer,Phone,Shipments,Delivered\n\"A, sons\",2,2,1\nB,1,2,1\nC,3,1,1\n", "",
		},
		{
			"another customer with as many, as a file", "Customer,Phone,Shipments,Delivered\nB,1,2,1\nA,2,2,1\n",
			"Customer,Phone,Shipments,Delivered\nA,2,2,1\nC,1,2,1\n", "line 3:",
		},
		{
			"an audited action with words now", `{"entries":[{"action":{"code":"charge_added","label":"charge added"}}]}`,
			`{"entries":[{"action":{"code":"charge_added","label":"Added a charge to a shipment"}}]}`, "",
		},
		{
			"one with other words", `{"entries":[{"action":{"code":"charge_added","label":"charge added"}}]}`,
			`{"entries":[{"action":{"code":"charge_added","label":"Charged"}}]}`, "label:",
		},
		{
			"a filter that offers it now", `{"actions":[{"code":"login","label":"Signed in"}]}`,
			`{"actions":[{"code":"charge_added","label":"Added a charge to a shipment"},{"code":"login","label":"Signed in"}]}`, "",
		},
		{
			"a filter that offers another", `{"actions":[{"code":"login","label":"Signed in"}]}`,
			`{"actions":[{"code":"login","label":"Signed in"},{"code":"logout","label":"Signed out"}]}`, "actions: 2 items, was 1",
		},
		{
			"what may be done to a company in the list", `{"companies":[{"shipments_30_days":4}]}`,
			`{"companies":[{"shipments_30_days":4,"actions":["suspend"]}]}`, "",
		},
		{"what may be done to something else", `{"vehicle":{"id":1}}`, `{"vehicle":{"id":1,"actions":["update"]}}`, "vehicle.actions: new"},
		{"what was said with a load's status", `{"quick_messages":[]}`, `{"quick_messages":[],"status_note":"Flat tyre","status_since":null}`, ""},
		{"something else of its page", `{"quick_messages":[]}`, `{"quick_messages":[],"status_by":"Abebe"}`, "status_by: new"},
		{"a longer file", "a\n1", "a\n1\n2", "lines, was"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := newPairs().json([]byte(tt.older), []byte(tt.newer))
			switch {
			case tt.want == "" && len(got) > 0:
				t.Errorf("differences: %q, want none", got)
			case tt.want != "" && (len(got) != 1 || !strings.Contains(got[0], tt.want)):
				t.Errorf("differences: %q, want one with %q", got, tt.want)
			}
		})
	}
}

// TestEndingInAnID: an ID may hold, between its dashes, four digits that are
// also the end of a tracking number. They aren't one there.
func TestEndingInAnID(t *testing.T) {
	const id = "6e130c32-9f43-4915-f758-f3eac28ebf83"
	p := newPairs()
	p.match("ET-20261228-YA83GV4915", "ET-20261228-5TMZMYXK2P")
	if older, newer := "load 4915 of "+id, "load XK2P of "+id; !p.text(older, newer) {
		t.Errorf("%q and %q aren't the same", older, newer)
	}
	if len(p.learned) != 2 {
		t.Errorf("learned %q, want the tracking number and its end", p.learned)
	}
	if got, want := known(p.newer, "load 4915 of "+id), "load XK2P of "+id; got != want {
		t.Errorf("known: %q, want %q", got, want)
	}
}

// TestDayOfADriver: only a driver's day and month may differ, not the company's, nor what
// else is said of the driver.
func TestDayOfADriver(t *testing.T) {
	for _, c := range []struct {
		older, newer string
		same         bool
	}{
		{
			`{"figures":{"delivered_today":0,"delivered_this_month":4,"delivered_in_all":9}}`,
			`{"figures":{"delivered_today":1,"delivered_this_month":5,"delivered_in_all":9}}`, true,
		},
		{`{"figures":{"delivered_today":0,"delivered_in_all":9}}`, `{"figures":{"delivered_today":0,"delivered_in_all":8}}`, false},
		{`{"figures":{"delivered_today":0,"delivered_in_all":9}}`, `{"figures":{"delivered_in_all":9}}`, false},
		{`{"figures":{"delivered_today":0}}`, `{"figures":{"delivered_today":1}}`, false},
	} {
		if diffs := newPairs().json([]byte(c.older), []byte(c.newer)); (len(diffs) == 0) != c.same {
			t.Errorf("%s, was %s: %q", c.newer, c.older, diffs)
		}
	}
}

// TestUnexpected: a difference made on purpose is one operation's, word for word.
func TestUnexpected(t *testing.T) {
	const role = `error.fields.role: new, "Choose a role."`
	for _, c := range []struct {
		operation   string
		diffs, rest []string
		mended      bool
	}{
		{"POST /team", []string{role}, nil, true},
		{"POST /team", []string{"status: 500, was 400", role}, []string{"status: 500, was 400"}, true},
		{"POST /team", []string{`error.fields.role: new, "No."`}, []string{`error.fields.role: new, "No."`}, false},
		{"POST /drivers", []string{role}, []string{role}, false},
		{"POST /drivers", nil, nil, false},
		{"POST /team", nil, nil, false},
	} {
		if rest, mended := unexpected(c.operation, c.diffs); !slices.Equal(rest, c.rest) || mended != c.mended {
			t.Errorf("%s with %q: %q, %v; want %q, %v", c.operation, c.diffs, rest, mended, c.rest, c.mended)
		}
	}
}
