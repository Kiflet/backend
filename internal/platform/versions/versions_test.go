package versions

import (
	"net/http"
	"testing"
)

// TestParse: If-Match names the versions a change may go ahead on: strong
// tags only, "*" or none for any.
func TestParse(t *testing.T) {
	for _, tc := range []struct {
		header          string
		allows, refuses []int32
	}{
		{"", []int32{1, 7}, nil},
		{"*", []int32{1, 7}, nil},
		{`"3"`, []int32{3}, []int32{2, 4}},
		{`"9", "3"`, []int32{3, 9}, []int32{2}},
		{`W/"3"`, nil, []int32{3}},
		{`3`, nil, []int32{3}},
		{`3"`, nil, []int32{3}},
		{`"three"`, nil, []int32{3}},
	} {
		want := Parse(tc.header)
		for _, v := range tc.allows {
			if err := want.Check(v); err != nil {
				t.Errorf("If-Match %s refused version %d: %v", tc.header, v, err)
			}
		}
		for _, v := range tc.refuses {
			if want.Check(v) == nil {
				t.Errorf("If-Match %s allowed version %d", tc.header, v)
			}
		}
	}
}

func TestTag(t *testing.T) {
	if got := Tag(12); got != `"12"` {
		t.Errorf("the tag of version 12 is %s", got)
	}
	if err := Parse(Tag(12)).Check(12); err != nil {
		t.Errorf("a record's own tag: %v", err)
	}
}

func TestErrMismatch(t *testing.T) {
	if code, status := ErrMismatch.APICode(), ErrMismatch.Kind.HTTPStatus(); code != "version_mismatch" ||
		status != http.StatusPreconditionFailed {
		t.Errorf("answered %d %s", status, code)
	}
}
