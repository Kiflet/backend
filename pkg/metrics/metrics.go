// Package metrics holds what the server exports at /metrics for Prometheus.
// Labels stay bounded: route patterns rather than paths, and no company or
// user IDs, which belong in the product's own reports.
package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

var (
	// HTTPRequests counts what was answered.
	HTTPRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_http_requests_total",
		Help: "HTTP requests by route pattern, method and status code.",
	}, []string{"route", "method", "status"})

	// HTTPDuration is how long the answers took.
	HTTPDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "kiflet_http_request_duration_seconds",
		Help:    "Time to answer an HTTP request, by route pattern and method.",
		Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10},
	}, []string{"route", "method"})

	// HTTPInFlight is how many are being answered.
	HTTPInFlight = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_http_requests_in_flight",
		Help: "HTTP requests being answered now.",
	})
)

var (
	// SyncChanges counts what driver apps send: kind is status, pod or
	// message; result is applied, refused (the office's decision stands)
	// or retry (a server error the app will send again).
	SyncChanges = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_sync_changes_total",
		Help: "Changes sent by the driver app, by kind and result.",
	}, []string{"kind", "result"})

	// SyncLocations counts the positions that phones sent.
	SyncLocations = promauto.NewCounter(prometheus.CounterOpts{
		Name: "kiflet_sync_locations_total",
		Help: "GPS points stored from the driver app.",
	})
)

var (
	// Messages counts attempts to hand a text or email to its provider:
	// result is sent, retry (it will be tried again), failed (given up) or
	// skipped (opted out, or no provider).
	Messages = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_messages_total",
		Help: "Texts and emails handed to a provider, by channel, provider and result.",
	}, []string{"channel", "provider", "result"})

	// SMSDeliveries counts the provider's delivery reports for texts it
	// accepted: result is delivered or undelivered.
	SMSDeliveries = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_sms_delivery_reports_total",
		Help: "Delivery reports from the SMS provider, by provider and result.",
	}, []string{"provider", "result"})

	// OutboxWaiting is how many texts and emails wait, and OutboxOldest for how
	// long the first of them has.
	OutboxWaiting = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kiflet_outbox_waiting",
		Help: "Texts and emails waiting to be sent, by channel. Set by the server running the jobs.",
	}, []string{"channel"})

	// OutboxOldest is OutboxWaiting's age.
	OutboxOldest = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kiflet_outbox_oldest_seconds",
		Help: "Age of the oldest text or email waiting to be sent, by channel.",
	}, []string{"channel"})
)

// RabbitMQ (docs/architecture.md, section 14): what is published, what
// consumers make of it, and how far the event outbox lags.
var (
	// BrokerPublished counts the messages that RabbitMQ holds for certain.
	BrokerPublished = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_broker_published_total",
		Help: "Messages published to RabbitMQ and confirmed, by exchange.",
	}, []string{"exchange"})

	// BrokerConsumed counts what became of those taken from its queues.
	BrokerConsumed = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_broker_consumed_total",
		Help: "Messages taken from a RabbitMQ queue, by queue and result: ok, retry or parked.",
	}, []string{"queue", "result"})

	// EventOutboxWaiting is how many events wait for RabbitMQ, and
	// EventOutboxOldest for how long the first of them has.
	EventOutboxWaiting = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_event_outbox_waiting",
		Help: "Events written and not yet published to RabbitMQ.",
	})

	// EventOutboxOldest is EventOutboxWaiting's age.
	EventOutboxOldest = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_event_outbox_oldest_seconds",
		Help: "Age of the oldest event not yet published to RabbitMQ: the outbox's lag.",
	})

	// LimitsLocal is 1 while a request limit is counted per instance,
	// Redis not answering.
	LimitsLocal = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kiflet_limits_local",
		Help: "1 while a request limit is counted by each instance alone, Redis not answering; by limit.",
	}, []string{"limit"})

	// PositionsQueued counts GPS fixes handed to RabbitMQ for the tracking
	// workers, and those that went to the database directly because it couldn't
	// take them.
	PositionsQueued = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_positions_queued_total",
		Help: "GPS fixes accepted from phones, by path: queue (RabbitMQ) or direct " +
			"(the database, RabbitMQ being away).",
	}, []string{"path"})
)

// VerificationBudgetUsed is how much of the day's budget of verification
// codes has been texted. Sign-up and lookup codes go to any number, so the
// budget is what stops a script running up the SMS bill.
var VerificationBudgetUsed = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "kiflet_verification_budget_used_ratio",
	Help: "Share of the daily budget of verification codes texted in the last 24 hours.",
})

// The database, as the jobs last saw it, and the backups.
var (
	// DatabaseConnections is how close every process together is to the limit.
	DatabaseConnections = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_database_connections_ratio",
		Help: "Share of the connections Postgres allows (max_connections) that are open, by every process.",
	})

	// DatabaseCopiesMissing is how many copies there should be and aren't.
	DatabaseCopiesMissing = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_database_copies_missing",
		Help: "Copies of the database that DATABASE_DIRECT_URL names and that aren't following the main one.",
	})

	// DatabaseCopyLag is what would be lost if the main one were.
	DatabaseCopyLag = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_database_copy_lag_seconds",
		Help: "How long after the main database the copy furthest behind has a change.",
	})

	// CopyReads counts the reads that may miss the last seconds, by which database
	// answered: copy or main.
	CopyReads = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_database_copy_reads_total",
		Help: "Reads for reports and exports, by the database that answered: its copy, " +
			"or the main one when there is no copy or it is behind.",
	}, []string{"database"})

	// BackupLastSuccess is when the last backup was off the machine.
	BackupLastSuccess = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "kiflet_backup_last_success_timestamp_seconds",
		Help: "When scripts/backup.sh last finished, the copy off the machine included; 0 if it never has.",
	})
)

var poolOnce sync.Once

// WatchPool exports kiflet_database_pool_used_ratio, read from used() at
// each scrape: the share of this process's own connections (DB_MAX_CONNS)
// in use. Only the first call counts.
func WatchPool(used func() float64) {
	poolOnce.Do(func() {
		prometheus.MustRegister(prometheus.NewGaugeFunc(prometheus.GaugeOpts{
			Name: "kiflet_database_pool_used_ratio",
			Help: "Share of the database connections this process may open (DB_MAX_CONNS) that are in use.",
		}, used))
	})
}

var diskOnce sync.Once

// WatchDisk exports kiflet_disk_free_ratio, read from free() at each
// scrape: the share of the disk holding uploads that is free. Only the
// first call counts; a server with no disk to watch (S3 storage) doesn't
// call it, and the metric is then absent.
func WatchDisk(free func() float64) {
	diskOnce.Do(func() { prometheus.MustRegister(diskFreeRatio(free)) })
}

func diskFreeRatio(free func() float64) prometheus.GaugeFunc {
	return prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Name: "kiflet_disk_free_ratio",
		Help: "Share of the disk holding uploads that is free.",
	}, free)
}

// WebSocketConnections is how many dashboards are open.
var WebSocketConnections = promauto.NewGauge(prometheus.GaugeOpts{
	Name: "kiflet_websocket_connections",
	Help: "Dashboard live-update connections open on this server.",
})

// The background jobs are labelled name, not job: Prometheus keeps job for
// the scrape target.
var (
	// JobDuration is how long the jobs took.
	JobDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "kiflet_job_duration_seconds",
		Help:    "Time a background job took, by job.",
		Buckets: []float64{0.01, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300},
	}, []string{"name"})

	// JobFailures counts the runs that failed.
	JobFailures = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "kiflet_job_failures_total",
		Help: "Background job runs that ended in an error, by job.",
	}, []string{"name"})

	// JobLastSuccess is when each last went well.
	JobLastSuccess = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "kiflet_job_last_success_timestamp_seconds",
		Help: "When each background job last finished without an error.",
	}, []string{"name"})
)
