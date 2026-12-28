package domain

// DriverGroup is what a driver is doing now. A driver is in one group.
type DriverGroup string

// The groups of drivers.
const (
	DriverOnTrip    DriverGroup = "trip"      // carries a load, or has one waiting
	DriverAvailable DriverGroup = "available" // on duty with no load
	DriverOffDuty   DriverGroup = "off"
	DriverInactive  DriverGroup = "inactive" // deactivated
)

// DriverGroups are the drivers page's groups, in its order.
var DriverGroups = []DriverGroup{DriverOnTrip, DriverAvailable, DriverOffDuty, DriverInactive}

// GroupDriver is the group of a driver who is active or not, has so many
// loads, and is on duty or not.
func GroupDriver(active bool, loads int64, onDuty bool) DriverGroup {
	switch {
	case !active:
		return DriverInactive
	case loads > 0:
		return DriverOnTrip
	case onDuty:
		return DriverAvailable
	default:
		return DriverOffDuty
	}
}

// VehicleGroup is what a vehicle is doing now. A vehicle is in one group.
type VehicleGroup string

// The groups of vehicles.
const (
	VehicleOnRoad    VehicleGroup = "road"
	VehicleBooked    VehicleGroup = "booked" // has a load that hasn't left
	VehicleAvailable VehicleGroup = "available"
	VehicleOut       VehicleGroup = "out" // out of service
)

// VehicleGroups are the vehicles page's groups, in its order.
var VehicleGroups = []VehicleGroup{VehicleOnRoad, VehicleBooked, VehicleAvailable, VehicleOut}
