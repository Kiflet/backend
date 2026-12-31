package broker

import (
	"fmt"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// The exchanges.
const (
	// Events is what happened (shipment.status_changed), to whoever listens.
	Events = "kiflet.events"
	// Commands is work for one kind of worker (tracking.positions).
	Commands = "kiflet.commands"
	// Jobs is the scheduler's timed work.
	Jobs = "kiflet.jobs"
	// Live is updates for open dashboards, best-effort.
	Live = "kiflet.live"
)

// Queue is a durable queue with its bindings and its retry policy.
type Queue struct {
	Name     string
	Bindings []Binding
	// RetryAfter is how long a failed message waits before it is tried
	// again; MaxAttempts how many tries it gets before it is parked.
	RetryAfter  time.Duration
	MaxAttempts int
}

// Binding routes an exchange's messages to a queue.
type Binding struct{ Exchange, Key string }

// retry is where a queue's failed messages wait for their next try, and dead
// where those that have had their last are parked.
func (q Queue) retry() string { return q.Name + ".retry" }
func (q Queue) dead() string  { return q.Name + ".dead" }

// Topology is the queues of docs/architecture.md section 6 that exist so
// far. A queue is declared by every process, consumer or not, so that a
// message published before its consumer first starts is kept.
var Topology = []Queue{
	{
		Name: "tracking.ingest", Bindings: []Binding{{Commands, "tracking.positions"}},
		// Five minutes in all: the database may be away longer than a
		// moment, and what is parked waits for a person.
		RetryAfter: 10 * time.Second, MaxAttempts: 30,
	},
	// The senders. A message names rows in Postgres, which keep their own
	// retry schedule: these retries are for the database being away.
	{
		// Codes and passwords, which someone is waiting for.
		Name: "notify.code", Bindings: []Binding{{Commands, "notify.code"}},
		RetryAfter: 10 * time.Second, MaxAttempts: 5,
	},
	{
		Name: "notify.sms", Bindings: []Binding{{Commands, "notify.sms"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 5,
	},
	{
		Name: "notify.email", Bindings: []Binding{{Commands, "notify.email"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 5,
	},
	{
		// The events drivers are notified of (internal/modules/notify): the
		// first consumer of kiflet.events. It gives up by itself, so none
		// is parked: a push that is late is no longer news.
		Name: "notify.push", Bindings: []Binding{{Events, "shipment.*"}, {Events, "broadcast.sent"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 4,
	},
	{
		Name: "webhook.deliver", Bindings: []Binding{{Commands, "webhook.deliver"}},
		RetryAfter: 30 * time.Second, MaxAttempts: 5,
	},
	// The timed jobs, named by the scheduler as they fall due. A job that
	// fails is recorded and runs at its next turn, so there is no retry.
	{
		Name: "jobs.scheduled", Bindings: []Binding{{Jobs, "jobs.scheduled"}},
		RetryAfter: time.Minute, MaxAttempts: 1,
	},
}

func lookup(name string) (Queue, bool) {
	for _, q := range Topology {
		if q.Name == name {
			return q, true
		}
	}
	return Queue{}, false
}

// declare makes the exchanges and queues; declaring what exists with the
// same settings changes nothing.
func declare(ch *amqp.Channel) error {
	for name, kind := range map[string]string{
		Events: amqp.ExchangeTopic, Commands: amqp.ExchangeDirect, Jobs: amqp.ExchangeDirect, Live: amqp.ExchangeTopic,
	} {
		if err := ch.ExchangeDeclare(name, kind, true, false, false, false, nil); err != nil {
			return fmt.Errorf("exchange %s: %w", name, err)
		}
	}
	for _, q := range Topology {
		if err := q.declare(ch); err != nil {
			return err
		}
	}
	return nil
}

// declare makes a queue with the two behind it, and binds it. Failed messages
// go to the retry queue, which hands them back after the delay.
func (q Queue) declare(ch *amqp.Channel) error {
	for name, settings := range map[string]amqp.Table{
		q.Name: {
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": q.retry(),
		},
		q.retry(): {
			"x-message-ttl":             q.RetryAfter.Milliseconds(),
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": q.Name,
		},
		q.dead(): {},
	} {
		settings[amqp.QueueTypeArg] = amqp.QueueTypeQuorum
		if _, err := ch.QueueDeclare(name, true, false, false, false, settings); err != nil {
			return fmt.Errorf("queue %s: %w", name, err)
		}
	}
	for _, from := range q.Bindings {
		if err := ch.QueueBind(q.Name, from.Key, from.Exchange, false, nil); err != nil {
			return fmt.Errorf("bind %s: %w", q.Name, err)
		}
	}
	return nil
}
