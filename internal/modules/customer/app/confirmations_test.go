package app

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
)

func delivered() *played {
	p := aLoad(shipments.StatusDelivered)
	p.load.ActualDelivery, p.accepted = &now, &proof.Delivery{ID: uuid.New(), ReceivedBy: "Hana Girma"}
	return p
}

func TestDelivery(t *testing.T) {
	p := delivered()
	got, err := p.confirmations().Delivery(t.Context(), link)
	if err != nil || got.TrackingNumber != p.load.TrackingNumber || got.CompanyName != "Abay Freight" || got.Proof != p.accepted {
		t.Errorf("%+v, %v", got, err)
	}
	// Its receiver can answer without seeing the proof.
	p.fails["Accepted"] = errDown
	if got, err := p.confirmations().Delivery(t.Context(), link); err != nil || got.Proof != nil || !strings.Contains(p.log.String(), errDown.Error()) {
		t.Errorf("%+v, %v, logged %q", got, err, p.log.String())
	}
	p.fails["Company"] = errDown
	if _, err := p.confirmations().Delivery(t.Context(), link); !errors.Is(err, errDown) {
		t.Errorf("a lost connection: %v", err)
	}
}

// Every use of a link refuses one that doesn't work.
func TestLinks(t *testing.T) {
	for name, c := range map[string]struct {
		token  string
		change func(p *played)
		want   error
	}{
		"too short":   {link[:19], func(p *played) { p.fails["ByConfirmToken"] = errDown }, domain.ErrLinkGone}, // not even looked for
		"never given": {link + "x", func(*played) {}, domain.ErrLinkGone},
		"expired":     {link, func(p *played) { p.load.ActualDelivery = new(now.AddDate(0, 0, -31)) }, domain.ErrLinkGone},
		"not found":   {link, func(p *played) { p.fails["ByConfirmToken"] = errDown }, errDown},
	} {
		for use, open := range map[string]func(ctx context.Context, c *Confirmations) error{
			"shown": func(ctx context.Context, of *Confirmations) error {
				_, err := of.Delivery(ctx, c.token)
				return err
			},
			"answered": func(ctx context.Context, of *Confirmations) error {
				return of.Answer(ctx, c.token, domain.Answer{Received: true})
			},
			"for a picture": func(ctx context.Context, of *Confirmations) error {
				_, err := of.Picture(ctx, c.token, 2)
				return err
			},
		} {
			p := delivered()
			c.change(p)
			if err := open(t.Context(), p.confirmations()); !errors.Is(err, c.want) || p.committed {
				t.Errorf("%s, %s: %v, want %v", name, use, err, c.want)
			}
		}
	}
}

func TestAnswer(t *testing.T) {
	for _, c := range []struct {
		said domain.Answer
		want shipments.Change
	}{
		{domain.Answer{Received: true}, shipments.Change{Type: "customer_confirmed", Public: true}},
		{domain.Answer{Received: true, Note: "Thanks"}, shipments.Change{Type: "customer_confirmed", Public: true, Note: "Thanks"}},
		{domain.Answer{Note: " Two bags torn "}, shipments.Change{Type: "customer_issue", Note: "Two bags torn"}},
	} {
		p := delivered()
		if err := p.confirmations().Answer(t.Context(), link, c.said); err != nil || !p.committed || len(p.happened) != 1 {
			t.Fatalf("%+v: committed %v, %+v, %v", c.said, p.committed, p.happened, err)
		}
		got := p.happened[0]
		if got.Company.Name != "Abay Freight" {
			t.Errorf("%+v is told of %q", c.said, got.Company.Name)
		}
		c.want.OccurredAt, c.want.Company = now, got.Company
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v happened as %+v, want %+v", c.said, got, c.want)
		}
		if want := (identity.Actor{TenantID: p.load.TenantID, Name: "Hana Girma", Source: identity.SourceCustomer}); p.by != want {
			t.Errorf("%+v is by %+v", c.said, p.by)
		}
		if note := p.load.CustomerFeedback; c.want.Note == "" && note != nil || c.want.Note != "" && *note != c.want.Note {
			t.Errorf("%+v is kept with the note %v", c.said, note)
		}

		// Tapped again, it is there already.
		if err := p.confirmations().Answer(t.Context(), link, c.said); err != nil || len(p.happened) != 1 {
			t.Errorf("%+v again: %+v, %v", c.said, p.happened, err)
		}
	}
}

func TestAnswerRefused(t *testing.T) {
	received, problem := domain.Answer{Received: true}, domain.Answer{Note: "Two bags torn"}
	for name, c := range map[string]struct {
		said   domain.Answer
		change func(p *played)
		want   error
	}{
		"a problem without words": {domain.Answer{Note: " "}, func(*played) {}, domain.ErrNoteRequired},
		"reopened meanwhile":      {received, func(p *played) { p.load.Status = shipments.StatusInTransit }, domain.ErrLinkGone},
		"not locked":              {received, func(p *played) { p.fails["GetForUpdate"] = errDown }, errDown},
		"not confirmed":           {received, func(p *played) { p.fails["SetCustomerConfirmation"] = errDown }, errDown},
		"not reported":            {problem, func(p *played) { p.fails["SetCustomerFeedback"] = errDown }, errDown},
		"no company":              {problem, func(p *played) { p.fails["Company, in the change"] = errDown }, errDown},
		"not in the history":      {received, func(p *played) { p.fails["Record"] = errDown }, errDown},
	} {
		p := delivered()
		c.change(p)
		if err := p.confirmations().Answer(t.Context(), link, c.said); !errors.Is(err, c.want) || p.committed {
			t.Errorf("%s: committed %v, %v", name, p.committed, err)
		}
	}
}

func TestPicture(t *testing.T) {
	p := delivered()
	got, err := p.confirmations().Picture(t.Context(), link, 2)
	if err != nil || got.ContentType != "image/jpeg" {
		t.Fatalf("%+v, %v", got, err)
	}
	if content, err := io.ReadAll(got.Content); err != nil || string(content) != "a photo" {
		t.Errorf("%q, %v", content, err)
	}
	if _, err := p.confirmations().Picture(t.Context(), link, 9); !errors.Is(err, domain.ErrNoPicture) {
		t.Errorf("a number that no picture has: %v", err)
	}
	for _, name := range []string{"Picture", "Accepted"} {
		p.fails[name] = errDown
		if _, err := p.confirmations().Picture(t.Context(), link, 2); !errors.Is(err, errDown) {
			t.Errorf("%s fails: %v", name, err)
		}
	}
	p = delivered()
	p.accepted = nil
	if _, err := p.confirmations().Picture(t.Context(), link, 2); !errors.Is(err, domain.ErrNoPicture) {
		t.Errorf("without a proof: %v", err)
	}
}
