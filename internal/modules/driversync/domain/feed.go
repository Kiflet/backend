// Package domain is the driversync module's rules, without a database or a clock: what a
// driver's phone must hear of, where its copy stands, what its clock's times mean, and
// what becomes of an item that can't be kept.
package domain

import (
	"bytes"
	"slices"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/shipments"
)

// Kind is what an entry of a driver's feed is about.
type Kind string

// The kinds.
const (
	KindShipment  Kind = "shipment"  // a load: Ref is the shipment
	KindMessage   Kind = "message"   // a note from the office: Ref is its shipment_events row
	KindBroadcast Kind = "broadcast" // a message to every driver: Ref is the broadcast
)

// Op is what happened to it.
type Op string

// What can happen.
const (
	OpUpsert Op = "upsert" // new or changed: the phone takes it as it is now
	OpRemove Op = "remove" // a load taken from the driver: the phone lets go of it
)

// Why a load was taken from a driver.
const (
	Reassigned = "reassigned" // it is another driver's now
	Unassigned = "unassigned" // it is no one's
	Cancelled  = "cancelled"  // the office cancelled it
)

// Removals lists them.
var Removals = []string{Reassigned, Unassigned, Cancelled}

// RemovalReason is why a load in a status, with another driver or none, is no longer a
// driver's.
func RemovalReason(status string, hasDriver bool) string {
	switch {
	case status == shipments.StatusCancelled:
		return Cancelled
	case hasDriver:
		return Reassigned
	default:
		return Unassigned
	}
}

// Entry is a change for a driver's phone.
type Entry struct {
	TenantID uuid.UUID
	DriverID uuid.UUID
	Kind     Kind
	Ref      uuid.UUID
	Op       Op
	// Reason is why a load was taken away; empty for anything else.
	Reason string
}

// EntriesOf are the entries that a change to a load means: the load for its driver, a
// removal for the driver it was taken from, and the office's note for the driver it was
// addressed to.
func EntriesOf(m shipments.Changed) []Entry {
	load, change := m.Shipment, m.Change
	driver := idOf(load.DriverID)
	var out []Entry
	// A note leaves the load as it was.
	if driver != uuid.Nil && change.Type != "note" && change.Type != "message" {
		out = append(out, Entry{TenantID: load.TenantID, DriverID: driver, Kind: KindShipment, Ref: load.ID, Op: OpUpsert})
	}
	if had := change.PreviousDriverID; had != uuid.Nil && had != driver {
		out = append(out, Entry{
			TenantID: load.TenantID, DriverID: had, Kind: KindShipment, Ref: load.ID,
			Op: OpRemove, Reason: RemovalReason(load.Status, driver != uuid.Nil),
		})
	}
	// What the office addressed to the driver; never the driver's own.
	if change.VisibleToDriver && change.DriverID != uuid.Nil && m.EventID != uuid.Nil && m.Actor.UserID != change.DriverID {
		out = append(out, Entry{
			TenantID: load.TenantID, DriverID: change.DriverID, Kind: KindMessage, Ref: m.EventID, Op: OpUpsert,
		})
	}
	return out
}

// ByDriver are entries a driver at a time, in the order of the drivers' IDs: every
// transaction takes the locks on their feeds in that order. Of several entries for one
// record of one driver, the last says it all.
func ByDriver(entries []Entry) [][]Entry {
	type record struct {
		driver uuid.UUID
		kind   Kind
		ref    uuid.UUID
	}
	last := map[record]int{}
	for i, e := range entries {
		last[record{e.DriverID, e.Kind, e.Ref}] = i
	}
	its := map[uuid.UUID][]Entry{}
	for i, e := range entries {
		if e.DriverID != uuid.Nil && last[record{e.DriverID, e.Kind, e.Ref}] == i {
			its[e.DriverID] = append(its[e.DriverID], e)
		}
	}
	out := make([][]Entry, 0, len(its))
	for _, of := range its {
		out = append(out, of)
	}
	slices.SortFunc(out, func(a, b []Entry) int { return bytes.Compare(a[0].DriverID[:], b[0].DriverID[:]) })
	return out
}

// Head is where a driver's feed stands: the last number given, and the last that the
// retention job deleted.
type Head struct {
	Seq           int64
	PrunedThrough int64
}

// Honours says whether a cursor at seq can be carried on from: it is no later than the
// head, and nothing after it has been deleted.
func (h Head) Honours(seq int64) bool { return seq <= h.Seq && seq >= h.PrunedThrough }

// Item is an entry as a sync reads it: Seq is its number in the driver's sequence.
type Item struct {
	Seq    int64
	Kind   Kind
	Ref    uuid.UUID
	Op     Op
	Reason string
}

// News is what some of a driver's entries say changed, each record once, in the order
// that they were first named.
type News struct {
	Loads, Notes, Broadcasts []uuid.UUID
	// Reasons are why loads were taken from the driver, as the last entry says.
	Reasons map[uuid.UUID]string
	// Through is the number of the last entry.
	Through int64
}

// NewsIn is what the entries after a number say, in their order.
func NewsIn(items []Item, after int64) News {
	n := News{Reasons: map[uuid.UUID]string{}, Through: after}
	add := func(to []uuid.UUID, ref uuid.UUID) []uuid.UUID {
		if slices.Contains(to, ref) {
			return to
		}
		return append(to, ref)
	}
	for _, it := range items {
		switch it.Kind {
		case KindShipment:
			n.Loads = add(n.Loads, it.Ref)
			n.Reasons[it.Ref] = it.Reason
		case KindMessage:
			n.Notes = add(n.Notes, it.Ref)
		case KindBroadcast:
			n.Broadcasts = add(n.Broadcasts, it.Ref)
		}
		n.Through = it.Seq
	}
	return n
}

// idOf is the ID that p points to, or none.
func idOf(p *uuid.UUID) uuid.UUID {
	if p == nil {
		return uuid.Nil
	}
	return *p
}
