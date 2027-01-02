package app

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/metrics"
)

const (
	// lookEvery is how often the sender looks for messages when nothing wakes it.
	lookEvery = 10 * time.Second
	// claimBatch is how many messages are claimed at once.
	claimBatch = 20
	// atOnce is how many are on their way at a time, so that one slow receiver doesn't
	// hold up every other company's.
	atOnce = 8
	// retention is how long messages are kept, for the webhook's page: they carry
	// customers' names and phones.
	retention = 30 * 24 * time.Hour
)

// The outcomes of a try, as kiflet_messages_total counts them.
const (
	outcomeSent   = "sent"
	outcomeRetry  = "retry"
	outcomeFailed = "failed"
)

// Run sends the messages that wait until ctx ends.
func (w *Webhooks) Run(ctx context.Context) {
	w.Work.Run(ctx, work.Sender{
		Kind: work.Webhooks, Every: lookEvery, Send: w.sendDue, Due: store.New(w.DB).DueMessages,
	})
}

// Deliver sends the messages that one on webhook.deliver names, those that are still
// due. Told to stop, it returns ctx's error, so that the rest are left for another
// worker.
func (w *Webhooks) Deliver(ctx context.Context, ids []uuid.UUID) error {
	batch, err := store.New(w.DB).ClaimMessagesByID(context.WithoutCancel(ctx), ids)
	if err != nil {
		return fmt.Errorf("claim webhooks: %w", err)
	}
	w.sendAll(ctx, batch)
	return ctx.Err()
}

func (w *Webhooks) sendDue(ctx context.Context) {
	err := work.SendDue(ctx, func(ctx context.Context) ([]store.WebhookDelivery, error) {
		return store.New(w.DB).ClaimMessages(ctx, claimBatch)
	}, w.sendAll)
	if err != nil {
		w.Log.ErrorContext(ctx, "claim queued webhooks", logger.Err(err))
	}
}

// sendAll sends the messages claimed, atOnce at a time. Told to stop, it finishes those
// on their way and hands back the rest.
func (w *Webhooks) sendAll(ctx context.Context, batch []store.WebhookDelivery) {
	var sending sync.WaitGroup
	defer sending.Wait()
	slots := make(chan struct{}, atOnce)
	for i, m := range batch {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			w.handBack(ctx, batch[i:]...)
			return
		}
		sending.Go(func() {
			defer func() { <-slots }()
			w.send(ctx, m)
		})
	}
}

func (w *Webhooks) handBack(ctx context.Context, messages ...store.WebhookDelivery) {
	ids := make([]uuid.UUID, len(messages))
	for i, m := range messages {
		ids[i] = m.ID
	}
	if err := work.HandBack(ctx, store.New(w.DB).ReleaseMessages, ids); err != nil {
		w.Log.WarnContext(ctx, "hand back claimed webhooks", logger.Err(err), slog.Int("webhooks", len(ids)))
	}
}

// send tries a message once and stores how it went (FR-047 AC-047.4). A worker told to
// stop sees it through.
func (w *Webhooks) send(ctx context.Context, m store.WebhookDelivery) {
	// Claimed with every company's, and sent as its own company's work: to no other's
	// address, signed with no other's secret.
	ctx = database.ForCompany(context.WithoutCancel(ctx), m.TenantID)
	to, err := store.New(w.DB).GetTarget(ctx, store.GetTargetParams{ID: m.EndpointID, TenantID: m.TenantID})
	if err != nil {
		w.Log.ErrorContext(ctx, "read where a webhook goes", logger.Err(err))
	}
	if err != nil || !to.Active { // or paused since it was claimed
		w.handBack(ctx, m)
		return
	}
	id, at := m.EventID.String(), w.Now()
	got, err := w.poster.post(ctx, to.Url, message{
		ID: id, At: at, Signature: domain.Sign(to.Secret, id, at, m.Payload), Body: m.Payload,
	})
	if err := w.keep(ctx, m, got, err); err != nil {
		// It goes again when its lease ends.
		w.Log.ErrorContext(ctx, "store how a webhook went", logger.Err(err))
	}
}

// keep stores how a try went: that the message is delivered, that it goes again, or that
// it doesn't.
func (w *Webhooks) keep(ctx context.Context, m store.WebhookDelivery, got answer, failure error) error {
	q := store.New(w.DB)
	took := new(int32(min(got.Took.Milliseconds(), math.MaxInt32)))
	status, says := database.OrNull(got.Status), database.OrNull(got.Says)
	if failure == nil && got.taken() {
		count(outcomeSent)
		return q.MarkMessageDelivered(ctx, store.MarkMessageDeliveredParams{
			ID: m.ID, TenantID: m.TenantID, ResponseStatus: status, ResponseBody: says, DurationMs: took,
		})
	}
	why := new(whyNot(got, failure))
	wait, again := domain.RetryAfter(m.Attempts)
	if !again {
		count(outcomeFailed)
		return q.MarkMessageFailed(ctx, store.MarkMessageFailedParams{
			ID: m.ID, TenantID: m.TenantID,
			ResponseStatus: status, ResponseBody: says, DurationMs: took, LastError: why,
		})
	}
	count(outcomeRetry)
	return q.RetryMessage(ctx, store.RetryMessageParams{
		ID: m.ID, TenantID: m.TenantID, ResponseStatus: status, ResponseBody: says, DurationMs: took, LastError: why,
		NextAttemptAt: w.Now().Add(wait),
	})
}

func count(outcome string) { metrics.Messages.WithLabelValues("webhook", "http", outcome).Inc() }

// RequeueStuck has the messages sent whose worker died as it sent them.
func (w *Webhooks) RequeueStuck(ctx context.Context) error {
	if err := store.New(w.DB).RequeueStuckMessages(ctx); err != nil {
		return fmt.Errorf("requeue stuck webhooks: %w", err)
	}
	return nil
}

// DeleteOld deletes the messages that have been kept long enough.
func (w *Webhooks) DeleteOld(ctx context.Context) error {
	if err := store.New(w.DB).DeleteOldMessages(ctx, w.Now().Add(-retention)); err != nil {
		return fmt.Errorf("delete old webhooks: %w", err)
	}
	return nil
}
