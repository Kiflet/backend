package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/sms"
	"github.com/kiflet/backend/pkg/tracing"
)

const (
	// textsEvery is how often a sender looks for texts when nothing wakes it.
	textsEvery = 5 * time.Second
	// textTimeout is how long the provider has to take a text.
	textTimeout = 30 * time.Second
	// textsAtOnce is how many texts each sender has on their way to the
	// provider at a time.
	textsAtOnce = 4
)

// Run sends the texts that are queued until ctx ends: codes and passwords,
// which someone is waiting for, with a sender of their own, so that they don't
// queue behind the rest.
func (t *Texts) Run(ctx context.Context) {
	var senders sync.WaitGroup
	for _, kind := range []work.Kind{work.Texts, work.Codes} {
		codes := kind == work.Codes
		senders.Go(func() {
			t.work.Run(ctx, work.Sender{
				Kind: kind, Every: textsEvery,
				Send: func(ctx context.Context) { t.sendDue(ctx, codes) },
				Due: func(ctx context.Context, most int32) ([]uuid.UUID, error) {
					return t.q.DueTexts(ctx, store.DueTextsParams{Codes: codes, Most: most})
				},
			})
		})
	}
	senders.Wait()
}

// Deliver sends the texts that a message on notify.sms or notify.code names,
// those that are still due. Told to stop, it returns ctx's error, so that the
// message is left for another worker.
func (t *Texts) Deliver(ctx context.Context, ids []uuid.UUID) error {
	batch, err := t.q.ClaimTextsByID(context.WithoutCancel(ctx), ids)
	if err != nil {
		return err
	}
	t.sendAll(ctx, batch)
	return ctx.Err()
}

func (t *Texts) sendDue(ctx context.Context, codes bool) {
	err := work.SendDue(ctx, func(ctx context.Context) ([]store.SmsMessage, error) {
		return t.q.ClaimTexts(ctx, store.ClaimTextsParams{Codes: codes, Most: claimBatch})
	}, t.sendAll)
	if err != nil {
		t.log.ErrorContext(ctx, "claim queued texts", logger.Err(err))
	}
}

// sendAll sends the texts claimed, textsAtOnce at a time, and those to one
// phone in the order they were written. Told to stop, it finishes the ones on
// their way and hands back the rest.
func (t *Texts) sendAll(ctx context.Context, batch []store.SmsMessage) {
	var sending sync.WaitGroup
	slots := make(chan struct{}, textsAtOnce)
	for _, texts := range byPhone(batch) {
		slots <- struct{}{}
		sending.Go(func() {
			defer func() { <-slots }()
			for i, m := range texts {
				if ctx.Err() != nil {
					t.handBack(ctx, texts[i:])
					return
				}
				t.send(ctx, m)
			}
		})
	}
	sending.Wait()
}

// byPhone groups texts by the phone they go to. The groups, and the texts in
// each, are in the order they were written.
func byPhone(batch []store.SmsMessage) [][]store.SmsMessage {
	batch = slices.SortedStableFunc(slices.Values(batch), func(a, b store.SmsMessage) int {
		return a.CreatedAt.Compare(b.CreatedAt)
	})
	var groups [][]store.SmsMessage
	group := map[string]int{}
	for _, m := range batch {
		i, ok := group[m.Phone]
		if !ok {
			i = len(groups)
			group[m.Phone] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], m)
	}
	return groups
}

func (t *Texts) handBack(ctx context.Context, texts []store.SmsMessage) {
	ids := make([]uuid.UUID, len(texts))
	for i, m := range texts {
		ids[i] = m.ID
	}
	if err := work.HandBack(ctx, t.q.ReleaseTexts, ids); err != nil {
		t.log.WarnContext(ctx, "hand back claimed texts", logger.Err(err), slog.Int("texts", len(ids)))
	}
}

// send tries a text once. A worker told to stop sees it through: a text cut
// short could reach the phone and yet be stored as on its way, and go again
// when its lease ends.
func (t *Texts) send(ctx context.Context, m store.SmsMessage) {
	ctx = context.WithoutCancel(ctx)
	switch {
	case expired(m, t.now()):
		// A code that has expired is no use to anyone.
		t.end(ctx, m, outcomeFailed, "the code expired before it could be sent")
		return
	case t.optedOut(ctx, m):
		t.end(ctx, m, outcomeSkipped, "recipient opted out")
		return
	}
	id, err := t.hand(ctx, m)
	if err == nil {
		t.sent(ctx, m, id)
		return
	}
	why := err.Error()
	wait, again := domain.TextRetry(m.Attempts)
	next := t.now().Add(wait)
	switch rejected := errors.Is(err, sms.ErrRejected); {
	case rejected || !again:
		if rejected {
			why = "rejected by the SMS provider: " + why
		}
		t.log.WarnContext(ctx, "a text failed for good", logger.Err(err), slog.String("purpose", m.Purpose))
		t.end(ctx, m, outcomeFailed, why)
	case expired(m, next):
		t.end(ctx, m, outcomeFailed, "the code would expire before another try: "+why)
	default:
		t.count(outcomeRetry)
		why = domain.Cut(why, errorLength)
		t.saved(ctx, m, t.q.RetryText(ctx, store.RetryTextParams{ID: m.ID, LastError: &why, NextAttemptAt: next}))
	}
}

// expired says whether a text is a code that no longer works at a time.
func expired(m store.SmsMessage, at time.Time) bool {
	return notify.Purpose(m.Purpose) == notify.Code && !at.Before(m.CreatedAt.Add(identity.CodeTTL))
}

// optedOut says whether a text goes to a phone that wants none. One with a
// secret is sent all the same: its owner asked for it.
func (t *Texts) optedOut(ctx context.Context, m store.SmsMessage) bool {
	if m.Sensitive {
		return false
	}
	out, err := t.q.IsPhoneOptedOut(ctx, m.Phone)
	if err != nil {
		t.log.WarnContext(ctx, "see whether a phone opted out of texts", logger.Err(err))
	}
	return out
}

// hand gives a text to the provider.
func (t *Texts) hand(ctx context.Context, m store.SmsMessage) (id string, err error) {
	ctx, cancel := context.WithTimeout(ctx, textTimeout)
	defer cancel()
	ctx, span := tracing.Start(ctx, "send a text")
	defer func() { tracing.End(span, err) }()
	return t.provider.Send(ctx, m.Phone, m.Body, sms.MessageTypeNotification)
}

// sent records that the provider took a text, and by which name.
func (t *Texts) sent(ctx context.Context, m store.SmsMessage, messageID string) {
	t.count(outcomeSent)
	provider := t.provider.Name()
	arg := store.MarkTextSentParams{ID: m.ID, Provider: &provider, ProviderMessageID: database.OrNull(messageID)}
	err := t.q.MarkTextSent(ctx, arg)
	if isDuplicate(err) {
		// The provider gave another text the same name. That this one went
		// matters more than matching its delivery report.
		t.log.WarnContext(ctx, "the SMS provider reused a message's name",
			slog.String("provider", provider), slog.String("message_id", messageID))
		arg.ProviderMessageID = nil
		err = t.q.MarkTextSent(ctx, arg)
	}
	if err == nil && arg.ProviderMessageID != nil {
		// A report that came before this was saved is waiting for it.
		_, err = t.q.ApplyEarlyTextReports(ctx)
	}
	t.saved(ctx, m, err)
}

// end records that a text won't be sent.
func (t *Texts) end(ctx context.Context, m store.SmsMessage, outcome, why string) {
	t.count(outcome)
	why = domain.Cut(why, errorLength)
	t.saved(ctx, m, t.q.EndText(ctx, store.EndTextParams{ID: m.ID, Status: outcome, LastError: &why}))
}

// saved logs that what became of a text couldn't be stored. It goes again when
// its lease ends.
func (t *Texts) saved(ctx context.Context, m store.SmsMessage, err error) {
	if err != nil {
		t.log.ErrorContext(ctx, "store what became of a text", logger.Err(err), slog.String("purpose", m.Purpose))
	}
}

func (t *Texts) count(outcome string) {
	metrics.Messages.WithLabelValues("sms", t.provider.Name(), outcome).Inc()
}
