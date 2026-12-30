package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/shipments/domain"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/versions"
)

func (p *played) moves() *Moves {
	return NewMoves(MovesDeps{DB: p, Loads: New(p), Companies: p, Now: p.clock, Zone: zone})
}

// theDriver is the load's driver, with their app or by SMS.
func (p *played) theDriver(source string) identity.Actor {
	return identity.Actor{UserID: p.driver.ID, TenantID: p.company.ID, Name: "Abebe", Role: "driver", Source: source}
}

// since is a load that got its status two hours ago.
func since(status string) *played {
	p := given(status)
	p.load.StatusChangedAt = new(now.Add(-2 * time.Hour))
	return p
}

// phoned is a move that the driver's app sends, made so long ago.
func phoned(status string, ago time.Duration) shipments.StatusChange {
	return shipments.StatusChange{Status: status, At: now.Add(-ago), ClientID: "phone-1"}
}

func TestDepart(t *testing.T) {
	p := since(domain.StatusAssigned)
	p.hours = slices.Repeat([]float64{5}, 20)
	made := now.Add(-time.Hour)
	asked := phoned(domain.StatusInTransit, time.Hour)
	asked.Lat, asked.Lng, asked.Note = new(8.9), new(38.7), " On my way "
	sh, err := p.moves().Change(t.Context(), p.theDriver(identity.SourceApp), p.load.ID, versions.Expected{3}, asked)
	if err != nil || sh.Status != domain.StatusInTransit || !sh.StatusChangedAt.Equal(made) || *sh.StatusNote != "On my way" ||
		sh.StatusReason != nil {
		t.Fatalf("the load: %+v, %v", sh, err)
	}
	if due := made.Add(5 * time.Hour); !sh.EstimatedDelivery.Equal(due) || !p.load.EstimatedDelivery.Equal(due) {
		t.Errorf("due %v, stored as %v, want %v", sh.EstimatedDelivery, p.load.EstimatedDelivery, due)
	}
	if sh.Version != p.load.Version {
		t.Errorf("answered version %d, stored as %d", sh.Version, p.load.Version)
	}
	c := p.happened[0]
	if len(p.happened) != 1 || c.Type != "status_changed" || c.From != domain.StatusAssigned || c.To != domain.StatusInTransit ||
		!c.FirstDeparture || !c.Public || c.DriverID != p.driver.ID || c.By != domain.ActorDriver || c.ClientID != "phone-1" ||
		!c.OccurredAt.Equal(made) || *c.Lat != 8.9 || c.Company.ID != p.company.ID {
		t.Errorf("what happened: %+v", p.happened)
	}

	for name, change := range map[string]func(*played){
		"it left before":          func(p *played) { p.load.PickedUpAt = &made },
		"the office said when":    func(p *played) { p.load.EtaManual = true },
		"where it goes isn't set": func(p *played) { p.load.DestinationLat = nil },
	} {
		p := since(domain.StatusAssigned)
		was := *p.load.EstimatedDelivery
		change(p)
		sh, err := p.moves().Change(t.Context(), p.office(), p.load.ID, nil, shipments.StatusChange{Status: domain.StatusInTransit})
		if err != nil || !sh.EstimatedDelivery.Equal(was) || p.happened[0].By != domain.ActorDispatcher {
			t.Errorf("%s: due %v, %v", name, sh.EstimatedDelivery, err)
		}
	}
}

// TestChange: what comes of a move, by the load's status and who makes it.
func TestChange(t *testing.T) {
	late := 3 * time.Hour // from before the load's status
	for name, c := range map[string]struct {
		from  string
		by    string // where the driver says so; empty is the office
		asked shipments.StatusChange
		says  string // of a refusal
		code  string
		is    error
		wrote string // in the history
	}{
		"the driver arrives":         {"in_transit", "app", phoned("arrived", 0), "", "", nil, "status_changed"},
		"the driver is late":         {"in_transit", "app", shipments.StatusChange{Status: "delayed", Reason: "weather"}, "", "", nil, "status_changed"},
		"without saying why":         {"in_transit", "app", phoned("delayed", 0), "Choose a reason.", "", nil, ""},
		"without a proof":            {"arrived", "app", phoned("delivered", 0), "Record proof of delivery", "", nil, ""},
		"by text, without either":    {"in_transit", "sms", shipments.StatusChange{Status: "delayed"}, "", "", nil, "status_changed"},
		"delivered, by text":         {"arrived", "sms", shipments.StatusChange{Status: "delivered"}, "", "", nil, "status_changed"},
		"delivered, by the office":   {"arrived", "", shipments.StatusChange{Status: "delivered"}, "", "", nil, "status_changed"},
		"never left":                 {"pending", "", shipments.StatusChange{Status: "delivered"}, "Cannot change a shipment from Pending to Delivered.", "", nil, ""},
		"no status of ours":          {"in_transit", "app", phoned("flying", 0), "Choose a valid status.", "", nil, ""},
		"the office cancelled it":    {"cancelled", "app", phoned("arrived", 0), "The office cancelled", "cancelled", nil, ""},
		"as it is already":           {"arrived", "app", phoned("arrived", 0), "", "", shipments.ErrSameStatus, ""},
		"late, as it is already":     {"arrived", "app", phoned("arrived", late), "", "", shipments.ErrSameStatus, ""},
		"changed since":              {"arrived", "app", phoned("delayed", late), "", "", shipments.ErrOvertaken, "conflict"},
		"cancelled since":            {"cancelled", "app", phoned("arrived", late), "", "", shipments.ErrOvertaken, "conflict"},
		"changed since, by the text": {"arrived", "sms", phoned("delivered", late), "", "", shipments.ErrOvertaken, "conflict"},
	} {
		p := since(c.from)
		by := p.office()
		if c.by != "" {
			by = p.theDriver(c.by)
		}
		sh, err := p.moves().Change(t.Context(), by, p.load.ID, nil, c.asked)
		switch {
		case c.says != "":
			if refused := refusal(t, err); !strings.Contains(refused.Message, c.says) || refused.Code != c.code {
				t.Errorf("%s: refused %+v", name, refused)
			}
		case !errors.Is(err, c.is):
			t.Errorf("%s: %v, want %v", name, err, c.is)
		}
		if got := strings.Join(p.types(), " "); got != c.wrote || p.committed != (c.wrote != "") {
			t.Errorf("%s: wrote %q, stored %v", name, got, p.committed)
		}
		moved := c.wrote == "status_changed"
		if as := sh.Status == c.asked.Status; as != (moved || errors.Is(c.is, shipments.ErrSameStatus)) ||
			!moved && p.load.Version != 3 {
			t.Errorf("%s: the load is %s, at version %d", name, sh.Status, p.load.Version)
		}
	}
}

// TestFastClock: a phone whose clock is ahead moves its load now, and not later.
func TestFastClock(t *testing.T) {
	p := since(domain.StatusInTransit)
	sh, err := p.moves().Change(t.Context(), p.theDriver(identity.SourceApp), p.load.ID, nil, phoned("arrived", -time.Hour))
	if err != nil || !sh.StatusChangedAt.Equal(now) || !p.happened[0].OccurredAt.Equal(now) {
		t.Errorf("arrived %v, %v", sh.StatusChangedAt, err)
	}
}

func TestNotTheirs(t *testing.T) {
	for want, change := range map[string]func(*played){
		"reassigned": func(p *played) { p.load.DriverID = new(uuid.New()) },
		"not_found":  func(p *played) { p.load.DriverID = nil },
	} {
		p := since(domain.StatusInTransit)
		change(p)
		_, err := p.moves().Change(t.Context(), p.theDriver(identity.SourceApp), p.load.ID, nil, phoned("arrived", 0))
		if refused := refusal(t, err); refused.Code != want || refused.Kind != apperror.KindForbidden {
			t.Errorf("%s: %+v", want, refused)
		}
	}
}

// TestSentAgain: a move whose answer the phone never received gets it again.
func TestSentAgain(t *testing.T) {
	for _, refused := range []bool{false, true} {
		p := since(domain.StatusArrived)
		p.sent, p.refused = true, refused
		sh, err := p.moves().Change(t.Context(), p.theDriver(identity.SourceApp), p.load.ID, nil, phoned("delayed", 0))
		if errors.Is(err, shipments.ErrOvertaken) != refused || !refused && err != nil || sh.ID != p.load.ID || len(p.happened) != 0 {
			t.Errorf("refused %v: %v, %v", refused, err, p.types())
		}
	}
}

func TestConflict(t *testing.T) {
	p := since(domain.StatusCancelled)
	asked := phoned(domain.StatusDelayed, 3*time.Hour)
	asked.Reason, asked.Note = "accident", "A tyre"
	if _, err := p.moves().Change(t.Context(), p.theDriver(identity.SourceApp), p.load.ID, nil, asked); !errors.Is(err, shipments.ErrOvertaken) {
		t.Fatal(err)
	}
	const says = "Delayed update from 29 Dec 22:30 was not applied: the shipment had already changed to Cancelled."
	if c := p.happened[0]; c.Note != says || c.Reason != "" || c.Public || c.Details != nil || c.From != domain.StatusCancelled ||
		c.To != domain.StatusDelayed || c.ClientID != "phone-1" || !c.OccurredAt.Equal(asked.At) {
		t.Errorf("what is kept: %+v", c)
	}
}

// TestAgain: a second report of a delay is news when it says something new.
func TestAgain(t *testing.T) {
	for name, c := range map[string]struct {
		asked shipments.StatusChange
		by    string
		sent  bool
		is    error
		says  string
		now   [2]string // the reason and the note
	}{
		"another cause":       {shipments.StatusChange{Reason: "traffic"}, "app", false, nil, "", [2]string{"traffic", ""}},
		"another note":        {shipments.StatusChange{Reason: "weather", Note: "Snow"}, "", false, nil, "", [2]string{"weather", "Snow"}},
		"the same":            {shipments.StatusChange{Reason: "weather", Note: "Rain"}, "app", false, shipments.ErrSameStatus, "", [2]string{"weather", "Rain"}},
		"the same, in short":  {shipments.StatusChange{Reason: "weather"}, "app", false, shipments.ErrSameStatus, "", [2]string{"weather", "Rain"}},
		"from before":         {shipments.StatusChange{Reason: "traffic", At: now.Add(-3 * time.Hour)}, "app", false, shipments.ErrSameStatus, "", [2]string{"weather", "Rain"}},
		"heard already":       {shipments.StatusChange{Reason: "traffic"}, "app", true, shipments.ErrSameStatus, "", [2]string{"weather", "Rain"}},
		"by text":             {shipments.StatusChange{Note: "Police"}, "sms", false, nil, "", [2]string{"other", "Police"}},
		"without a cause":     {shipments.StatusChange{Note: "Snow"}, "app", false, nil, "Choose a reason from the list.", [2]string{"weather", "Rain"}},
		"one that isn't ours": {shipments.StatusChange{Reason: "bored"}, "app", false, nil, "Choose a reason from the list.", [2]string{"weather", "Rain"}},
	} {
		p := since(domain.StatusDelayed)
		p.load.StatusReason, p.load.StatusNote, p.sent = new("weather"), new("Rain"), c.sent
		by := p.office()
		if c.by != "" {
			by = p.theDriver(c.by)
		}
		c.asked.Status = domain.StatusDelayed
		sh, err := p.moves().Change(t.Context(), by, p.load.ID, nil, c.asked)
		if c.says != "" {
			if refused := refusal(t, err); refused.Message != c.says {
				t.Errorf("%s: refused %+v", name, refused)
			}
		} else if !errors.Is(err, c.is) {
			t.Errorf("%s: %v, want %v", name, err, c.is)
		}
		if got := [2]string{database.OrZero(sh.StatusReason), database.OrZero(sh.StatusNote)}; got != c.now {
			t.Errorf("%s: the load is late for %q, want %q", name, got, c.now)
		}
		if news := c.is == nil && c.says == ""; news != (len(p.happened) == 1) ||
			news && (p.happened[0].Type != "status_updated" || !p.happened[0].Public || p.happened[0].DriverID != p.driver.ID) {
			t.Errorf("%s: wrote %+v", name, p.happened)
		}
	}
}

// TestAfterTexts: the moves that a phone kept while its driver texted them.
func TestAfterTexts(t *testing.T) {
	const overtaken = "Delayed update from 29 Dec 22:30 was not applied: the driver had since reported Arrived by SMS. Rain"
	ago := func(d time.Duration) *time.Time { return new(now.Add(-d)) }
	// The load got its status by a text two hours ago, and the phone made the move
	// three hours ago.
	delay := shipments.StatusChange{Status: "delayed", Reason: "weather", Note: "Rain", At: *ago(3 * time.Hour)}
	for name, c := range map[string]struct {
		status string
		reason string     // the load's
		told   *time.Time // when they texted the move; nil if they didn't
		left   *time.Time // when the load did
		asked  shipments.StatusChange

		conflict string
		news     bool // rather than only a time
		changed  bool // the load's status is dated by the phone
		due      bool // the arrival is worked out again
		becomes  string
	}{
		"the last move": {
			status: "arrived", told: ago(2 * time.Hour), left: ago(4 * time.Hour), asked: phoned("arrived", 3*time.Hour), changed: true,
		},
		"the departure": {
			status: "arrived", told: ago(150 * time.Minute), left: ago(150 * time.Minute), asked: phoned("in_transit", 3*time.Hour), due: true,
		},
		"back on the road": {
			status: "arrived", told: ago(150 * time.Minute), left: ago(4 * time.Hour), asked: phoned("in_transit", 3*time.Hour),
		},
		"one they didn't text": {status: "arrived", left: ago(4 * time.Hour), asked: delay, conflict: overtaken},
		"why they are late": {
			status: "delayed", reason: "other", told: ago(2 * time.Hour), left: ago(4 * time.Hour), asked: delay,
			news: true, changed: true, becomes: "weather",
		},
		"why, once the load has another cause": {
			status: "delayed", reason: "traffic", told: ago(2 * time.Hour), left: ago(4 * time.Hour), asked: delay,
			changed: true, becomes: "traffic",
		},
		"why they were late the time before": {
			status: "delayed", reason: "other", told: ago(150 * time.Minute), left: ago(4 * time.Hour), asked: delay, becomes: "other",
		},
	} {
		p := since(c.status)
		p.texted, p.load.PickedUpAt, p.load.StatusReason = true, c.left, database.OrNull(c.reason)
		if c.told != nil {
			p.told = &store.ShipmentEvent{ID: uuid.New(), OccurredAt: *c.told}
			if c.asked.Status == domain.StatusDelayed {
				p.told.Reason = new("other")
			}
		}
		was := *p.load.EstimatedDelivery
		sh, err := p.moves().Change(t.Context(), p.theDriver(identity.SourceApp), p.load.ID, nil, c.asked)
		if err != nil || !p.committed || len(p.happened) != 1 {
			t.Fatalf("%s: %v, wrote %+v", name, err, p.happened)
		}
		happened := p.happened[0]
		if c.conflict != "" {
			if happened.Type != "conflict" || happened.Note != c.conflict || happened.Details["overtaken"] != true || p.load.Version != 3 {
				t.Errorf("%s: %+v", name, happened)
			}
			continue
		}
		if happened.Type != "status_updated" || happened.Dated == c.news || !happened.OccurredAt.Equal(c.asked.At) ||
			happened.From != c.asked.Status || happened.Details["dates"] != p.told.ID.String() || happened.DriverID != p.driver.ID {
			t.Errorf("%s: %+v", name, happened)
		}
		if gave := p.gave["SetShipmentMoveTime"]; slices.Contains(gave, any(true)) != c.changed || *gave[1].(*time.Time) != c.asked.At {
			t.Errorf("%s: dated with %v", name, gave)
		}
		if got := database.OrZero(sh.StatusReason); got != c.becomes || sh.Status != c.status {
			t.Errorf("%s: %s for %q, want %q", name, sh.Status, got, c.becomes)
		}
		if c.due == sh.EstimatedDelivery.Equal(was) {
			t.Errorf("%s: expected %v, was %v", name, sh.EstimatedDelivery, was)
		}
	}
}

func TestDeliver(t *testing.T) {
	made := now.Add(-3 * time.Hour) // from before the load's status
	for name, c := range map[string]struct {
		from     string
		delivery shipments.Delivery
		by       domain.Actor
		at       time.Time
	}{
		"by the driver":    {domain.StatusInTransit, shipments.Delivery{ReceivedBy: "Hana", At: made, Lat: new(8.5), Lng: new(39.2)}, domain.ActorPOD, made},
		"once accepted":    {domain.StatusCancelled, shipments.Delivery{ReceivedBy: "Hana", At: made, Reviewed: true, Note: "Accepted"}, domain.ActorReview, now},
		"with a link made": {domain.StatusArrived, shipments.Delivery{ReceivedBy: "Hana", At: made}, domain.ActorPOD, made},
	} {
		p := since(c.from)
		if name == "with a link made" {
			p.load.ConfirmToken = new("made")
		}
		var sh shipments.Shipment
		err := p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) (err error) {
			sh, err = p.moves().Deliver(ctx, tx, p.office(), p.load, c.delivery)
			return err
		})
		if err != nil || sh.Status != domain.StatusDelivered || !sh.StatusChangedAt.Equal(c.at) || sh.ConfirmToken == nil {
			t.Fatalf("%s: %+v, %v", name, sh, err)
		}
		if made := name == "with a link made"; made != (*sh.ConfirmToken == "made") || !made && len(*sh.ConfirmToken) != 24 {
			t.Errorf("%s: the link %q", name, *sh.ConfirmToken)
		}
		proved := slices.ContainsFunc(p.gave["SetShipmentStatus"], func(v any) bool {
			at, ok := v.(*time.Time)
			return ok && at != nil && at.Equal(made)
		})
		if !proved { // as when it changed, or beside that
			t.Errorf("%s: stored without when it was delivered: %v", name, p.gave["SetShipmentStatus"])
		}
		if h := p.happened[0]; h.Recipient != "Hana" || h.By != c.by || h.Note != c.delivery.Note || h.Lat != c.delivery.Lat ||
			!h.OccurredAt.Equal(c.at) || h.From != c.from {
			t.Errorf("%s: what happened: %+v", name, h)
		}
	}

	for from, want := range map[string]error{domain.StatusDelivered: shipments.ErrSameStatus, domain.StatusPending: nil} {
		p := since(from)
		err := p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) error {
			_, err := p.moves().Deliver(ctx, tx, p.office(), p.load, shipments.Delivery{ReceivedBy: "Hana", At: made})
			return err
		})
		if want != nil && !errors.Is(err, want) || want == nil && refusal(t, err).Kind != apperror.KindConflict || len(p.happened) != 0 {
			t.Errorf("one that is %s: %v", from, err)
		}
	}
}

func TestCancel(t *testing.T) {
	p := given(domain.StatusInTransit)
	sh, err := p.moves().Cancel(t.Context(), p.office(), p.load.ID, versions.Expected{3}, " returned_to_origin ", " Refused ")
	if err != nil || sh.Status != domain.StatusCancelled || *sh.StatusReason != "returned_to_origin" || *sh.StatusNote != "Refused" {
		t.Fatalf("the load: %+v, %v", sh, err)
	}
	if c := p.happened[0]; c.Type != "status_changed" || c.DriverID != p.driver.ID || !c.VisibleToDriver || !c.Public ||
		c.Reason != "returned_to_origin" || c.FirstDeparture {
		t.Errorf("what happened: %+v", c)
	}
	p = waiting()
	if _, err := p.moves().Cancel(t.Context(), p.office(), p.load.ID, nil, "duplicate", ""); err != nil || p.happened[0].VisibleToDriver {
		t.Errorf("one without a driver: %v, %+v", err, p.happened)
	}
	for reason, version := range map[string]int32{"bored": 3, "returned_to_origin": 3, "duplicate": 9} {
		p := waiting()
		_, err := p.moves().Cancel(t.Context(), p.office(), p.load.ID, versions.Expected{version}, reason, "")
		if refusal(t, err) == nil || len(p.happened) != 0 || p.committed {
			t.Errorf("for %s: %v, wrote %v", reason, err, p.types())
		}
	}
}
