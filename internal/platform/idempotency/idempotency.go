// Package idempotency keeps the first answer to each request sent with an
// Idempotency-Key (docs/architecture.md, section 11, "Conventions"): a create
// runs once for each company, caller and key for 24 hours, and a request sent
// again gets the first answer. It owns idempotency_keys.
package idempotency

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/idempotency/store"
)

const (
	// keep is how long a key is remembered.
	keep = 24 * time.Hour
	// abandon is when a claim whose request never finished, because the
	// process died, is given up: far past any request's time limit.
	abandon = 5 * time.Minute
	maxKey  = 255
)

var (
	// ErrReused is a key sent again with another request.
	ErrReused = apperror.Invalid("Idempotency-Key",
		"This key was already used for a different request. Use a new key for a new request.")
	// ErrInFlight is a request sent again while the first with its key is
	// still running.
	ErrInFlight = apperror.Conflict("A request with this key is still being processed. Try again in a moment.")
)

// Request is a request sent with a key: who sent it (the person or the API
// key), and a hash of what was sent (Hash).
type Request struct {
	TenantID, CallerID uuid.UUID
	Key                string
	Hash               [sha256.Size]byte
}

// Response is the answer kept for a key.
type Response struct {
	Status      int
	ContentType string
	Body        []byte
	// Headers are the others sent again with it (Location, ETag).
	Headers map[string]string
}

// Hash is what identifies a request for its key: the method, the path and
// the body.
func Hash(method, path string, body []byte) [sha256.Size]byte {
	return sha256.Sum256(append([]byte(strings.ToUpper(method)+" "+path+"\n"), body...))
}

// Keys are the keys of every company, on Postgres.
type Keys struct {
	q   *store.Queries
	now func() time.Time
}

// New makes them, on conn (the pool); now is the clock.
func New(conn database.Conn, now func() time.Time) *Keys { return &Keys{q: store.New(conn), now: now} }

// Begin claims the request's key. It returns nil when the request should
// run, and then Finish or Release must follow; the first answer when the
// request was sent before; ErrReused when the key came with another request;
// and ErrInFlight while the first is running.
func (k *Keys) Begin(ctx context.Context, r Request) (*Response, error) {
	if r.Key == "" || len(r.Key) > maxKey {
		return nil, apperror.Invalid("Idempotency-Key", "An Idempotency-Key is 1 to 255 characters.")
	}
	now := k.now()
	claimed, err := k.q.ClaimIdempotencyKey(ctx, store.ClaimIdempotencyKeyParams{
		TenantID: r.TenantID, CallerID: r.CallerID, Key: r.Key, RequestHash: r.Hash[:],
		ExpiredBefore: now.Add(-keep), AbandonedBefore: now.Add(-abandon),
	})
	if err != nil {
		return nil, fmt.Errorf("claim an idempotency key: %w", err)
	}
	if claimed == 1 {
		return nil, nil
	}
	first, err := k.q.GetIdempotencyKey(ctx, store.GetIdempotencyKeyParams{
		TenantID: r.TenantID, CallerID: r.CallerID, Key: r.Key,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// Pruned between the two queries: run it.
		return k.Begin(ctx, r)
	case err != nil:
		return nil, fmt.Errorf("read an idempotency key: %w", err)
	case !bytes.Equal(first.RequestHash, r.Hash[:]):
		return nil, ErrReused
	case first.ResponseStatus == nil:
		return nil, ErrInFlight
	}
	answer := &Response{Status: int(*first.ResponseStatus), ContentType: first.ResponseType, Body: first.ResponseBody}
	if err := json.Unmarshal(first.ResponseHeaders, &answer.Headers); err != nil {
		return nil, fmt.Errorf("the headers kept with an idempotency key: %w", err)
	}
	return answer, nil
}

// Finish keeps the answer to a request Begin let run.
func (k *Keys) Finish(ctx context.Context, r Request, answer Response) error {
	headers, err := json.Marshal(answer.Headers)
	if err != nil {
		return err
	}
	return k.q.SaveIdempotentResponse(ctx, store.SaveIdempotentResponseParams{
		TenantID: r.TenantID, CallerID: r.CallerID, Key: r.Key, RequestHash: r.Hash[:],
		ResponseStatus: new(int16(answer.Status)), ResponseType: &answer.ContentType, ResponseBody: answer.Body,
		ResponseHeaders: headers,
	})
}

// Release gives back the key of a request that didn't succeed, so that
// sending it again runs it instead of repeating the failure.
func (k *Keys) Release(ctx context.Context, r Request) error {
	return k.q.ReleaseIdempotencyKey(ctx, store.ReleaseIdempotencyKeyParams{
		TenantID: r.TenantID, CallerID: r.CallerID, Key: r.Key, RequestHash: r.Hash[:],
	})
}

// Prune forgets the keys past their time.
func (k *Keys) Prune(ctx context.Context) error {
	return k.q.DeleteOldIdempotencyKeys(ctx, k.now().Add(-keep))
}
