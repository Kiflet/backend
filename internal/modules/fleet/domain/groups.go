package domain

// What a driver or a vehicle is doing now, as the lists group them. The
// words are internal/platform/text's (office.driver_group.*,
// office.vehicle_group.*).

// Driver groups. A driver is in one of them.
const (
	DriverOnTrip    = "trip"      // carries a load, or has one waiting
	DriverAvailable = "available" // on duty with no load
	DriverOffDuty   = "off"
	DriverInactive  = "inactive" // deactivated
)

// DriverGroups are the drivers page's groups, in its order.
var DriverGroups = []string{DriverOnTrip, DriverAvailable, DriverOffDuty, DriverInactive}

// DriverGroup is the group a driver is in.
func DriverGroup(active bool, loads int64, onDuty bool) string {
	switch {
	case !active:
		return DriverInactive
	case loads > 0:
		return DriverOnTrip
	case onDuty:
		return DriverAvailable
	}
	return DriverOffDuty
}

// Vehicle groups. A vehicle is in one of them.
const (
	VehicleOnRoad    = "road"
	VehicleBooked    = "booked" // has a load that hasn't left
	VehicleAvailable = "available"
	VehicleOut       = "out" // out of service
)

// VehicleGroups are the vehicles page's groups, in its order.
var VehicleGroups = []string{VehicleOnRoad, VehicleBooked, VehicleAvailable, VehicleOut}

// VehicleGroup is the group a vehicle is in.
func VehicleGroup(active, onRoad bool, loads int64) string {
	switch {
	case !active:
		return VehicleOut
	case onRoad:
		return VehicleOnRoad
	case loads > 0:
		return VehicleBooked
	}
	return VehicleAvailable
}
