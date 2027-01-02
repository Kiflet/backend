package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/messaging"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
)

const (
	// feedPage is the most entries of a driver's feed that one sync reads; with more, the
	// app syncs again at once.
	feedPage = 500
	// A full download carries the newest messages of the last week, and as many of those
	// to every driver: the PWA keeps 50.
	fullMessages = 50
	fullSince    = 7 * 24 * time.Hour
	// recentRecipients is how many of those who signed before the app suggests.
	recentRecipients = 5
)

// reading is what a driver's phone should hold, read in one snapshot.
type reading struct {
	*Sync
	conn database.Conn
	by   identity.Actor
}

// fill adds to an answer what changed since the cursor, from the driver's feed, or
// everything when the cursor can't be carried on from (docs/architecture.md, section 11,
// "The driver sync").
func (r reading) fill(ctx context.Context, since string, a *Answer) error {
	stands, err := head(ctx, r.conn, r.by.TenantID, r.by.UserID)
	if err != nil {
		return err
	}
	profile, err := r.profile(ctx)
	if err != nil {
		return err
	}
	digest, err := profile.Digest()
	if err != nil {
		return err
	}
	next := domain.Cursor{Driver: r.by.UserID, Profile: digest}
	if c, ok := domain.ParseCursor(since); ok && c.Driver == r.by.UserID && stands.Honours(c.Seq) {
		if digest != c.Profile {
			a.Profile = &profile
		}
		next.Seq, err = r.changes(ctx, c.Seq, a)
	} else {
		a.Full, a.Profile, next.Seq = true, &profile, stands.Seq
		err = r.everything(ctx, since, a)
	}
	a.Cursor = next.String()
	return err
}

// changes adds what the feed says changed after a number: each load once, as it is now,
// those that are no longer the driver's as removed, and the new messages. It says up to
// which number it read.
func (r reading) changes(ctx context.Context, seq int64, a *Answer) (int64, error) {
	items, err := after(ctx, r.conn, r.by.TenantID, r.by.UserID, seq, feedPage)
	if err != nil {
		return 0, err
	}
	a.More = len(items) == feedPage
	news := domain.NewsIn(items, seq)
	if len(news.Loads) > 0 {
		if err := r.addChanged(ctx, news, a); err != nil {
			return 0, err
		}
	}
	if len(news.Notes) > 0 {
		if err := r.addNotes(ctx, news.Notes, time.Time{}, len(news.Notes), a); err != nil {
			return 0, err
		}
	}
	if len(news.Broadcasts) > 0 {
		if err := r.addBroadcasts(ctx, news.Broadcasts, time.Time{}, len(news.Broadcasts), a); err != nil {
			return 0, err
		}
	}
	return news.Through, nil
}

// addChanged adds the loads that the feed names.
func (r reading) addChanged(ctx context.Context, news domain.News, a *Answer) error {
	found, err := r.Loads.ByIDs(ctx, r.conn, r.by.TenantID, news.Loads)
	if err != nil {
		return fmt.Errorf("the loads that changed: %w", err)
	}
	byID := make(map[uuid.UUID]shipments.Shipment, len(found))
	for _, load := range found {
		byID[load.ID] = load
	}
	var theirs []shipments.Shipment
	for _, id := range news.Loads {
		load, ok := byID[id]
		switch {
		case ok && database.OrZero(load.DriverID) == r.by.UserID:
			theirs = append(theirs, load)
		case !ok:
			// Deleted since: gone from every phone.
			a.Removed = append(a.Removed, domain.Removed{Load: id, Reason: domain.Unassigned})
		default:
			why := news.Reasons[id]
			if why == "" {
				// Taken away after this page's entries.
				why = domain.RemovalReason(load.Status, load.DriverID != nil)
			}
			a.Removed = append(a.Removed, domain.Removed{Load: id, Reason: why})
		}
	}
	return r.addLoads(ctx, theirs, a)
}

// everything adds all that the driver should hold. For a PWA loaded before the feed, whose
// cursor is a time, it adds the loads taken from the driver since then too.
func (r reading) everything(ctx context.Context, since string, a *Answer) error {
	theirs, err := r.Loads.ForDriverSync(ctx, r.conn, shipments.SyncQuery{
		DriverID: &r.by.UserID, TenantID: r.by.TenantID,
	})
	if err != nil {
		return fmt.Errorf("a driver's loads: %w", err)
	}
	if err := r.addLoads(ctx, theirs, a); err != nil {
		return err
	}
	if last, err := time.Parse(time.RFC3339Nano, since); err == nil {
		if a.TakenSince, err = r.Loads.UnassignedFromDriverSince(ctx, r.conn, shipments.UnassignedQuery{
			TenantID: r.by.TenantID, DriverID: &r.by.UserID, Since: last,
		}); err != nil {
			return fmt.Errorf("the loads taken from a driver: %w", err)
		}
	}
	week := a.At.Add(-fullSince)
	if err := r.addNotes(ctx, nil, week, fullMessages, a); err != nil {
		return err
	}
	return r.addBroadcasts(ctx, nil, week, fullMessages, a)
}

// addLoads adds loads as the app holds them, with their vehicles' plates and who signed
// for each receiver before.
func (r reading) addLoads(ctx context.Context, theirs []shipments.Shipment, a *Answer) error {
	if len(theirs) == 0 {
		return nil
	}
	var phones []string
	var vehicles []uuid.UUID
	for _, load := range theirs {
		_, phone := shipments.Receiver(load)
		phones = append(phones, phone)
		if load.VehicleID != nil {
			vehicles = append(vehicles, *load.VehicleID)
		}
	}
	plates, err := r.Fleet.Plates(ctx, r.conn, r.by.TenantID, vehicles)
	if err != nil {
		return fmt.Errorf("the plates of a driver's loads: %w", err)
	}
	signed, err := r.Proofs.Recipients(ctx, r.conn, r.by.TenantID, phones, recentRecipients)
	if err != nil {
		return fmt.Errorf("who signed before: %w", err)
	}
	for i, load := range theirs {
		a.Loads = append(a.Loads, domain.Load{
			Shipment: load, Plate: plates[database.OrZero(load.VehicleID)], SignedBefore: signed[phones[i]],
		})
	}
	return nil
}

// addNotes adds what the office wrote to the driver: the notes of the IDs given, or with
// none given (nil) the newest since a time, at most so many.
func (r reading) addNotes(ctx context.Context, ids []uuid.UUID, since time.Time, most int, a *Answer) error {
	written, err := r.Loads.DriverMessages(ctx, r.conn, shipments.DriverMessagesQuery{
		TenantID: r.by.TenantID, DriverID: &r.by.UserID, Ids: ids, Since: since, MaxMessages: int32(most),
	})
	if err != nil {
		return fmt.Errorf("what the office wrote to a driver: %w", err)
	}
	for _, m := range written {
		a.Messages = append(a.Messages, domain.MessageOf(m))
	}
	return nil
}

// addBroadcasts adds the messages to every driver on the road, as addNotes does the
// notes. They belong to no load.
func (r reading) addBroadcasts(ctx context.Context, ids []uuid.UUID, since time.Time, most int, a *Answer) error {
	written, err := r.Broadcasts.ForDriver(ctx, r.conn, messaging.DriverQuery{
		TenantID: r.by.TenantID, DriverID: r.by.UserID, IDs: ids, Since: since, Max: int32(most),
	})
	if err != nil {
		return fmt.Errorf("the messages to every driver: %w", err)
	}
	for _, m := range written {
		a.Messages = append(a.Messages, domain.Message{ID: m.ID, Text: m.Body, From: m.Sender, At: m.At})
	}
	return nil
}

// profile is who the app is signed in as.
func (r reading) profile(ctx context.Context) (domain.Profile, error) {
	who, err := r.People.Get(ctx, r.conn, r.by.TenantID, r.by.UserID)
	if err != nil {
		return domain.Profile{}, fmt.Errorf("the driver: %w", err)
	}
	company, err := r.Companies.Get(ctx, r.conn, r.by.TenantID)
	if err != nil {
		return domain.Profile{}, fmt.Errorf("the driver's company: %w", err)
	}
	p := domain.Profile{
		ID: who.ID.String(), Name: who.FullName, Phone: database.OrZero(who.Phone), Company: company.Name,
		MustChangePIN: who.PasswordResetRequired, SMSNumber: r.SMSNumber, OfficePhone: company.ContactPhone,
		Settings: domain.Settings{
			Language: database.OrZero(who.Language), BatterySaver: who.AppBatterySaver, Vibrate: who.AppVibrate,
		},
	}
	if who.VehicleID == nil {
		return p, nil
	}
	v, err := r.Fleet.Vehicle(ctx, r.conn, r.by.TenantID, *who.VehicleID)
	if err != nil && !errors.Is(err, fleet.ErrNoVehicle) {
		return domain.Profile{}, fmt.Errorf("the driver's vehicle: %w", err)
	}
	p.Vehicle = v.Plate
	return p, nil
}
