package shipments

import "github.com/kiflet/backend/internal/platform/geo"

// Place is where a load comes from or goes to, in a word: its town, or the
// address when it was booked without one.
func Place(city *string, address string) string {
	if city != nil && *city != "" {
		return *city
	}
	return address
}

// OriginPinned says whether where a load comes from was put on the map, rather
// than only named. That isn't kept: it was, unless it is the middle of its town.
func OriginPinned(s Shipment) bool {
	if s.OriginLat == nil || s.OriginLng == nil {
		return false
	}
	town, known := geo.Lookup(valueOf(s.OriginCity))
	return !known || town.Lat != *s.OriginLat || town.Lng != *s.OriginLng
}

// Receiver is who takes delivery of a load: its consignee, or the customer who
// booked it when it names none.
func Receiver(s Shipment) (name, phone string) {
	if s.ConsigneePhone == nil {
		return s.CustomerName, s.CustomerPhone
	}
	if s.ConsigneeName != nil {
		name = *s.ConsigneeName
	}
	return name, *s.ConsigneePhone
}
