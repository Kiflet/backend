package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/work"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/retry"
)

// workListener wakes this worker's senders when a process without them
// queues a text, an email or a webhook (work.Channel). Missed
// wake-ups cost only time: each sender also looks every few seconds.
type workListener struct {
	direct *database.Direct
	work   *work.Handoff
	log    *slog.Logger
}

func (w *workListener) Run(ctx context.Context) {
	retry.Keep(ctx, w.listen, func(err error, wait time.Duration) {
		w.log.WarnContext(ctx, "work wake-ups: listener lost", logger.Err(err), slog.Duration("retry_in", wait))
	})
}

func (w *workListener) listen(ctx context.Context) error {
	conn, err := w.direct.Open(ctx)
	if err != nil {
		return err
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(ctx, "LISTEN "+work.Channel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		w.work.WakeHere(work.Kind(n.Payload))
	}
}
