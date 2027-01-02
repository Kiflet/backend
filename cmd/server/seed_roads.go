package main

import (
	"math/rand/v2"
	"slices"

	"github.com/kiflet/backend/internal/platform/geo"
)

// The demo's GPS trails follow the main roads, so a trip on the map looks
// like one: the towns each demo route passes through, in order, between its
// two ends. Real trails need none of this; they are the phone's positions.
var demoRoads = map[demoRoute][]point{
	{"Addis Ababa", "Adama"}: {
		{8.80, 38.90}, {8.75, 38.98}, {8.58, 39.12}, // Dukem, Bishoftu, Mojo
	},
	{"Addis Ababa", "Dire Dawa"}: {
		{8.80, 38.90}, {8.75, 38.98}, {8.58, 39.12}, {8.54, 39.27}, // Dukem, Bishoftu, Mojo, Adama
		{8.90, 39.92}, {8.98, 40.17}, {9.23, 40.75}, {9.08, 40.87}, // Metehara, Awash, Mieso, Asebe Teferi
		{9.22, 41.10}, {9.40, 41.55}, // Hirna, Kulubi
	},
	{"Addis Ababa", "Djibouti"}: {
		{8.80, 38.90}, {8.75, 38.98}, {8.58, 39.12}, {8.54, 39.27}, // Dukem, Bishoftu, Mojo, Adama
		{8.90, 39.92}, {8.98, 40.17}, {9.60, 40.36}, {10.17, 40.65}, // Metehara, Awash, Gewane road, Gewane
		{11.00, 40.75}, {11.42, 40.77}, {11.73, 40.98}, // Mille, Logia
		{11.69, 41.45}, {11.72, 41.83}, {11.51, 42.10}, // Dichoto, Galafi, Yoboki
		{11.40, 42.55}, {11.52, 42.85}, // Grand Bara, Arta
	},
	{"Addis Ababa", "Hawassa"}: {
		{8.80, 38.90}, {8.58, 39.12}, {8.15, 38.82}, {7.93, 38.72}, // Dukem, Mojo, Meki, Batu
		{7.35, 38.66}, {7.20, 38.60}, // Arsi Negele, Shashamane
	},
	{"Addis Ababa", "Bahir Dar"}: {
		{9.18, 38.75}, {9.31, 38.76}, {9.80, 38.73}, {10.00, 38.24}, // Sululta, Chancho, Fiche, Gohatsion
		{10.17, 38.13}, {10.33, 37.72}, {10.70, 37.27}, {10.70, 37.07}, // Dejen, Debre Markos, Finote Selam, Bure
		{10.95, 36.93}, {11.27, 36.83}, // Injibara, Dangila
	},
	{"Addis Ababa", "Gondar"}: {
		{9.18, 38.75}, {9.31, 38.76}, {9.80, 38.73}, {10.00, 38.24}, // Sululta, Chancho, Fiche, Gohatsion
		{10.17, 38.13}, {10.33, 37.72}, {10.70, 37.27}, {10.70, 37.07}, // Dejen, Debre Markos, Finote Selam, Bure
		{10.95, 36.93}, {11.27, 36.83}, {11.59, 37.39}, // Injibara, Dangila, Bahir Dar
		{11.92, 37.70}, {12.12, 37.78}, // Woreta, Addis Zemen
	},
	{"Addis Ababa", "Mekelle"}: {
		{9.32, 39.10}, {9.68, 39.53}, {9.85, 39.77}, {10.00, 39.90}, // Chacha, Debre Birhan, Debre Sina, Shewa Robit
		{10.72, 39.87}, {11.08, 39.74}, {11.13, 39.63}, {11.83, 39.60}, // Kemise, Kombolcha, Dessie, Woldia
		{12.15, 39.63}, {12.42, 39.56}, {12.78, 39.54}, // Kobo, Alamata, Maychew
	},
	{"Addis Ababa", "Jimma"}: {
		{8.92, 38.62}, {8.66, 38.21}, {8.53, 37.98}, {8.18, 37.58}, // Sebeta, Tullu Bollo, Woliso, Abelti
		{7.75, 37.23}, // Asendabo
	},
	{"Dire Dawa", "Jijiga"}: {
		{9.45, 41.95}, {9.31, 42.12}, {9.22, 42.33}, // Dengego, Harar, Babile
	},
}

// point is a place on the map.
type point struct{ lat, lng float64 }

// between is the place a fraction of the way from one to another.
func (p point) between(q point, f float64) point {
	return point{p.lat + (q.lat-p.lat)*f, p.lng + (q.lng-p.lng)*f}
}

// jitter moves a place by at most so many degrees, as a phone's fixes wobble.
func jitter(rng *rand.Rand, p point, deg float64) point {
	return point{p.lat + (rng.Float64()*2-1)*deg, p.lng + (rng.Float64()*2-1)*deg}
}

// trip is a truck's way from the pickup to the drop-off, along the route's road.
type trip struct {
	route    demoRoute
	from, to point
	// progress is how much of the way it has gone, 1 for all of it, and steps how many
	// stretches the positions divide that into.
	progress float64
	steps    int
}

// roadTrail is the demo's GPS trail for a trip: positions evenly spaced over what it has
// gone, one more than its steps, wobbling a little as a phone's fixes do.
func roadTrail(rng *rand.Rand, t trip) []point {
	line := slices.Concat([]point{t.from}, roadOf(t.route), []point{t.to})
	legs := make([]float64, len(line)-1)
	total := 0.0
	for i := range legs {
		legs[i] = geo.DistanceMeters(line[i].lat, line[i].lng, line[i+1].lat, line[i+1].lng)
		total += legs[i]
	}
	out := make([]point, 0, t.steps+1)
	for k := range t.steps + 1 {
		p := along(line, legs, total*t.progress*float64(k)/float64(t.steps))
		if k > 0 && k < t.steps {
			p = jitter(rng, p, 0.003)
		}
		out = append(out, p)
	}
	return out
}

// roadOf is the towns a route passes, which are the way back's in reverse.
func roadOf(r demoRoute) []point {
	if via, ok := demoRoads[r]; ok {
		return via
	}
	back := slices.Clone(demoRoads[demoRoute{r.to, r.from}])
	slices.Reverse(back)
	return back
}

// along is the place so many metres down a line, whose legs are so long.
func along(line []point, legs []float64, metres float64) point {
	i := 0
	for i < len(legs)-1 && metres > legs[i] {
		metres -= legs[i]
		i++
	}
	if legs[i] <= 0 {
		return line[i]
	}
	return line[i].between(line[i+1], min(metres/legs[i], 1))
}
