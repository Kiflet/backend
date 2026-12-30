package app

import (
	"context"
	"fmt"
	"log/slog"
	netmail "net/mail"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/notify/domain"
	"github.com/kiflet/backend/internal/modules/notify/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/mail"
	"github.com/kiflet/backend/pkg/metrics"
	"github.com/kiflet/backend/pkg/tracing"
)

const (
	// emailsEvery is how often the sender looks for email when nothing wakes
	// it.
	emailsEvery = 10 * time.Second
	// emailTimeout is how long the mail server has to take an email.
	emailTimeout = time.Minute
)

// Emails are the email Kiflet sends, in the way of Texts.
type Emails struct {
	q       *store.Queries
	sender  mail.Sender
	work    *work.Handoff
	appName string
	now     func() time.Time
	log     *slog.Logger
}

// EmailsDeps are what Emails needs.
type EmailsDeps struct {
	DB     *database.Pool
	Sender mail.Sender
	Work   *work.Handoff
	// AppName is what an email is signed with.
	AppName string
	Now     func() time.Time
	Log     *slog.Logger
}

// NewEmails makes Emails.
func NewEmails(d EmailsDeps) *Emails {
	return &Emails{q: store.New(d.DB), sender: d.Sender, work: d.Work, appName: d.AppName, now: d.Now, log: d.Log}
}

// Queue has an email sent once tx has committed. What goes wrong here, such as
// an address that isn't one, is logged and not returned: the change matters
// more than the email about it.
func (e *Emails) Queue(ctx context.Context, tx *database.Tx, m notify.Email) {
	purpose := slog.String("purpose", string(m.Purpose))
	to, err := netmail.ParseAddress(m.To)
	if err != nil {
		e.log.WarnContext(ctx, "email not sent: invalid address", purpose)
		return
	}
	id, err := store.New(tx).QueueEmail(ctx, store.QueueEmailParams{
		TenantID: database.OrNull(m.TenantID), ToAddress: to.Address, Subject: m.Subject,
		Body: domain.Letter(e.appName, m.Name, m.Paragraphs), Purpose: string(m.Purpose), Sensitive: m.Purpose.Secret(),
	})
	if err != nil {
		e.log.ErrorContext(ctx, "queue an email", logger.Err(err), purpose)
		return
	}
	tx.AfterCommit(func() { e.work.Give(ctx, work.Mail, []uuid.UUID{id}) })
}

// Run sends the email that is queued until ctx ends.
func (e *Emails) Run(ctx context.Context) {
	e.work.Run(ctx, work.Sender{Kind: work.Mail, Every: emailsEvery, Send: e.sendDue, Due: e.q.DueEmails})
}

// Deliver sends the email that a message on notify.email names, as
// Texts.Deliver does.
func (e *Emails) Deliver(ctx context.Context, ids []uuid.UUID) error {
	batch, err := e.q.ClaimEmailsByID(context.WithoutCancel(ctx), ids)
	if err != nil {
		return err
	}
	e.sendAll(ctx, batch)
	return ctx.Err()
}

func (e *Emails) sendDue(ctx context.Context) {
	err := work.SendDue(ctx, func(ctx context.Context) ([]store.Email, error) {
		return e.q.ClaimEmails(ctx, claimBatch)
	}, e.sendAll)
	if err != nil {
		e.log.ErrorContext(ctx, "claim queued email", logger.Err(err))
	}
}

// sendAll sends the email claimed, one at a time. Told to stop, it finishes
// the one on its way and hands back the rest.
func (e *Emails) sendAll(ctx context.Context, batch []store.Email) {
	for i, m := range batch {
		if ctx.Err() != nil {
			e.handBack(ctx, batch[i:])
			return
		}
		e.send(ctx, m)
	}
}

func (e *Emails) handBack(ctx context.Context, emails []store.Email) {
	ids := make([]uuid.UUID, len(emails))
	for i, m := range emails {
		ids[i] = m.ID
	}
	if err := work.HandBack(ctx, e.q.ReleaseEmails, ids); err != nil {
		e.log.WarnContext(ctx, "hand back claimed email", logger.Err(err), slog.Int("emails", len(ids)))
	}
}

// send tries an email once, and sees it through as Texts.send does.
func (e *Emails) send(ctx context.Context, m store.Email) {
	ctx = context.WithoutCancel(ctx)
	provider, purpose := e.sender.Name(), slog.String("purpose", m.Purpose)
	failure := e.hand(ctx, m)
	wait, again := domain.EmailRetry(m.Attempts)
	outcome := outcomeSent
	var err error
	switch {
	case failure == nil:
		err = e.q.MarkEmailSent(ctx, store.MarkEmailSentParams{ID: m.ID, Provider: &provider})
	case again:
		outcome = outcomeRetry
		err = e.q.RetryEmail(ctx, store.RetryEmailParams{
			ID: m.ID, LastError: new(domain.Reason(failure.Error())), NextAttemptAt: e.now().Add(wait),
		})
	default:
		outcome = outcomeFailed
		e.log.WarnContext(ctx, "an email failed for good", logger.Err(failure), purpose)
		err = e.q.MarkEmailFailed(ctx, store.MarkEmailFailedParams{
			ID: m.ID, LastError: new(domain.Reason(failure.Error())),
		})
	}
	metrics.Messages.WithLabelValues("email", provider, outcome).Inc()
	if err != nil {
		// It goes again when its lease ends.
		e.log.ErrorContext(ctx, "store what became of an email", logger.Err(err), purpose)
	}
}

// hand gives an email to the mail server.
func (e *Emails) hand(ctx context.Context, m store.Email) (err error) {
	ctx, cancel := context.WithTimeout(ctx, emailTimeout)
	defer cancel()
	ctx, span := tracing.Start(ctx, "send an email")
	defer func() { tracing.End(span, err) }()
	return e.sender.Send(ctx, mail.Message{To: m.ToAddress, Subject: m.Subject, Text: m.Body})
}

// RequeueStuck queues again the email whose worker died as it sent it.
func (e *Emails) RequeueStuck(ctx context.Context) error { return e.q.RequeueStuckEmails(ctx) }

// DeleteOld deletes the email written before a time.
func (e *Emails) DeleteOld(ctx context.Context, before time.Time) error {
	return e.q.DeleteOldEmails(ctx, before)
}

// Waiting is how much email waits to be sent, and for how long the oldest has.
func (e *Emails) Waiting(ctx context.Context) (emails int, oldest time.Duration, err error) {
	row, err := e.q.CountWaitingEmails(ctx)
	if err != nil {
		return 0, 0, fmt.Errorf("count the email that waits: %w", err)
	}
	return int(row.Waiting), time.Duration(row.OldestSeconds * float64(time.Second)), nil
}
