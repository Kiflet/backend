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
