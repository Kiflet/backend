package domain

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
)

var (
	addis     = time.FixedZone("EAT", 3*60*60)
	company   = uuid.New()
	kebede    = uuid.New()
	selam     = uuid.New()
	loadID    = uuid.New()
	byKebede  = identity.Actor{TenantID: company, UserID: kebede, Name: "Kebede Alemu", Role: "driver"}
	byAlmaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	byNoName  = identity.Actor{TenantID: company, Role: "driver"}
	onTheRoad = shipments.Shipment{
		ID: loadID, TenantID: company, TrackingNumber: "KF-1", DriverID: &kebede, Status: shipments.StatusInTransit,
		DestinationCity: new("Adama"), DestinationAddress: "Bole road", DestinationLat: new(8.54),
	}
)

func loadThatIs(status string) shipments.Shipment {
	sh := onTheRoad
	sh.Status = status
	return sh
}

func TestAnswerTo(t *testing.T) {
	road := []string{
		"eta_exceeded", "delay_reported", "issue_reported", "driver_offline", "pickup_overdue", "long_stop", "recording_stopped",
	}
	reviewed := []string{"delivery_held", "delivery_on_cancelled"}
	// said is an alert about the load, and about the driver who has it.
	said := func(kind, severity, message string) Alert {
		return Alert{
			TenantID: company, ShipmentID: loadID, DriverID: kebede, Type: kind, Severity: severity, Message: message,
		}
	}
	long := strings.Repeat("ሀ", 230)
	for name, c := range map[string]struct {
		by     identity.Actor
		load   shipments.Shipment
		change shipments.Change
		want   Answer
	}{
		"a problem": {
			byKebede, onTheRoad, shipments.Change{Type: "status_changed", To: "issue", Reason: "breakdown", Note: "Flat tyre"},
			Answer{Settles: []string{"issue_reported"}, Raises: []Alert{
				said("issue_reported", "critical", "Kebede Alemu reported a problem on KF-1: Vehicle breakdown — Flat tyre"),
			}},
		},
		"a delay, by nobody we can name": {
			byNoName, onTheRoad, shipments.Change{Type: "status_changed", To: "delayed", Reason: "traffic"},
			Answer{Settles: []string{"delay_reported"}, Raises: []Alert{
				said("delay_reported", "warning", "The driver reported a delay on KF-1: Traffic"),
			}},
		},
		"a long story": {
			byKebede, onTheRoad, shipments.Change{Type: "status_changed", To: "delayed", Reason: "traffic", Note: long},
			Answer{Settles: []string{"delay_reported"}, Raises: []Alert{
				said("delay_reported", "warning", "Kebede Alemu reported a delay on KF-1: Traffic — "+strings.Repeat("ሀ", 140)),
			}},
		},
		"on the road again": {
			byKebede, onTheRoad, shipments.Change{Type: "status_changed", To: "in_transit"},
			Answer{Settles: []string{"delay_reported", "issue_reported"}},
		},
		"arrived":   {byKebede, onTheRoad, shipments.Change{Type: "status_changed", To: "arrived"}, Answer{}},
		"cancelled": {byAlmaz, onTheRoad, shipments.Change{Type: "status_changed", To: "cancelled"}, Answer{Settles: road}},
		"delivered": {
			byKebede, onTheRoad, shipments.Change{Type: "status_changed", To: "delivered"}, Answer{Settles: road},
		},
		"delivered, for a company that wants to know": {
			byKebede, onTheRoad, shipments.Change{
				Type: "status_changed", To: "delivered", Recipient: "Sara", Company: told(),
			},
			Answer{Settles: road, Raises: []Alert{said("delivered", "info", "KF-1 was delivered to Sara in Adama.")}},
		},
		"delivered, to nobody we can name": {
			byKebede, onTheRoad, shipments.Change{Type: "status_changed", To: "delivered", Company: told()},
			Answer{Settles: road, Raises: []Alert{said("delivered", "info", "KF-1 was delivered in Adama.")}},
		},
		"delivered, says a text": {
			byKebede, onTheRoad, shipments.Change{
				Type: "status_changed", To: "delivered", By: shipments.ByDriverText, Company: told(),
			},
			Answer{Settles: road, Raises: []Alert{
				said("delivered_without_pod", "warning",
					"Kebede Alemu reported KF-1 delivered by SMS, without a signature or photos. Confirm with the customer."),
				said("delivered", "info", "KF-1 was delivered in Adama."),
			}},
		},
		"more of a delay": {
			byKebede, loadThatIs("delayed"),
			shipments.Change{Type: "status_updated", To: "delayed", Reason: "security_checkpoint", Note: "Two hours more"},
			Answer{Settles: []string{"delay_reported"}, Raises: []Alert{
				said("delay_reported", "warning", "Kebede Alemu updated the delay on KF-1: Security checkpoint — Two hours more"),
			}},
		},
		"more of a problem": {
			byNoName, loadThatIs("issue"), shipments.Change{Type: "status_updated", To: "issue", Reason: "accident"},
			Answer{Settles: []string{"issue_reported"}, Raises: []Alert{
				said("issue_reported", "critical", "The driver updated the problem on KF-1: Accident"),
			}},
		},
		"when it was, after a text": {
			byKebede, loadThatIs("delayed"), shipments.Change{Type: "status_updated", To: "delayed", Dated: true}, Answer{},
		},
		"a problem from before it was cancelled": {
			byKebede, loadThatIs("cancelled"), shipments.Change{Type: "conflict", To: "issue"},
			Answer{Raises: []Alert{said("sync_conflict", "warning",
				"Kebede Alemu reported issue on KF-1 while offline, after the shipment had been changed to Cancelled.")}},
		},
		"a departure from before it was cancelled": {
			byKebede, loadThatIs("cancelled"), shipments.Change{Type: "conflict", To: "in_transit"}, Answer{},
		},
		"a delivery to review": {
			identity.Actor{UserID: selam}, onTheRoad, shipments.Change{
				Type: "pod_held", DriverID: selam, OccurredAt: time.Date(2026, 12, 30, 22, 5, 0, 0, time.UTC),
				Details: map[string]any{"recipient": "Sara", "reason": "cancelled"},
			},
			Answer{Raises: []Alert{{
				TenantID: company, ShipmentID: loadID, DriverID: selam, Type: "delivery_held", Severity: "critical",
				Message: "A driver recorded delivery of KF-1 to Sara at 31 Dec 01:05. " +
					"The shipment had been cancelled. Accept or dismiss it on the shipment page.",
			}}},
		},
		"a proof far away": {
			byKebede, onTheRoad, shipments.Change{Type: "pod_recorded", POD: &shipments.PODCheck{
				Driver: selam, HaveFix: true, Distance: 4260, Reason: "met_elsewhere",
			}},
			Answer{Raises: []Alert{{
				TenantID: company, ShipmentID: loadID, DriverID: selam, Type: "pod_location_mismatch", Severity: "warning",
				Message: "Delivery of KF-1 was recorded 4.3 km from the destination. The driver's reason: Recipient met the truck elsewhere.",
			}}},
		},
		"a proof near by, and no reason": {
			byKebede, onTheRoad, shipments.Change{Type: "pod_recorded", POD: &shipments.PODCheck{
				Driver: kebede, HaveFix: true, Distance: 640.4,
			}},
			Answer{Raises: []Alert{said("pod_location_mismatch", "warning", "Delivery of KF-1 was recorded 640 m from the destination.")}},
		},
		"a proof from who knows where": {
			byKebede, onTheRoad, shipments.Change{Type: "pod_recorded", POD: &shipments.PODCheck{Driver: kebede}},
			Answer{Raises: []Alert{said("pod_location_mismatch", "info",
				"Delivery of KF-1 was recorded without a GPS fix, so its location could not be checked.")}},
		},
		"a proof at the door, once the office had said so": {
			byKebede, loadThatIs("delivered"),
			shipments.Change{Type: "pod_recorded", POD: &shipments.PODCheck{Driver: kebede, HaveFix: true, Verified: true}},
			Answer{Settles: []string{"delivered_without_pod"}},
		},
		"a proof that nothing is known of": {byKebede, onTheRoad, shipments.Change{Type: "pod_recorded"}, Answer{}},
		"a delivery accepted": {
			byAlmaz, onTheRoad, shipments.Change{Type: "pod_accepted"},
			Answer{Settles: []string{"delivered_without_pod"}, OnceReviewed: reviewed},
		},
		"a delivery dismissed": {byAlmaz, onTheRoad, shipments.Change{Type: "pod_dismissed"}, Answer{OnceReviewed: reviewed}},
		"a customer's problem": {
			identity.Actor{Name: "Sara"}, onTheRoad, shipments.Change{Type: "customer_issue", Note: "100% wet " + long},
			Answer{Raises: []Alert{said("customer_reported_problem", "critical",
				"Sara reported a problem with KF-1: 100% wet "+strings.Repeat("ሀ", 191))}},
		},
		"a driver's message": {
			identity.Actor{UserID: selam, Name: "Selam", Role: "driver"}, onTheRoad,
			shipments.Change{Type: "message", Note: "Gate closed"},
			Answer{Raises: []Alert{{
				TenantID: company, ShipmentID: loadID, DriverID: selam, Type: "driver_message", Severity: "info",
				Message: "Selam on KF-1: Gate closed",
			}}},
		},
		"the office's message": {byAlmaz, onTheRoad, shipments.Change{Type: "message", Note: "Wait"}, Answer{}},
		"a note":               {byAlmaz, onTheRoad, shipments.Change{Type: "note", Note: "Paid"}, Answer{}},
	} {
		got := AnswerTo(shipments.Changed{Shipment: c.load, Actor: c.by, Change: c.change}, addis)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, got, c.want)
		}
	}
}

// told is a company that has an alert for every delivery.
func told() tenancy.Company {
	return tenancy.Company{Settings: tenancy.Settings{AlertOnDelivery: true}}
}

// A pin that isn't on the map can't be missed.
func TestProofOfALoadWithoutAPin(t *testing.T) {
	load := onTheRoad
	load.DestinationLat, load.DriverID = nil, nil
	got := AnswerTo(shipments.Changed{Shipment: load, Actor: byKebede, Change: shipments.Change{
		Type: "pod_recorded", POD: &shipments.PODCheck{HaveFix: true, Distance: 9000},
	}}, addis)
	if len(got.Raises)+len(got.Settles) != 0 {
		t.Errorf("%+v", got)
	}
	got = AnswerTo(shipments.Changed{Shipment: load, Actor: byAlmaz, Change: shipments.Change{
		Type: "status_changed", To: "issue", Reason: "accident",
	}}, addis)
	if len(got.Raises) != 1 || got.Raises[0].DriverID != uuid.Nil {
		t.Errorf("a load that nobody has: %+v", got)
	}
}

// What a person is offered is every type once, and what has a rule of its own is among it.
func TestTypes(t *testing.T) {
	seen := map[string]bool{}
	for _, kind := range Types {
		if seen[kind] || Title(kind) == kind || Title(kind) == "" {
			t.Errorf("%s is twice among the types, or has no words", kind)
		}
		seen[kind] = true
	}
	for _, kind := range slices.Concat(problems, aboutTheRoad, forTheCustomer) {
		if !seen[kind] {
			t.Errorf("%s isn't among the types", kind)
		}
	}
	if len(Types) != 22 {
		t.Errorf("%d types", len(Types))
	}
}
