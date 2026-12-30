package domain

import (
	"maps"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
)

func id(b byte) uuid.UUID { return uuid.UUID{b} }

var company, load, abebe, selam, office, event = id(9), id(1), id(2), id(3), id(4), id(5)

func TestEntriesOf(t *testing.T) {
	entry := func(driver uuid.UUID, kind Kind, ref uuid.UUID, op Op, reason string) Entry {
		return Entry{TenantID: company, DriverID: driver, Kind: kind, Ref: ref, Op: op, Reason: reason}
	}
	has := func(driver uuid.UUID) Entry { return entry(driver, KindShipment, load, OpUpsert, "") }
	loses := func(driver uuid.UUID, why string) Entry { return entry(driver, KindShipment, load, OpRemove, why) }
	told := entry(abebe, KindMessage, event, OpUpsert, "")
	for name, c := range map[string]struct {
		status string
		driver *uuid.UUID
		actor  uuid.UUID
		change shipments.Change
		want   []Entry
	}{
		"given to another: they get it, and the first lets go": {
			"assigned", &selam, office, shipments.Change{Type: "assigned", DriverID: selam, PreviousDriverID: abebe},
			[]Entry{has(selam), loses(abebe, Reassigned)},
		},
		"taken off its driver": {
			"pending", nil, office, shipments.Change{Type: "unassigned", PreviousDriverID: abebe},
			[]Entry{loses(abebe, Unassigned)},
		},
		"cancelled and taken off its driver": {
			"cancelled", nil, office, shipments.Change{Type: "unassigned", PreviousDriverID: abebe},
			[]Entry{loses(abebe, Cancelled)},
		},
		"cancelled, still the driver's: the load, and the office's word": {
			"cancelled", &abebe, office, shipments.Change{Type: "status_changed", DriverID: abebe, VisibleToDriver: true},
			[]Entry{has(abebe), told},
		},
		"a note to the driver leaves the load as it was": {
			"in_transit", &abebe, office, shipments.Change{Type: "note", DriverID: abebe, VisibleToDriver: true},
			[]Entry{told},
		},
		"the driver's own move comes back as the load, not as a message": {
			"in_transit", &abebe, abebe, shipments.Change{Type: "status_changed", DriverID: abebe, VisibleToDriver: true},
			[]Entry{has(abebe)},
		},
		"given again to the same driver": {
			"assigned", &abebe, office, shipments.Change{Type: "assigned", PreviousDriverID: abebe}, []Entry{has(abebe)},
		},
		"a load that no one drives": {"pending", nil, office, shipments.Change{Type: "edited"}, nil},
	} {
		got := EntriesOf(shipments.Changed{
			EventID: event, Actor: identity.Actor{UserID: c.actor}, Change: c.change,
			Shipment: shipments.Shipment{ID: load, TenantID: company, Status: c.status, DriverID: c.driver},
		})
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}

// Of what one transaction does to a load, the driver hears the last; drivers are in the
// order of their IDs, whatever the order of the changes.
func TestByDriver(t *testing.T) {
	first := Entry{DriverID: selam, Kind: KindShipment, Ref: load, Op: OpUpsert}
	last := Entry{DriverID: selam, Kind: KindShipment, Ref: load, Op: OpRemove, Reason: Cancelled}
	note := Entry{DriverID: selam, Kind: KindMessage, Ref: load, Op: OpUpsert}
	other := Entry{DriverID: abebe, Kind: KindShipment, Ref: load, Op: OpUpsert}
	got := ByDriver([]Entry{first, note, {Ref: load}, last, other})
	if len(got) != 2 || !slices.Equal(got[0], []Entry{other}) || !slices.Equal(got[1], []Entry{note, last}) {
		t.Errorf("%+v", got)
	}
}

func TestHonours(t *testing.T) {
	h := Head{Seq: 10, PrunedThrough: 4}
	for seq, want := range map[int64]bool{3: false, 4: true, 10: true, 11: false} {
		if h.Honours(seq) != want {
			t.Errorf("a cursor at %d: %v", seq, !want)
		}
	}
}

func TestNewsIn(t *testing.T) {
	got := NewsIn([]Item{
		{Seq: 5, Kind: KindShipment, Ref: id(1), Op: OpRemove, Reason: Reassigned},
		{Seq: 6, Kind: KindMessage, Ref: id(2)},
		{Seq: 7, Kind: KindShipment, Ref: id(3)},
		{Seq: 8, Kind: KindBroadcast, Ref: id(4)},
		{Seq: 9, Kind: KindShipment, Ref: id(1), Op: OpRemove, Reason: Cancelled},
		{Seq: 11, Kind: "something newer", Ref: id(5)},
	}, 4)
	if !slices.Equal(got.Loads, []uuid.UUID{id(1), id(3)}) || !slices.Equal(got.Notes, []uuid.UUID{id(2)}) ||
		!slices.Equal(got.Broadcasts, []uuid.UUID{id(4)}) || got.Through != 11 ||
		!maps.Equal(got.Reasons, map[uuid.UUID]string{id(1): Cancelled, id(3): ""}) {
		t.Errorf("%+v", got)
	}
	if none := NewsIn(nil, 4); none.Through != 4 || none.Loads != nil {
		t.Errorf("with nothing new: %+v", none)
	}
}
