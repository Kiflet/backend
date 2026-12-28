package config

import "fmt"

// Where a kind of background work goes.
const (
	// Queue is through RabbitMQ, the default with it.
	Queue = "queue"
	// InProcess is through Postgres alone.
	InProcess = "inprocess"
)

// Queues is RabbitMQ, and which background work goes through it: each is
// Queue or InProcess, to switch one back (docs/migration.md, phase 5).
type Queues struct {
	// RabbitMQURL connects to RabbitMQ (amqp://user:password@host:5672/),
	// or to any node of a cluster, with a comma between their addresses.
	// Empty, the app works without it: positions are written at once, live
	// updates pass through Postgres, and no events are published.
	RabbitMQURL string
	// Tracking is GPS fixes: in process, they are written to the database at
	// once.
	Tracking string
	// Live is live updates: in process, Postgres's NOTIFY carries them.
	Live string
	// SMS, Mail and Webhooks go through notify.code, notify.sms, notify.email
	// and webhook.deliver; in process, each worker draws from Postgres.
	SMS      string
	Mail     string
	Webhooks string
	// Jobs is the timed jobs: queue has one scheduler (the leader) name them
	// on jobs.scheduled for any worker to run; in process, every scheduler
	// runs them all, taking turns on a lock.
	Jobs string
}

func loadQueues(c *Config) error {
	q := &c.Queues
	q.RabbitMQURL = text("RABBITMQ_URL", "")
	usual := InProcess
	if q.RabbitMQURL != "" {
		usual = Queue
	}
	for _, work := range []struct {
		name string
		goes *string
	}{
		{"WORKER_TRACKING", &q.Tracking}, {"WORKER_LIVE", &q.Live},
		{"WORKER_SMS", &q.SMS}, {"WORKER_MAIL", &q.Mail}, {"WORKER_WEBHOOKS", &q.Webhooks},
		{"WORKER_JOBS", &q.Jobs},
	} {
		*work.goes = text(work.name, usual)
		switch goes := *work.goes; {
		case goes == Queue && q.RabbitMQURL == "":
			return fmt.Errorf("%s=queue needs RABBITMQ_URL", work.name)
		case goes != Queue && goes != InProcess:
			return fmt.Errorf("%s must be queue or inprocess, not %q", work.name, goes)
		}
	}
	return nil
}
