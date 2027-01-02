package broker

import (
	"context"
	"errors"
	"fmt"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Waiting is how many messages wait in a queue, not yet handed to a
// consumer.
func (b *Broker) Waiting(ctx context.Context, queue string) (int, error) {
	ch, err := b.aside()
	if err != nil {
		return 0, err
	}
	defer ch.Close()
	q, err := ch.QueueDeclarePassive(queue, true, false, false, false, nil)
	if err != nil {
		return 0, err
	}
	return q.Messages, ctx.Err()
}

// Parked is how many of a queue's messages are parked after their last
// attempt. They are only counted: reading one and handing it back counts
// as a delivery, and RabbitMQ drops a message delivered too often.
func (b *Broker) Parked(ctx context.Context, queue string) (int, error) {
	q, ok := lookup(queue)
	if !ok {
		return 0, fmt.Errorf("rabbitmq: no queue named %q", queue)
	}
	return b.Waiting(ctx, q.dead())
}

// RetryParked puts a queue's parked messages back on it, each with all its
// attempts again, and says how many. Each is confirmed on its queue before
// it leaves the parked ones: stopped halfway, one may be on both, and
// handlers ignore repeats. Only what is parked at the start is put back, so
// messages that fail again at once don't go round for ever.
func (b *Broker) RetryParked(ctx context.Context, queue string) (int, error) {
	waiting, err := b.Parked(ctx, queue)
	if err != nil {
		return 0, err
	}
	ch, err := b.aside()
	if err != nil {
		return 0, err
	}
	defer ch.Close()
	if err := ch.Confirm(false); err != nil {
		return 0, err
	}
	q := Queue{Name: queue}
	for n := range waiting {
		if found, err := q.retryOne(ctx, ch); err != nil || !found {
			return n, err
		}
	}
	return waiting, nil
}

// retryOne puts the first of a queue's parked messages back on it, and says whether
// there was one.
func (q Queue) retryOne(ctx context.Context, ch *amqp.Channel) (found bool, err error) {
	d, found, err := ch.Get(q.dead(), false)
	if err != nil || !found {
		return false, err
	}
	// Without its headers, which count its attempts.
	c, err := ch.PublishWithDeferredConfirmWithContext(ctx, "", q.Name, false, false, again(d, nil))
	if err != nil {
		return false, fmt.Errorf("rabbitmq: publish: %w", err)
	}
	if err := confirmed(ctx, c); err != nil {
		return false, errors.Join(errors.New("a message is still parked"), err)
	}
	return true, d.Ack(false)
}
