package shipments

import "github.com/kiflet/backend/internal/modules/shipments/domain"

// The lists of codes that the driver app is sent, with their words.
var (
	AllStatuses   = domain.AllStatuses
	Priorities    = domain.Priorities
	DelayReasons  = domain.DelayReasons
	IssueReasons  = domain.IssueReasons
	CancelReasons = domain.CancelReasons
)

// Move is one of a driver's buttons: the status it leads to, and the code of its words.
type Move = domain.Move

// DriverMoves are a driver's buttons for a load in a status, the main one first.
func DriverMoves(from string) []Move { return domain.DriverMoves(from) }

// DriverTransitions are the statuses that a driver may move a load to from this one, the
// next step first.
func DriverTransitions(from string) []string {
	return domain.AllowedTransitions(from, domain.ActorDriver)
}

// CanRecordDelivery says whether a driver may record the delivery of a load in a status.
func CanRecordDelivery(status string) bool { return domain.CanRecordDelivery(status) }
