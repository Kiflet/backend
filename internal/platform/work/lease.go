package work

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/database"
)

// handBackTimeout is how long a worker told to stop has to hand back what it hasn't
// begun.
const handBackTimeout = 5 * time.Second

// SendDue claims and sends what is due, a batch at a time, until nothing is. send stops
// when ctx ends.
func SendDue[M any](
	ctx context.Context, claim func(ctx context.Context) ([]M, error), send func(ctx context.Context, batch []M),
) error {
	for ctx.Err() == nil {
		// A claim isn't cut short: one cancelled after the database made it
		// would leave its rows waiting out the lease.
		batch, err := claim(context.WithoutCancel(ctx))
		if err != nil || len(batch) == 0 {
			return err
		}
		send(ctx, batch)
	}
	return nil
}

// HandBack lets go of rows claimed and not begun, for another worker to send at once. The
// worker has been told to stop, so ctx has ended.
func HandBack(
	ctx context.Context, release func(ctx context.Context, ids []uuid.UUID) error, ids []uuid.UUID,
) error {
	ctx, cancel := context.WithTimeout(database.ForEveryCompany(context.WithoutCancel(ctx)), handBackTimeout)
	defer cancel()
	return release(ctx, ids)
}
