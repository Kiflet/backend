package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/platform/database"
)

// Texts and email wait in tables of their own, written in the transaction of
// the change they are about, and are claimed from there a batch at a time. A
// claim is a lease: what a worker that died was sending goes again when it
// ends.

const (
	// claimBatch is how many messages a worker claims at once.
	claimBatch = 20
	// handBackTimeout is how long a worker told to stop has to hand back what
	// it hasn't begun.
	handBackTimeout = 5 * time.Second
	// errorLength is how much of a provider's error is kept.
	errorLength = 300

	uniqueViolation = "23505"
)

// The outcomes of a try, as kiflet_messages_total counts them. The last two
// are also the statuses such a message is stored with.
const (
	outcomeSent    = "sent"
	outcomeRetry   = "retry"
	outcomeFailed  = "failed"
	outcomeSkipped = "skipped"
)

// sendDue claims and sends what is due, a batch at a time, until nothing is.
// send stops when ctx ends.
func sendDue[M any](
	ctx context.Context, claim func(ctx context.Context) ([]M, error), send func(ctx context.Context, batch []M),
) error {
	for ctx.Err() == nil {
		// A claim isn't cut short: one cancelled after the database made it
		// would leave its messages waiting out the lease.
		batch, err := claim(context.WithoutCancel(ctx))
		if err != nil || len(batch) == 0 {
			return err
		}
		send(ctx, batch)
	}
	return nil
}

// handBack lets go of messages claimed and not begun, for another worker to
// send at once. The worker has been told to stop, so ctx has ended.
func handBack(
	ctx context.Context, release func(ctx context.Context, ids []uuid.UUID) error, ids []uuid.UUID,
) error {
	ctx, cancel := context.WithTimeout(database.ForEveryCompany(context.WithoutCancel(ctx)), handBackTimeout)
	defer cancel()
	return release(ctx, ids)
}

// kept is the body that is stored with a message that isn't queued: none of
// one that holds a secret. (Those queued lose theirs when they are sent.)
func kept(secret bool, body string) string {
	if secret {
		return "[redacted]"
	}
	return body
}

// cut is s, or its first n letters when it is longer.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	letters := []rune(s)
	return string(letters[:min(n, len(letters))])
}

// isDuplicate says whether a row wasn't stored because there is one like it.
func isDuplicate(err error) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pg.Code == uniqueViolation
}
