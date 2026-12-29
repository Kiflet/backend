package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
)

// drivers finds a driver (identity/app.Users).
type drivers interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error)
}

// companies finds a company (tenancy.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// outbox queues texts (Texts).
type outbox interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
}

// LoadTexts tell a load's customers and drivers by text what happens to it
// (FR-011, FR-016). Which texts a company sends is in its settings.
type LoadTexts struct {
	texts     outbox
	drivers   drivers
	companies companies
	wording   domain.Wording
}

// LoadTextsDeps are what LoadTexts need.
type LoadTextsDeps struct {
	Texts     outbox
	Drivers   drivers
	Companies companies
	Wording   domain.Wording
}

// NewLoadTexts makes LoadTexts.
func NewLoadTexts(d LoadTextsDeps) *LoadTexts {
	return &LoadTexts{texts: d.Texts, drivers: d.Drivers, companies: d.Companies, wording: d.Wording}
}

// Changed queues the texts a change to a load means, in its transaction. It
// subscribes to shipment.* on the bus.
func (l *LoadTexts) Changed(ctx context.Context, tx *database.Tx, ev events.Event) error {
	changed, ok := ev.Payload.(shipments.Changed)
	if !ok {
		return fmt.Errorf("%s carries %T, not a shipments.Changed", ev.Type, ev.Payload)
	}
	change, load := changed.Change, changed.Shipment
	text, toCustomers := domain.CustomerTextOf(change)
	if !toCustomers && !toldDrivers(change) {
		return nil
	}
	company := change.Company // as whoever made the change read it
	if company.ID == uuid.Nil {
		var err error
		if company, err = l.companies.Get(ctx, tx, load.TenantID); err != nil {
			return err
		}
	}
	if toCustomers && text.SentBy(company) {
		l.tellCustomers(ctx, tx, load, l.wording.Customer(text, company, load, change))
	}
	return l.tellDrivers(ctx, tx, company, load, change)
}

func (l *LoadTexts) tellCustomers(ctx context.Context, tx *database.Tx, load shipments.Shipment, told domain.Told) {
	send := func(phone, body string) {
		if body != "" {
			l.texts.Queue(ctx, tx, notify.Text{
				TenantID: load.TenantID, ShipmentID: load.ID, Phone: phone, Body: body, Purpose: notify.CustomerUpdate,
			})
		}
	}
	_, receiver := shipments.Receiver(load)
	send(receiver, told.Receiver)
	if load.ConsigneePhone != nil {
		send(load.CustomerPhone, told.Booker)
	}
}

// toldDrivers says whether a change is one drivers may be texted about.
func toldDrivers(c shipments.Change) bool {
	return (c.Type == "assigned" && c.NewDriver) || domain.DestinationMoved(c)
}

func (l *LoadTexts) tellDrivers(
	ctx context.Context, tx *database.Tx, company tenancy.Company, load shipments.Shipment, c shipments.Change,
) error {
	switch {
	case c.Type == "assigned" && c.NewDriver:
		if company.SMSDriverOnAssign {
			err := l.tellDriver(ctx, tx, load, c.DriverID, l.wording.Assigned(company, load), notify.DriverAssigned)
			if err != nil {
				return err
			}
		}
		// A load handed over on the road: the driver who had it stops.
		if c.PreviousDriverID == uuid.Nil || !shipments.IsOnRoad(c.From) {
			return nil
		}
		to, err := l.drivers.Get(ctx, tx, load.TenantID, c.DriverID)
		if err != nil {
			return err
		}
		body := domain.HandedOver(company, load, to.FullName)
		return l.tellDriver(ctx, tx, load, c.PreviousDriverID, body, notify.DriverMessage)
	case domain.DestinationMoved(c):
		return l.tellDriver(ctx, tx, load, c.DriverID, domain.Redirected(company, load), notify.DriverMessage)
	case c.To == shipments.StatusCancelled && shipments.IsActive(c.From):
		return l.tellDriver(ctx, tx, load, c.DriverID, domain.CalledOff(company, load, c.Reason), notify.DriverMessage)
	}
	return nil
}

// tellDriver texts a driver, if there is one and they have a phone number.
func (l *LoadTexts) tellDriver(
	ctx context.Context, tx *database.Tx, load shipments.Shipment, id uuid.UUID, body string, purpose notify.Purpose,
) error {
	if id == uuid.Nil {
		return nil
	}
	driver, err := l.drivers.Get(ctx, tx, load.TenantID, id)
	if errors.Is(err, identity.ErrNoUser) || (err == nil && driver.Phone == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	l.texts.Queue(ctx, tx, notify.Text{
		TenantID: load.TenantID, ShipmentID: load.ID, Phone: *driver.Phone, Body: body, Purpose: purpose,
	})
	return nil
}
