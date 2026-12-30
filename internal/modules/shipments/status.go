package shipments

import (
	"time"

	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// The statuses, for the modules that show or react to them. What may
// follow what is in domain.
const (
	StatusPending   = domain.StatusPending
	StatusAssigned  = domain.StatusAssigned
	StatusInTransit = domain.StatusInTransit
	StatusDelayed   = domain.StatusDelayed
	StatusIssue     = domain.StatusIssue
	StatusArrived   = domain.StatusArrived
	StatusDelivered = domain.StatusDelivered
	StatusCancelled = domain.StatusCancelled
)

// ByDriverText is a change that a driver made with a text (Change.By).
const ByDriverText = domain.ActorDriverSMS

// PriorityNormal is a load's priority unless someone raised it.
const PriorityNormal = domain.PriorityNormal

// IsActive reports whether a load in this status is a driver's work.
func IsActive(status string) bool { return domain.IsActiveStatus(status) }

// IsOnRoad reports whether a load in this status is being driven.
func IsOnRoad(status string) bool { return domain.IsOnRoad(status) }

// IsFinal reports whether nothing follows this status.
func IsFinal(status string) bool { return domain.IsFinalStatus(status) }

// StatusChange is what a load's driver or the office says that it is doing now.
// Who says so decides which statuses may follow the load's.
type StatusChange struct {
	Status string
	// Reason is the code of why a load is late or has a problem.
	Reason string
	Note   string
	// Lat and Lng are where the driver was, if their phone knew.
	Lat, Lng *float64
	// At is when it happened, for what a driver's app kept until it was online
	// again; zero is now.
	At time.Time
	// ClientID is the app's ID for it: it counts once, however often it is sent.
	ClientID string
}

// Delivery is what a proof of delivery says of a load.
type Delivery struct {
	ReceivedBy string
	// At is when the driver recorded it.
	At       time.Time
	Lat, Lng *float64
	// Reviewed says that the office accepts the proof now, after it was held;
	// Note is then what the history says of that.
	Reviewed bool
	Note     string
}

var (
	// ErrSameStatus is a change to the status a load has already, which whoever
	// asked may take as done.
	ErrSameStatus = domain.ErrSameStatus
	// ErrOvertaken is a driver's change from before the status that the load has
	// now. The history keeps it, and it isn't applied.
	ErrOvertaken = apperror.Conflict(
		"The shipment was changed while you were offline, so this update was not applied.")
)
