package http

import (
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
)

// Towns are the ones a form offers.
func Towns() []api.TownOption {
	places := geo.Places()
	out := make([]api.TownOption, len(places))
	for i, p := range places {
		out[i] = api.TownOption{
			Name: p.Name, OtherNames: geo.OtherNames(p.Name), Region: p.Region, Lat: p.Lat, Lng: p.Lng,
		}
	}
	return out
}
