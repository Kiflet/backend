package app

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/push"
)

const (
	// newsFor is how old an event may be and still be news: after RabbitMQ or
	// Expo was away for longer, the phones have synced since.
	newsFor = time.Hour
	// keepTrying is how long Google and Apple hold a push for a phone that is
	// off, such as overnight.
	keepTrying = 24 * time.Hour
)

// person is a driver of a company.
type person struct{ company, driver uuid.UUID }

// news is a notice and the event it came of, by its place among those told.
type news struct {
	domain.Notice
	company uuid.UUID
	event   int
}

// outgoing is a push to one phone, and the event it came of.
type outgoing struct {
	push.Message
	event int
}

// Tell sends drivers what events mean for them, and says for each whether it
// must be tried again. An event that means nothing to a driver, or came too
// long ago, is done.
func (p *Pushes) Tell(ctx context.Context, events []notify.Event) []error {
	errs := make([]error, len(events))
	if p.sender == nil {
		return errs
	}
	all := p.newsOf(ctx, events)
	if len(all) == 0 {
		return errs
	}
	phones, err := p.phonesOf(ctx, all)
	if err != nil {
		for _, n := range all {
			errs[n.event] = err
		}
		return errs
	}
	var out []outgoing
	for _, n := range all {
		tokens := phones[person{n.company, n.Driver}]
		if len(tokens) == 0 || errs[n.event] != nil {
			continue
		}
		message, holds, err := p.write(ctx, n)
		if err != nil {
			errs[n.event] = err
			continue
		}
		if !holds {
			continue
		}
		for _, token := range tokens {
			message.To = token
			out = append(out, outgoing{message, n.event})
		}
	}
	for batch := range slices.Chunk(out, push.MaxMessages) {
		if err := p.send(ctx, batch); err != nil {
			for _, o := range batch {
				errs[o.event] = err
			}
		}
	}
	return errs
}

// newsOf are the notices of the events that are still news.
func (p *Pushes) newsOf(ctx context.Context, events []notify.Event) []news {
	var out []news
	for i, e := range events {
		if !e.OccurredAt.IsZero() && p.now().Sub(e.OccurredAt) > newsFor {
			continue
		}
		company, err := uuid.Parse(e.TenantID)
		var notices []domain.Notice
		if err == nil {
			notices, err = domain.NoticesOf(e)
		}
		if err != nil {
			// It will read no better the next time.
			p.log.ErrorContext(ctx, "an event no push could be made of", logger.Err(err), slog.String("type", e.Type))
			continue
		}
		for _, n := range notices {
			out = append(out, news{n, company, i})
		}
	}
	return out
}

// phonesOf are the tokens of the phones the news is for, by driver. Those
// whose sign-in has ended are let go: whoever holds the phone now is not to be
// told.
func (p *Pushes) phonesOf(ctx context.Context, all []news) (map[person][]string, error) {
	drivers := map[uuid.UUID]bool{}
	for _, n := range all {
		drivers[n.Driver] = true
	}
	rows, err := p.q.TokensOf(ctx, slices.Collect(maps.Keys(drivers)))
	if err != nil {
		return nil, err
	}
	phones := map[person][]string{}
	var ended []string
	for _, r := range rows {
		signedIn, err := p.sessions.Active(ctx, r.SessionID)
		if err != nil {
			return nil, err
		}
		if !signedIn {
			ended = append(ended, r.Token)
			continue
		}
		who := person{r.TenantID, r.DriverID}
		phones[who] = append(phones[who], r.Token)
	}
	p.drop(ctx, ended)
	return phones, nil
}

// write is a notice as its driver reads it. It says false when it no longer
// holds, the load having moved on since.
func (p *Pushes) write(ctx context.Context, n news) (push.Message, bool, error) {
	// The event was handled with other companies': what it says is read as its
	// own company's work.
	ctx = database.ForCompany(ctx, n.company)
	driver, err := p.drivers.Get(ctx, p.db, n.company, n.Driver)
	if errors.Is(err, identity.ErrNoUser) {
		return push.Message{}, false, nil
	}
	if err != nil {
		return push.Message{}, false, err
	}
	var load shipments.Shipment
	if n.Kind != notify.PushMessage {
		load, err = p.loads.Get(ctx, p.db, n.company, n.Load)
		if errors.Is(err, shipments.ErrNoShipment) || (err == nil && !n.Holds(load)) {
			return push.Message{}, false, nil
		}
		if err != nil {
			return push.Message{}, false, err
		}
	}
	m := push.Message{
		Data: map[string]string{"type": string(n.Kind)}, TTL: keepTrying,
		Channel: notify.ChannelWork, Tag: "load:" + n.About,
	}
	if n.Kind == notify.PushMessage {
		m.Channel, m.Tag = notify.ChannelMessages, "message:"+n.About
	}
	if n.Load != uuid.Nil {
		m.Data["load_id"], m.Data["ref"] = n.Load.String(), shipments.ShortRef(n.Number)
	}
	if n.Reason != "" {
		m.Data["reason"] = n.Reason
	}
	m.Title, m.Body = n.Words(text.Or(database.OrZero(driver.Language)), load, p.zone)
	return m, true, nil
}

// send hands a batch to Expo. An error means none was taken.
func (p *Pushes) send(ctx context.Context, batch []outgoing) error {
	messages := make([]push.Message, len(batch))
	for i, o := range batch {
		messages[i] = o.Message
	}
	tickets, err := p.sender.Send(ctx, messages)
	if err != nil {
		p.count("retry", len(messages))
		return err
	}
	var gone []string
	var keep store.KeepTicketsParams
	for i, t := range tickets {
		switch {
		case errors.Is(t.Err, push.ErrGone):
			gone = append(gone, messages[i].To)
			p.count("skipped", 1)
		case t.Err != nil:
			// Something is wrong with the message or our account, which sending
			// it again doesn't change.
			p.log.ErrorContext(ctx, "a push was refused", logger.Err(t.Err))
			p.count("failed", 1)
		default:
			p.count("sent", 1)
			if t.ID != "" {
				keep.Tokens, keep.Tickets = append(keep.Tokens, messages[i].To), append(keep.Tickets, t.ID)
			}
		}
	}
	p.drop(ctx, gone)
	if len(keep.Tokens) > 0 {
		if err := p.q.KeepTickets(ctx, keep); err != nil {
			p.log.WarnContext(ctx, "keep the pushes' tickets", logger.Err(err))
		}
	}
	return nil
}
