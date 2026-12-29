package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// queued plays Texts: it keeps what it is given.
type queued struct{ texts []notify.Text }

func (q *queued) Queue(_ context.Context, _ *database.Tx, m notify.Text) {
	q.texts = append(q.texts, m)
}

// staff plays identity: the drivers by their IDs, or a fault.
type staff struct {
	people map[uuid.UUID]identity.User
	fails  error
}

func (s staff) Get(_ context.Context, _ database.Conn, _, id uuid.UUID) (identity.User, error) {
	if s.fails != nil {
		return identity.User{}, s.fails
	}
	u, ok := s.people[id]
	if !ok {
		return identity.User{}, identity.ErrNoUser
	}
	return u, nil
}

// registry plays tenancy: one company, or a fault.
type registry struct {
	company tenancy.Company
	fails   error
}

func (r registry) Get(context.Context, database.Conn, uuid.UUID) (tenancy.Company, error) {
	return r.company, r.fails
}

// TestLoadTexts: who is texted of what happens to a load. What the texts say is
// the domain's to test.
func TestLoadTexts(t *testing.T) {
	const receiver, booker = "0911000002", "0911000001"
	had, has, phoneless := uuid.New(), uuid.New(), uuid.New()
	people := map[uuid.UUID]identity.User{
		had: {ID: had, Phone: new("0922000001")}, has: {ID: has, Phone: new("0922000002"), FullName: "Sara"},
		phoneless: {ID: phoneless},
	}
	all := tenancy.Company{
		ID: uuid.New(), Settings: tenancy.Settings{
			SMSOnCreated: true, SMSOnDispatched: true, SMSOnDelayed: true, SMSOnArrived: true,
			SMSOnDelivered: true, SMSOnCancelled: true, SMSDriverOnAssign: true,
		},
	}
	quiet := tenancy.Company{ID: all.ID}
	moved := map[string]any{"fields": []string{"destination"}}
	type text struct {
		phone   string
		purpose notify.Purpose
	}
	for name, tt := range map[string]struct {
		change  shipments.Change
		company tenancy.Company
		want    []text
	}{
		"booked": {
			shipments.Change{Type: "created"}, all, []text{{receiver, "customer_update"}, {booker, "customer_update"}},
		},
		"booked with a company that texts no one": {shipments.Change{Type: "created"}, quiet, nil},
		"arrived, for the receiver": {
			shipments.Change{Type: "status_changed", To: "arrived"}, all, []text{{receiver, "customer_update"}},
		},
		"a problem, which customers aren't told of": {shipments.Change{Type: "status_changed", To: "issue"}, all, nil},
		"assigned": {
			shipments.Change{Type: "assigned", From: "pending", DriverID: has, NewDriver: true}, all,
			[]text{{"0922000002", "driver_assigned"}},
		},
		"another truck": {shipments.Change{Type: "assigned", DriverID: has}, all, nil},
		"handed over before it left": {
			shipments.Change{Type: "assigned", From: "assigned", DriverID: has, PreviousDriverID: had, NewDriver: true}, all,
			[]text{{"0922000002", "driver_assigned"}},
		},
		"handed over on the road": {
			shipments.Change{Type: "assigned", From: "in_transit", DriverID: has, PreviousDriverID: had, NewDriver: true}, quiet,
			[]text{{"0922000001", "driver_message"}},
		},
		"goes elsewhere": {
			shipments.Change{Type: "edited", DriverID: has, Details: moved}, quiet, []text{{"0922000002", "driver_message"}},
		},
		"goes elsewhere, with no driver":       {shipments.Change{Type: "edited", Details: moved}, all, nil},
		"goes elsewhere, with one who is gone": {shipments.Change{Type: "edited", DriverID: uuid.New(), Details: moved}, all, nil},
		"goes elsewhere, with no phone":        {shipments.Change{Type: "edited", DriverID: phoneless, Details: moved}, all, nil},
		"cancelled on the road": {
			shipments.Change{Type: "status_changed", From: "in_transit", To: "cancelled", DriverID: has}, all,
			[]text{{receiver, "customer_update"}, {booker, "customer_update"}, {"0922000002", "driver_message"}},
		},
		"cancelled, which the company doesn't text": {
			shipments.Change{Type: "status_changed", From: "assigned", To: "cancelled", DriverID: has}, quiet,
			[]text{{"0922000002", "driver_message"}},
		},
		"cancelled after it was done": {
			shipments.Change{Type: "status_changed", From: "delivered", To: "cancelled", DriverID: has}, quiet, nil,
		},
	} {
		load := shipments.Shipment{
			ID: uuid.New(), TenantID: all.ID, CustomerPhone: booker, ConsigneePhone: new(receiver),
		}
		for _, carried := range []bool{true, false} { // the company comes with the change, or is looked up
			var q queued
			if tt.change.Company = tt.company; !carried {
				tt.change.Company = tenancy.Company{}
			}
			err := playedLoadTexts(&q, staff{people: people}, registry{company: tt.company}).
				Changed(t.Context(), nil, events.Event{Payload: shipments.Changed{Change: tt.change, Shipment: load}})
			var got []text
			for _, m := range q.texts {
				got = append(got, text{m.Phone, m.Purpose})
				if m.TenantID != all.ID || m.ShipmentID != load.ID || m.Body == "" {
					t.Errorf("%s: %+v", name, m)
				}
			}
			if err != nil || !slices.Equal(got, tt.want) {
				t.Errorf("%s: %v (%v), want %v", name, got, err, tt.want)
			}
		}
	}
}

// TestLoadTextsFail: a fault of ours undoes the change, since the rest of its
// transaction can't be saved either.
func TestLoadTextsFail(t *testing.T) {
	down, driver := errors.New("the database is down"), uuid.New()
	company := tenancy.Company{ID: uuid.New(), Settings: tenancy.Settings{SMSDriverOnAssign: true}}
	assigned := shipments.Change{Type: "assigned", DriverID: driver, NewDriver: true, Company: company}
	handedOver := shipments.Change{
		Type: "assigned", From: "in_transit", DriverID: driver, PreviousDriverID: uuid.New(), NewDriver: true,
		Company: tenancy.Company{ID: company.ID},
	}
	for name, tt := range map[string]struct {
		payload any
		staff   staff
		want    error
	}{
		"the company":                    {shipments.Changed{Change: shipments.Change{Type: "created"}}, staff{}, down},
		"the driver":                     {shipments.Changed{Change: assigned}, staff{fails: down}, down},
		"the driver it is handed to":     {shipments.Changed{Change: handedOver}, staff{fails: down}, down},
		"a driver it is handed to, gone": {shipments.Changed{Change: handedOver}, staff{}, identity.ErrNoUser},
	} {
		err := playedLoadTexts(&queued{}, tt.staff, registry{fails: down}).
			Changed(t.Context(), nil, events.Event{Payload: tt.payload})
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: %v, want %v", name, err, tt.want)
		}
	}
	err := playedLoadTexts(&queued{}, staff{}, registry{}).Changed(t.Context(), nil, events.Event{Type: "shipment.created"})
	if err == nil {
		t.Error("an event that carries no change is no error")
	}
}

func playedLoadTexts(q *queued, s staff, r registry) *LoadTexts {
	return NewLoadTexts(LoadTextsDeps{
		Texts: q, Drivers: s, Companies: r, Wording: domain.Wording{Location: time.UTC, Now: clock},
	})
}
