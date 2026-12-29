package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/platform/database"
)

// reached is the load's driver, as messages reach them.
type reached struct {
	*played
	phone  *string
	gone   bool
	synced time.Time
	texts  []notify.Text
}

func (r *reached) Get(_ context.Context, _ database.Conn, company, id uuid.UUID) (identity.User, error) {
	if r.gone || company != r.company.ID || id != r.driver.ID {
		return identity.User{}, identity.ErrNoUser
	}
	return identity.User{ID: id, Phone: r.phone}, r.asked("the driver")
}

func (r *reached) LastSync(_ context.Context, _ database.Conn, id uuid.UUID) (time.Time, error) {
	if id != r.driver.ID {
		return now, nil
	}
	return r.synced, r.asked("LastSync")
}

func (r *reached) Queue(_ context.Context, _ *database.Tx, m notify.Text) {
	r.texts = append(r.texts, m)
}

func (r *reached) notes() *Notes {
	return NewNotes(NotesDeps{DB: r.played, Loads: New(r.played), Companies: r.played, People: r, Phones: r, Texts: r, Now: r.clock})
}

func TestAddNote(t *testing.T) {
	r := &reached{played: given(domain.StatusInTransit)}
	if err := r.notes().Add(t.Context(), r.office(), r.load.ID, " Call the bank "); err != nil {
		t.Fatal(err)
	}
	if c := r.happened[0]; c.Type != "note" || c.Note != "Call the bank" || c.VisibleToDriver || c.Public || !r.committed {
		t.Errorf("what is kept: %+v", c)
	}
	for _, note := range []string{" ", strings.Repeat("ሀ", 1001)} {
		if err := r.notes().Add(t.Context(), r.office(), r.load.ID, note); refusal(t, err).Field != "text" {
			t.Errorf("%d bytes: %v", len(note), err)
		}
	}
	if err := r.notes().Add(t.Context(), r.office(), r.load.ID, strings.Repeat("ሀ", 1000)); err != nil {
		t.Errorf("as long as it may be: %v", err)
	}
	if err := r.notes().Add(t.Context(), r.office(), uuid.New(), "Hello"); refusal(t, err).Message != "Shipment not found." {
		t.Errorf("about no load: %v", err)
	}
}

func TestWriteToOffice(t *testing.T) {
	r, wrote := &reached{played: given(domain.StatusInTransit)}, now.Add(-time.Hour)
	if err := r.notes().WriteToOffice(t.Context(), r.theDriver("app"), r.load.ID, "The road is closed", "phone-2", wrote); err != nil {
		t.Fatal(err)
	}
	if c := r.happened[0]; c.Type != "message" || c.Note != "The road is closed" || c.DriverID != r.driver.ID || !c.VisibleToDriver ||
		c.ClientID != "phone-2" || !c.OccurredAt.Equal(wrote) {
		t.Errorf("what is kept: %+v", c)
	}
	r.load.DriverID = new(uuid.New())
	err := r.notes().WriteToOffice(t.Context(), r.theDriver("app"), r.load.ID, "Hello", "phone-3", wrote)
	if refusal(t, err).Code != "reassigned" || len(r.happened) != 1 {
		t.Errorf("about another driver's: %v", err)
	}
}

func TestWriteToDriver(t *testing.T) {
	phone := "0911234567"
	for name, c := range map[string]struct {
		driver     reached
		bySMS      bool
		texted     bool
		byOurSelve bool // without being asked to
	}{
		"their app is on":            {reached{phone: &phone, synced: now.Add(-15 * time.Minute)}, false, false, false},
		"their app is on, and asked": {reached{phone: &phone, synced: now}, true, true, false},
		"their app is quiet":         {reached{phone: &phone, synced: now.Add(-16 * time.Minute)}, false, true, true},
		"they never used it":         {reached{phone: &phone}, false, true, true},
		"they have no number":        {reached{}, true, false, false},
		"they are forgotten":         {reached{gone: true}, true, false, false},
	} {
		r := &c.driver
		r.played = given(domain.StatusInTransit)
		r.company.Name = "Abyssinia"
		texted, err := r.notes().WriteToDriver(t.Context(), r.office(), r.load.ID, strings.Repeat("a", 500), c.bySMS)
		if err != nil || texted != c.texted || len(r.texts) == 1 != c.texted {
			t.Fatalf("%s: by SMS %v, %v", name, texted, err)
		}
		kept := r.happened[0]
		if kept.Type != "message" || len(kept.Note) != 500 || kept.DriverID != r.driver.ID || !kept.VisibleToDriver ||
			c.texted && (kept.Details["sms"] != true || kept.Details["auto"] != c.byOurSelve) || !c.texted && kept.Details != nil {
			t.Errorf("%s: what is kept: %+v", name, kept)
		}
		if !c.texted {
			continue
		}
		body := "Abyssinia (Almaz) re " + shipments.ShortRef(r.load.TrackingNumber) + ": " + strings.Repeat("a", 400)
		if m := r.texts[0]; m.Body != body || m.Phone != phone || m.Purpose != notify.DriverMessage || m.ShipmentID != r.load.ID ||
			m.TenantID != r.company.ID {
			t.Errorf("%s: the text: %+v", name, m)
		}
	}
	r := &reached{played: waiting()}
	if _, err := r.notes().WriteToDriver(t.Context(), r.office(), r.load.ID, "Hello", false); !strings.Contains(refusal(t, err).Message, "No driver") {
		t.Errorf("without a driver: %v", err)
	}
}

// TestLeftUnwritten: when any step fails, the caller is told, and nothing is
// stored.
func TestLeftUnwritten(t *testing.T) {
	phone := "0911234567"
	r := func() *reached { return &reached{played: given(domain.StatusInTransit), phone: &phone} }
	write := func(r *reached) error {
		texted, err := r.notes().WriteToDriver(t.Context(), r.office(), r.load.ID, "Hello", false)
		if texted && err != nil {
			t.Error("it said that a text went, and failed")
		}
		return err
	}
	all := r()
	if err := write(all); err != nil {
		t.Fatal(err)
	}
	leftUndone(t, "write to the driver", all.ran, func(fails map[string]error) (bool, error) {
		r := r()
		r.fails = fails
		err := write(r)
		return r.committed, err
	})
}
