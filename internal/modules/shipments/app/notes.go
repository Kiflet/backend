package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
)

// textedLength is how much of a message goes by SMS.
const textedLength = 400

// people are the companies' people (identity/app.Users).
type people interface {
	Get(ctx context.Context, conn database.Conn, tenantID, id uuid.UUID) (identity.User, error)
}

// phones are the drivers' phones (driversync/app.Service).
type phones interface {
	// LastSync is when a driver's app was last heard from; zero for never.
	LastSync(ctx context.Context, conn database.Conn, driverID uuid.UUID) (time.Time, error)
}

// texts send SMS (notify/app.Texts).
type texts interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Text)
}

// Notes are what the office and the drivers write about a load.
type Notes struct {
	changes
	people people
	phones phones
	texts  texts
}

// NotesDeps are what Notes needs of the rest of the app.
type NotesDeps struct {
	DB        db
	Loads     Service
	Companies companies
	People    people
	Phones    phones
	Texts     texts
	Now       func() time.Time
}

// NewNotes makes Notes.
func NewNotes(d NotesDeps) *Notes {
	return &Notes{
		changes: changes{db: d.DB, loads: d.Loads, companies: d.Companies, now: d.Now, zone: time.UTC},
		people:  d.People, phones: d.Phones, texts: d.Texts,
	}
}

// Add notes something about a load, for the office alone.
func (n *Notes) Add(ctx context.Context, by identity.Actor, id uuid.UUID, note string) error {
	return n.write(ctx, by, id, note, func(ctx context.Context, c change, sh shipments.Shipment, note string) error {
		return c.record(ctx, sh, shipments.Change{Type: "note", Note: note})
	})
}

// WriteToOffice keeps what a load's driver writes to the office. clientID is
// their app's ID for it, so that it is kept once however often it is sent, and at
// is when they wrote it.
func (n *Notes) WriteToOffice(
	ctx context.Context, by identity.Actor, id uuid.UUID, message, clientID string, at time.Time,
) error {
	return n.write(ctx, by, id, message, func(
		ctx context.Context, c change, sh shipments.Shipment, message string,
	) error {
		if database.OrZero(sh.DriverID) != by.UserID {
			return notTheirs(sh)
		}
		return c.record(ctx, sh, shipments.Change{
			Type: "message", Note: message, DriverID: by.UserID, VisibleToDriver: true,
			ClientID: clientID, OccurredAt: at,
		})
	})
}

// WriteToDriver sends a message to a load's driver, and by SMS as well when that
// is asked for or their app hasn't been heard from lately. It says whether it went
// by SMS.
func (n *Notes) WriteToDriver(
	ctx context.Context, by identity.Actor, id uuid.UUID, message string, bySMS bool,
) (texted bool, err error) {
	err = n.write(ctx, by, id, message, func(
		ctx context.Context, c change, sh shipments.Shipment, message string,
	) error {
		if sh.DriverID == nil {
			return apperror.Invalid("text", "No driver is assigned to this shipment yet.")
		}
		happened := shipments.Change{Type: "message", Note: message, DriverID: *sh.DriverID, VisibleToDriver: true}
		quiet := false
		if !bySMS {
			if quiet, err = n.quiet(ctx, c, *sh.DriverID); err != nil {
				return err
			}
		}
		if bySMS || quiet {
			if texted, err = n.text(ctx, c, sh, message); err != nil {
				return err
			}
		}
		if texted {
			happened.Details = map[string]any{"sms": true, "auto": quiet}
		}
		return c.record(ctx, sh, happened)
	})
	return texted && err == nil, err
}

// write runs keep on a load and what is written about it, in a transaction.
func (n *Notes) write(
	ctx context.Context, by identity.Actor, id uuid.UUID, written string,
	keep func(ctx context.Context, c change, sh shipments.Shipment, written string) error,
) error {
	written = strings.TrimSpace(written)
	switch {
	case written == "":
		return apperror.Invalid("text", "Write a message.")
	case utf8.RuneCountInString(written) > noteLength:
		return apperror.Invalid("text", "Keep it under 1,000 characters.")
	}
	return n.inTx(ctx, by, func(ctx context.Context, c change) error {
		sh, err := c.loads.Get(ctx, c.tx, c.company.ID, id)
		if err != nil {
			return err
		}
		return keep(ctx, c, sh, written)
	})
}

// quiet says whether a driver's app hasn't been heard from lately, or ever.
func (n *Notes) quiet(ctx context.Context, c change, driverID uuid.UUID) (bool, error) {
	last, err := n.phones.LastSync(ctx, c.tx, driverID)
	if err != nil {
		return false, fmt.Errorf("when a driver's app was last heard from: %w", err)
	}
	return c.now.Sub(last) > notify.QuietAfter, nil
}

// text sends a message about a load to its driver by SMS, if they have a phone
// number.
func (n *Notes) text(ctx context.Context, c change, sh shipments.Shipment, message string) (bool, error) {
	driver, err := n.people.Get(ctx, c.tx, c.company.ID, *sh.DriverID)
	if errors.Is(err, identity.ErrNoUser) || err == nil && driver.Phone == nil {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("the driver a message is for: %w", err)
	}
	n.texts.Queue(ctx, c.tx, notify.Text{
		TenantID: c.company.ID, ShipmentID: sh.ID, Phone: *driver.Phone, Purpose: notify.DriverMessage,
		Body: fmt.Sprintf("%s (%s) re %s: %s",
			c.company.Name, c.by.Name, shipments.ShortRef(sh.TrackingNumber), text.Cut(message, textedLength)),
	})
	return true, nil
}
