package domain

// Tabs are the office's groups of shipments, above the list, in order.
var Tabs = []string{"all", "pending", "active", "attention", "delivered", "cancelled"}

// TabStatuses are the statuses under a tab; none is every status.
func TabStatuses(tab string) []string {
	switch tab {
	case "pending":
		return []string{StatusPending}
	case "active":
		return ActiveStatuses
	case "attention":
		return []string{StatusDelayed, StatusIssue}
	case "delivered":
		return []string{StatusDelivered}
	case "cancelled":
		return []string{StatusCancelled}
	}
	return nil
}

// Boards are the overview's groups of shipments, in order.
var Boards = []string{"active", "attention", "waiting", "delivered"}

// Board is what a group of the overview holds: the statuses, the order it
// shows them in, and the tab of the list that has them all.
type Board struct {
	Statuses  []string
	Sort, Tab string
}

// BoardOf is one of the Boards; any other code is the first.
func BoardOf(code string) Board {
	switch code {
	case "attention":
		return Board{Statuses: TabStatuses("attention"), Sort: "eta_asc", Tab: "attention"}
	case "waiting":
		return Board{Statuses: []string{StatusPending, StatusAssigned}, Sort: "created_asc", Tab: "pending"}
	case "delivered":
		return Board{Statuses: TabStatuses("delivered"), Sort: "updated_desc", Tab: "delivered"}
	}
	return Board{Statuses: OnRoadStatuses, Sort: "eta_asc", Tab: "active"}
}
