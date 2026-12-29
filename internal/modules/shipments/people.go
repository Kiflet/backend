package shipments

// Place is where a load comes from or goes to, in a word: its town, or the
// address when it was booked without one.
func Place(city *string, address string) string {
	if city != nil && *city != "" {
		return *city
	}
	return address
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
