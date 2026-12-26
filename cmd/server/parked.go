package main

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/rs/zerolog"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/pkg/broker"
)

// parked is `kiflet parked`: how many messages each queue has parked after
// their last attempt (docs/deploy.md, "Parked messages"), and with `retry
// <queue>`, putting a queue's back to be tried again. Why each was parked
// is in the worker's log, "message parked after its last attempt".
func parked(ctx context.Context, cfg *config.Config, log zerolog.Logger, args []string, out io.Writer) error {
	if len(args) != 0 && (len(args) != 2 || args[0] != "retry") {
		return errors.New("usage: parked, or parked retry <queue>")
	}
	if cfg.RabbitMQURL == "" {
		return errors.New("parked: RABBITMQ_URL isn't set, so nothing goes through RabbitMQ")
	}
	b, err := broker.Dial(ctx, cfg.RabbitMQURL, log)
	if err != nil {
		return err
	}
	defer b.Close()
	if len(args) == 2 {
		n, err := b.RetryParked(ctx, args[1])
		_, _ = fmt.Fprintf(out, "%s: %d put back\n", args[1], n)
		return err
	}
	for _, q := range broker.Topology {
		n, err := b.Parked(ctx, q.Name)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(out, "%-18s %d parked\n", q.Name, n)
	}
	return nil
}
