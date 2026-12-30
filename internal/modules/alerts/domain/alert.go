// Package domain is the rules about alerts: what calls for one, what it says, what
// settles it, and who hears of it. It knows nothing of the database, HTTP or the clock.
package domain

import (
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/text"
)

// What an alert is about.
const (
	IssueReported       = "issue_reported"
	DelayReported       = "delay_reported"
	DriverOffline       = "driver_offline"
	ETAExceeded         = "eta_exceeded"
	PickupOverdue       = "pickup_overdue"
	RouteDeviation      = "route_deviation"
	LongStop            = "long_stop"
	RecordingStopped    = "recording_stopped"
	ProofElsewhere      = "pod_location_mismatch"
	DeliveredNoProof    = "delivered_without_pod"
	DeliveryHeld        = "delivery_held"
	DeliveryOnCancelled = "delivery_on_cancelled"
	Delivered           = "delivered"
	CustomerIssue       = "customer_reported_problem"
	DriverMessage       = "driver_message"
	SyncConflict        = "sync_conflict"
	LicenceDue          = "licence_due"
	InsuranceDue        = "insurance_due"
	InspectionDue       = "inspection_due"
	DriverLimitNear     = "driver_limit_near"
	SMSQuotaNear        = "sms_quota_near"
	SMSPaused           = "sms_paused"
)

// How bad it is.
const (
	Critical = "critical"
	Warning  = "warning"
	Info     = "info"
)

// Severities are how bad an alert may be, the worst first.
var Severities = []string{Critical, Warning, Info}

// Types are what an alert may be about, in the order that a person is offered them,
// the most urgent first.
var Types = []string{
	IssueReported, DeliveryHeld, CustomerIssue, DeliveryOnCancelled,
	DelayReported, ETAExceeded, PickupOverdue, RouteDeviation, LongStop, DriverOffline, RecordingStopped,
	ProofElsewhere, DeliveredNoProof, SyncConflict,
	LicenceDue, InsuranceDue, InspectionDue,
	Delivered, DriverMessage, DriverLimitNear, SMSQuotaNear, SMSPaused,
}

// problems are those that something has gone wrong with a load, for a person who wants
// to hear of nothing else.
var problems = []string{IssueReported, DeliveryHeld, CustomerIssue, DeliveryOnCancelled, DelayReported}

// aboutTheRoad are those that mean nothing any more once a load has arrived, or was
// cancelled.
var aboutTheRoad = []string{
	ETAExceeded, DelayReported, IssueReported, DriverOffline, PickupOverdue, LongStop, RecordingStopped,
}

// forTheCustomer are those about something that the customer should hear of too.
var forTheCustomer = []string{CustomerIssue, ETAExceeded, DelayReported, IssueReported, LongStop}

// Alert is something that a company's office should know of.
type Alert struct {
	TenantID uuid.UUID
	// ShipmentID, DriverID and VehicleID are what it is about; uuid.Nil for none.
	ShipmentID uuid.UUID
	DriverID   uuid.UUID
	VehicleID  uuid.UUID
	Type       string
	Severity   string
	Message    string
	// Episode names the situation that a timed check found, such as the time of arrival
	// that has passed. It is told of once: resolved, the alert comes back only with
	// another episode. Empty for an alert that something else than a check calls for.
	Episode string
}

// Title is what an alert of a type is called.
func Title(kind string) string { return words(text.KindAlert, kind) }

// words are the office's for a code, in English: alerts are written once, for everyone.
func words(kind, code string) string { return text.Label(text.English, text.Office, kind, code) }

// Page is where the office sees what an alert is about, below the site's address.
func (a Alert) Page() string {
	switch {
	case a.ShipmentID != uuid.Nil:
		return "/app/shipments/" + a.ShipmentID.String()
	case a.VehicleID != uuid.Nil:
		return "/app/vehicles/" + a.VehicleID.String()
	case a.DriverID != uuid.Nil:
		return "/app/drivers/" + a.DriverID.String()
	}
	return "/app/alerts"
}

// Tab is a part of the office's list.
type Tab string

// The tabs. TabResolved is what was resolved since the day began.
const (
	TabOpen     Tab = "open"
	TabResolved Tab = "resolved"
	TabAll      Tab = "all"
)

// Tabs are the list's, the first shown first.
var Tabs = []Tab{TabOpen, TabResolved, TabAll}

// Listed is an alert on the office's list.
type Listed struct {
	ID       uuid.UUID
	Type     string
	Severity string
	Message  string
	At       time.Time
	// Load, Driver and Vehicle are what it is about, each nil for none.
	Load    *Load
	Driver  *Driver
	Vehicle *Vehicle
	// Resolved is nil while it is open.
	Resolved *Resolution
}

// Load is the one that an alert is about.
type Load struct {
	ID             uuid.UUID
	TrackingNumber string
	Destination    *string
	Customer       Customer
}

// Customer is whose load it is.
type Customer struct{ Name, Phone string }

// Driver is the one that an alert is about, or who has its load.
type Driver struct {
	ID    uuid.UUID
	Name  string
	Phone *string
}

// Vehicle is the one that an alert is about.
type Vehicle struct {
	ID    uuid.UUID
	Plate string
}

// Resolution is how an alert ended.
type Resolution struct {
	At time.Time
	// By is nil for one that ended by itself.
	By   *string
	Note string
}

// Customer is whom the office may text about an alert; nil when it isn't about
// something that a customer should hear of.
func (l Listed) Customer() *Customer {
	if l.Load == nil || !slices.Contains(forTheCustomer, l.Type) {
		return nil
	}
	return &l.Load.Customer
}
