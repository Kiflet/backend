package app

import (
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/modules/shipments"
)

// toReview is a load that the office gave to another driver, with a proof that its
// first one, Abebe, recorded.
func toReview() (p *played, office identity.Actor, abebe, proof uuid.UUID) {
	p, first := onTheWay()
	p.load.DriverID = new(uuid.New())
	p.finds["GetHeldProof"] = []any{store.GetHeldProofRow{
		DriverID: first.UserID, RecipientName: "Hana Girma", RecordedAt: now.Add(-3 * time.Hour), DriverName: "Abebe",
	}}
	office = identity.Actor{TenantID: first.TenantID, UserID: uuid.New(), Name: "Almaz", Role: "dispatcher"}
	return p, office, first.UserID, uuid.New()
}

func (p *played) kinds() []string {
	var kinds []string
	for _, h := range p.happened {
		kinds = append(kinds, h.Type)
	}
	return kinds
}

func TestAccept(t *testing.T) {
	p, office, abebe, id := toReview()
	another := *p.load.DriverID
	sh, err := p.proofs().Accept(t.Context(), office, p.load.ID, id)
	if err != nil || !p.committed || sh.Status != shipments.StatusDelivered || *sh.DriverID != abebe {
		t.Fatalf("committed %v, %s by %v, %v", p.committed, sh.Status, sh.DriverID, err)
	}
	if asked := p.gave["GetHeldProof"][0]; !slices.Equal(asked, []any{id, p.load.ID, office.TenantID}) {
		t.Errorf("looked for the proof %v", asked)
	}
	if reviewed := p.gave["ReviewProof"][0]; reviewed[0] != domain.Accepted || *reviewed[1].(*uuid.UUID) != office.UserID || reviewed[2] != id {
		t.Errorf("reviewed as %v", reviewed)
	}
	if kinds := p.kinds(); !slices.Equal(kinds, []string{"assigned", "pod_accepted"}) {
		t.Fatalf("the history has %v", kinds)
	}
	if to := p.happened[0]; to.DriverID != abebe || to.PreviousDriverID != another || to.Note != "Credited with the delivery" || !to.OccurredAt.Equal(now) {
		t.Errorf("credited as %+v", to)
	}
	if on := p.happened[1]; on.DriverID != abebe || on.Note != "Received by Hana Girma" ||
		!maps.Equal(on.Details, map[string]any{"pod_id": id.String(), "driver": "Abebe"}) {
		t.Errorf("accepted as %+v", on)
	}
	if d := p.delivered[0]; !d.Reviewed || !d.At.Equal(now.Add(-3*time.Hour)) || d.ReceivedBy != "Hana Girma" || d.Note != "Delivery by Abebe accepted on review" {
		t.Errorf("delivered as %+v", d)
	}
	entry := p.audited[0]
	if len(p.audited) != 1 || entry.Action != "pod_accepted" || entry.EntityType != "shipment" || entry.EntityID != p.load.ID || entry.UserID != office.UserID ||
		!maps.Equal(entry.OldValue.(map[string]any), map[string]any{"status": shipments.StatusInTransit}) ||
		!maps.Equal(entry.NewValue.(map[string]any), map[string]any{"pod_id": id.String()}) {
		t.Errorf("audited as %+v", p.audited)
	}
}

// The driver's own load, which the office has confirmed already: there is no one to
// credit and nothing to deliver.
func TestAcceptOfDelivered(t *testing.T) {
	p, office, abebe, id := toReview()
	p.load.DriverID, p.load.Status = &abebe, shipments.StatusDelivered
	sh, err := p.proofs().Accept(t.Context(), office, p.load.ID, id)
	if err != nil || sh.Status != shipments.StatusDelivered || !slices.Equal(p.kinds(), []string{"pod_accepted"}) || len(p.delivered) != 0 {
		t.Errorf("%s, %v, with %v and %+v", sh.Status, err, p.kinds(), p.delivered)
	}
}

func TestDismiss(t *testing.T) {
	p, office, abebe, id := toReview()
	if err := p.proofs().Dismiss(t.Context(), office, p.load.ID, id); err != nil || !p.committed {
		t.Fatalf("committed %v, %v", p.committed, err)
	}
	if reviewed := p.gave["ReviewProof"][0]; reviewed[0] != domain.Dismissed || reviewed[2] != id {
		t.Errorf("reviewed as %v", reviewed)
	}
	if !slices.Equal(p.kinds(), []string{"pod_dismissed"}) || p.happened[0].DriverID != abebe || len(p.delivered) != 0 {
		t.Errorf("the history has %+v, delivered %+v", p.happened, p.delivered)
	}
	if entry := p.audited[0]; entry.Action != "pod_dismissed" || entry.OldValue != nil {
		t.Errorf("audited as %+v", entry)
	}
}

func TestReviewRefused(t *testing.T) {
	const both, accepting = true, false // whether dismissing is refused as well
	for name, c := range map[string]struct {
		change func(p *played)
		want   string // what is said, or "" for a fault
		either bool
	}{
		"reviewed already": {func(p *played) { p.finds["GetHeldProof"] = nil }, "This delivery record has already been reviewed.", both},
		"proved already": {func(p *played) { p.finds["GetAcceptedDriver"] = []any{driverID{uuid.New()}} },
			"This shipment already has a proof of delivery. Dismiss this one instead.", accepting},
		"anonymised":      {func(p *played) { p.load.AnonymisedAt = &now }, shipments.ErrAnonymised.Error(), accepting},
		"not found":       {func(p *played) { p.fails["GetHeldProof"] = errDown }, "", both},
		"other's unknown": {func(p *played) { p.fails["GetAcceptedDriver"] = errDown }, "", accepting},
		"not credited":    {func(p *played) { p.fails["SetDriver"] = errDown }, "", accepting},
		"credit unsaid":   {func(p *played) { p.fails["Record assigned"] = errDown }, "", accepting},
		"not reviewed":    {func(p *played) { p.fails["ReviewProof"] = errDown }, "", both},
		"accepted unsaid": {func(p *played) { p.fails["Record pod_accepted"] = errDown }, "", accepting},
		"not delivered":   {func(p *played) { p.fails["Deliver"] = errDown }, "", accepting},
		"no such load":    {func(p *played) { p.fails["GetForUpdate"] = errDown }, "", both},
	} {
		check := func(what string, err error, p *played, refused bool) {
			ok := err == nil
			if refused {
				ok = c.want == "" && errors.Is(err, errDown) || c.want != "" && err != nil && err.Error() == c.want
			}
			if !ok || p.committed == refused {
				t.Errorf("%s, %s: committed %v, %v", name, what, p.committed, err)
			}
		}
		p, office, _, id := toReview()
		c.change(p)
		_, err := p.proofs().Accept(t.Context(), office, p.load.ID, id)
		check("accepted", err, p, true)

		p, office, _, id = toReview()
		c.change(p)
		check("dismissed", p.proofs().Dismiss(t.Context(), office, p.load.ID, id), p, c.either)
	}
}
