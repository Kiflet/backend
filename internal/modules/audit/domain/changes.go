package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Change is one field that an action changed, as people read it. From is empty
// when the record didn't say what it was.
type Change struct{ Field, From, To string }

// Changes are the fields that differ between the values an action was recorded
// with, by name. Values that can't be read have none.
func Changes(was, now []byte) []Change {
	before, after := fieldsOf(was), fieldsOf(now)
	var out []Change
	for name, v := range after {
		old, had := before[name]
		if had && fmt.Sprint(old) == fmt.Sprint(v) {
			continue
		}
		c := Change{Field: strings.ReplaceAll(name, "_", " "), To: read(v)}
		if had {
			c.From = read(old)
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Change) int { return strings.Compare(a.Field, b.Field) })
	return out
}

// NameIn is the name an action was recorded with, such as a deleted company's;
// empty when there is none.
func NameIn(value []byte) string { return read(fieldsOf(value)["name"]) }

// fieldsOf is a recorded value's fields: none for nothing, or for what isn't
// an object.
func fieldsOf(value []byte) map[string]any {
	var out map[string]any
	if json.Unmarshal(value, &out) != nil {
		return nil
	}
	return out
}

// read is a recorded value as people read it: a large number without an
// exponent, and nothing for null.
func read(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}
