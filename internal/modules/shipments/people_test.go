package shipments

import (
	"testing"

	"github.com/kiflet/backend/internal/platform/geo"
)

func TestPlace(t *testing.T) {
	for _, tt := range []struct {
		city *string
		want string
	}{{nil, "Kality depot"}, {new(""), "Kality depot"}, {new("Adama"), "Adama"}} {
		if got := Place(tt.city, "Kality depot"); got != tt.want {
			t.Errorf("Place(%v) = %q, want %q", tt.city, got, tt.want)
		}
	}
}

func TestReceiver(t *testing.T) {
	booked := Shipment{CustomerName: "Abyssinia Traders", CustomerPhone: "0911000001"}
	named, unnamed := booked, booked
	named.ConsigneeName, named.ConsigneePhone = new("Lakeside Hardware"), new("0911000002")
	unnamed.ConsigneePhone = new("0911000003")
	for _, tt := range []struct {
		load        Shipment
		name, phone string
	}{
		{booked, "Abyssinia Traders", "0911000001"}, {named, "Lakeside Hardware", "0911000002"}, {unnamed, "", "0911000003"},
	} {
		if name, phone := Receiver(tt.load); name != tt.name || phone != tt.phone {
			t.Errorf("Receiver(%+v) = %q, %q; want %q, %q", tt.load, name, phone, tt.name, tt.phone)
		}
	}
}

func TestOriginPinned(t *testing.T) {
	adama, _ := geo.Lookup("Adama")
	for name, c := range map[string]struct {
		town     *string
		lat, lng *float64
		want     bool
	}{
		"the middle of its town": {new("Adama"), &adama.Lat, &adama.Lng, false},
		"elsewhere in it":        {new("Adama"), new(adama.Lat + 0.01), &adama.Lng, true},
		"in no town we know":     {new("Our farm"), &adama.Lat, &adama.Lng, true},
		"in none":                {nil, &adama.Lat, &adama.Lng, true},
		"nowhere":                {new("Adama"), nil, nil, false},
	} {
		if got := OriginPinned(Shipment{OriginCity: c.town, OriginLat: c.lat, OriginLng: c.lng}); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
