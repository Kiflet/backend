// Package app is the notify module's use cases: texts (Texts, LoadTexts and
// Inbox), email (Emails) and pushes to drivers' phones (Pushes).
package app

import (
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
)

// Texts and email wait in tables of their own, written in the transaction of
// the change they are about, and are claimed from there a batch at a time. A
// claim is a lease: what a worker that died was sending goes again when it
// ends.

const (
	// claimBatch is how many messages a worker claims at once.
	claimBatch = 20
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

// kept is the body that is stored with a message that isn't queued: none of
// one that holds a secret. (Those queued lose theirs when they are sent.)
func kept(secret bool, body string) string {
	if secret {
		return "[redacted]"
	}
	return body
}

// isDuplicate says whether a row wasn't stored because there is one like it.
func isDuplicate(err error) bool {
	pg, ok := errors.AsType[*pgconn.PgError](err)
	return ok && pg.Code == uniqueViolation
}
