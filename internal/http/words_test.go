package http

import (
	"slices"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

type group string

func TestCodes(t *testing.T) {
	got := Codes(text.KindVehicleGroup, []group{"road", "out"})
	if len(got) != 2 || got[0].Code != "road" || got[0].Label == "road" || got[1].Label == got[0].Label {
		t.Errorf("the groups, with their words: %+v", got)
	}
	tabs := Tabs(text.KindVehicleGroup, []group{"road", "out"}, map[group]int{"out": 3})
	if tabs[0].Count != 0 || tabs[1].Count != 3 || tabs[1].Label != got[1].Label {
		t.Errorf("the tabs: %+v", tabs)
	}
}

func TestTab(t *testing.T) {
	tabs := []group{"all", "road"}
	for name, tt := range map[string]struct {
		asked *string
		want  group
	}{
		"none":  {nil, "all"},
		"empty": {new(""), "all"},
		"one":   {new("road"), "road"},
	} {
		if got, err := Tab(tt.asked, tabs); got != tt.want || err != nil {
			t.Errorf("%s: %q, %v; want %q", name, got, err, tt.want)
		}
	}
	_, err := Tab(new("sea"), tabs)
	if e, ok := apperror.As(err); !ok || e.Field != "tab" || e.Message != `There is no tab "sea".` {
		t.Errorf("an unknown one: %v", err)
	}
}

func TestOnPage(t *testing.T) {
	list := []int{1, 2, 3, 4, 5}
	const most = int(^uint(0) >> 1)
	for _, tt := range []struct {
		number, length int
		want           []int
	}{
		{1, 2, []int{1, 2}},
		{3, 2, []int{5}},
		{1, 5, list},
		{2, 5, nil},
		{4, 2, nil},
		{most, 100, nil}, // past the end, without overflowing
	} {
		if got := OnPage(list, tt.number, tt.length); !slices.Equal(got, tt.want) {
			t.Errorf("page %d of %d: %v, want %v", tt.number, tt.length, got, tt.want)
		}
	}
}

func TestUTC(t *testing.T) {
	if got := UTC(nil); got != nil {
		t.Errorf("no time: %v", got)
	}
	at := time.Date(2026, time.December, 28, 15, 0, 0, 0, time.FixedZone("EAT", 3*60*60))
	if got := UTC(&at); got.Hour() != 12 || !got.Equal(at) {
		t.Errorf("got %v, want %v", got, at.UTC())
	}
}
