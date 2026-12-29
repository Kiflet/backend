package shipments

import "testing"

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
