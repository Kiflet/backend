package domain

import "testing"

func TestCompare(t *testing.T) {
	adama := PlaceOf(new(8.54), new(39.27))
	for name, c := range map[string]struct {
		at, to   *Place
		precise  bool
		known    bool
		verified bool
		metres   int // of the distance; -1 for none
	}{
		"at the gate":               {PlaceOf(new(8.5405), new(39.27)), adama, true, true, true, 55},
		"in the same town":          {PlaceOf(new(8.56), new(39.27)), adama, false, true, true, 2223},
		"across town from the gate": {PlaceOf(new(8.56), new(39.27)), adama, true, true, false, 2223},
		"in another town":           {PlaceOf(new(8.98), new(38.75)), adama, false, true, false, 75229},
		"without a position":        {nil, adama, true, false, false, -1},
		"of a load to anywhere":     {adama, nil, true, true, false, -1},
	} {
		got := Compare(c.at, c.to, c.precise)
		metres := -1
		if got.Distance != nil {
			metres = int(*got.Distance)
		}
		if got.Known != c.known || got.Verified != c.verified || metres != c.metres {
			t.Errorf("%s: %+v, %d m away; want known %v, verified %v, %d m", name, got, metres, c.known, c.verified, c.metres)
		}
	}
}

func TestPlaceOf(t *testing.T) {
	zero, some := 0.0, 8.5
	for name, c := range map[string]struct {
		lat, lng *float64
		want     bool
	}{
		"a place":         {&some, &some, true},
		"on the equator":  {&zero, &some, true},
		"no latitude":     {nil, &some, false},
		"no longitude":    {&some, nil, false},
		"a lost position": {&zero, &zero, false},
	} {
		if got := PlaceOf(c.lat, c.lng); (got != nil) != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
