package domain

import (
	"slices"
	"strings"
	"testing"
)

func TestWords(t *testing.T) {
	for action, want := range map[Action]string{
		"password_changed": "Changed their password",
		"tenant_deleted":   "Deleted a company",
		// One without words of its own is read as its code.
		"bridge_crossed": "bridge crossed",
	} {
		if got := action.Words(); got != want {
			t.Errorf("%s: %q, want %q", action, got, want)
		}
	}
}

func TestActions(t *testing.T) {
	all := Actions()
	if len(all) != len(words) {
		t.Errorf("%d actions, want the %d that have words", len(all), len(words))
	}
	if !slices.IsSortedFunc(all, func(a, b Action) int { return strings.Compare(a.Words(), b.Words()) }) {
		t.Errorf("not in the order of their words: %v", all)
	}
	if !slices.Contains(all, "settings_updated") {
		t.Error("settings_updated is missing")
	}
}

func TestChanges(t *testing.T) {
	for _, tt := range []struct {
		name     string
		was, now string
		want     []Change
	}{
		{"nothing recorded", ``, ``, nil},
		{"made", ``, `{"name":"Abebe","phone":null}`, []Change{{"name", "", "Abebe"}, {"phone", "", ""}}},
		{"one field of two", `{"name":"Abebe","city":"Adama"}`, `{"name":"Abebe","city":"Jimma"}`,
			[]Change{{"city", "Adama", "Jimma"}}},
		{"by name, in words", `{}`, `{"tax_id":"1","contact_phone":"2"}`,
			[]Change{{"contact phone", "", "2"}, {"tax id", "", "1"}}},
		{"a large number", `{"capacity_kg":20000000}`, `{"capacity_kg":30000000.5}`,
			[]Change{{"capacity kg", "20000000", "30000000.5"}}},
		{"taken away", `{"tin":"0012345678"}`, `{"tin":null}`, []Change{{"tin", "0012345678", ""}}},
		{"yes to no", `{"active":true}`, `{"active":false}`, []Change{{"active", "true", "false"}}},
		// What is only in the old value was not changed: it wasn't recorded.
		{"left out", `{"name":"Abebe"}`, `{}`, nil},
		{"not an object", `[1,2]`, `"text"`, nil},
		{"not JSON", `{`, `{`, nil},
	} {
		if got := Changes([]byte(tt.was), []byte(tt.now)); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %+v, want %+v", tt.name, got, tt.want)
		}
	}
}

func TestNameIn(t *testing.T) {
	for value, want := range map[string]string{
		`{"name":"Abay Freight","people":4}`: "Abay Freight",
		`{"people":4}`:                       "",
		`{"name":null}`:                      "",
		``:                                   "",
	} {
		if got := NameIn([]byte(value)); got != want {
			t.Errorf("the name in %s: %q, want %q", value, got, want)
		}
	}
}
