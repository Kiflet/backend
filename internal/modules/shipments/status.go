package shipments

import "github.com/kiflet/backend/internal/modules/shipments/domain"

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

// PriorityNormal is a load's priority unless someone raised it.
const PriorityNormal = domain.PriorityNormal

// IsActive reports whether a load in this status is a driver's work.
func IsActive(status string) bool { return domain.IsActiveStatus(status) }

// IsOnRoad reports whether a load in this status is being driven.
func IsOnRoad(status string) bool { return domain.IsOnRoad(status) }

// IsFinal reports whether nothing follows this status.
func IsFinal(status string) bool { return domain.IsFinalStatus(status) }

// ErrSameStatus is a change to the status a load has already, which whoever
// asked may take as done.
var ErrSameStatus = domain.ErrSameStatus
