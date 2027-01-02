// Package broker is Kiflet's connection to RabbitMQ (docs/architecture.md,
// section 6): the exchanges and queues, publishing with confirms, and
// consumers that acknowledge a message only once it has been handled.
//
// Every message is an Envelope. Delivery is at least once: a consumer may
// see a message twice, and each handler is idempotent (a unique key, or
// processed_messages). A handler that fails has its message tried again
// after its queue's delay, through a retry queue; after MaxAttempts it is
// parked in the queue's dead-letter queue for a person to look at.
package broker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/kiflet/backend/pkg/logger"
)

const (
	// dialTimeout is how long RabbitMQ may take to be there at the start, and
	// dialEvery how often it is tried.
	dialTimeout = time.Minute
	dialEvery   = 2 * time.Second
	// nodeTimeout is how long a node has to answer before the next is tried, or
	// the same again: a machine that is gone says nothing at all.
	nodeTimeout = 3 * time.Second
	// heartbeat is how often each side says that it is still there.
	heartbeat = 10 * time.Second
	// patience is how long a caller waits for a reconnection. Whoever publishes
	// has another way or tries again later, and may have a person waiting: the
	// reconnection goes on without them.
	patience = 500 * time.Millisecond
)

var (
	errClosed       = errors.New("rabbitmq: closed")
	errReconnecting = errors.New("rabbitmq: the connection is lost, and being made again")
)

// Broker is a connection to RabbitMQ that comes back by itself when it is
// lost.
type Broker struct {
	urls []string // the nodes of one cluster
	log  *slog.Logger

	mu     sync.Mutex
	conn   *amqp.Connection
	pub    *amqp.Channel // in confirm mode
	closed bool
	// again is the reconnection under way, if one is.
	again *reconnection
}

// reconnection is one try to connect again.
type reconnection struct {
	late chan struct{} // closed when patience for it has run out
	done chan struct{} // closed when it has ended
	err  error         // set by then
}

// Dial connects and declares the exchanges and queues. The address may be
// several, with commas between them: the nodes of a cluster, any of which
// will do.
func Dial(ctx context.Context, url string, log *slog.Logger) (*Broker, error) {
	b := &Broker{urls: addresses(url), log: log}
	if len(b.urls) == 0 {
		return nil, errors.New("rabbitmq: no address")
	}
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	for {
		err := b.connect()
		if err == nil {
			return b, nil
		}
		log.WarnContext(ctx, "rabbitmq not ready, retrying", logger.Err(err))
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("rabbitmq: %w", err)
		case <-time.After(dialEvery):
		}
	}
}

// addresses splits RABBITMQ_URL.
func addresses(list string) []string {
	var urls []string
	for u := range strings.SplitSeq(list, ",") {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	return urls
}

// open connects to a node, whichever answers first in an order of chance
// (so the connections spread over them), and declares the exchanges and
// queues there: a node cut off from the others takes a connection, but
// can't do that.
func (b *Broker) open(name string) (*amqp.Connection, *amqp.Channel, error) {
	cfg := amqp.Config{
		Heartbeat: heartbeat, Properties: amqp.Table{"connection_name": name},
		Dial: amqp.DefaultDial(nodeTimeout),
	}
	var errs []error
	for _, i := range rand.Perm(len(b.urls)) { //nolint:gosec // G404: only spreads the connections
		conn, err := amqp.DialConfig(b.urls[i], cfg)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		ch, err := conn.Channel()
		if err == nil {
			err = declare(ch)
		}
		if err == nil {
			return conn, ch, nil
		}
		conn.Close()
		errs = append(errs, err)
	}
	return nil, nil, errors.Join(errs...)
}

// connect makes the connection that messages are published on.
func (b *Broker) connect() error {
	conn, ch, err := b.open("kiflet")
	if err != nil {
		return err
	}
	if err := ch.Confirm(false); err != nil {
		conn.Close()
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		conn.Close()
		return errClosed
	}
	b.conn, b.pub = conn, ch
	return nil
}

// channel is the publishing channel. When it was lost, the first caller has
// it made again in the background, and callers wait for that for as long as
// their patience lasts from when it began: with RabbitMQ gone, they are told
// so at once.
func (b *Broker) channel() (*amqp.Channel, error) {
	ch, again, err := b.current()
	if again == nil {
		return ch, err
	}
	select {
	case <-again.done:
	case <-again.late:
		return nil, errReconnecting
	}
	if again.err != nil {
		return nil, fmt.Errorf("rabbitmq: %w", again.err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pub, nil
}

// current is the publishing channel, or the reconnection to wait for, which it
// starts if there is none.
func (b *Broker) current() (*amqp.Channel, *reconnection, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.closed:
		return nil, nil, errClosed
	case b.pub != nil && !b.pub.IsClosed():
		return b.pub, nil, nil
	case b.again != nil:
		return nil, b.again, nil
	}
	r := &reconnection{late: make(chan struct{}), done: make(chan struct{})}
	b.again = r
	time.AfterFunc(patience, func() { close(r.late) })
	go func() {
		r.err = b.connect()
		b.mu.Lock()
		b.again = nil
		b.mu.Unlock()
		close(r.done)
	}()
	return nil, r, nil
}

// aside is another channel on the publishing connection, for what may fail: a
// channel is closed by its first error.
func (b *Broker) aside() (*amqp.Channel, error) {
	if _, err := b.channel(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	conn := b.conn
	b.mu.Unlock()
	return conn.Channel()
}

// Ready says whether the publishing connection is open, for /readyz.
func (b *Broker) Ready() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil && !b.conn.IsClosed()
}

// Close closes the connection.
func (b *Broker) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.conn != nil {
		b.conn.Close()
	}
}

// lost is why a connection ended, as NotifyClose gives it: nothing for one that
// was closed on purpose.
func lost(why *amqp.Error) error {
	if why == nil {
		return errors.New("connection closed")
	}
	return fmt.Errorf("connection closed: %w", why)
}
