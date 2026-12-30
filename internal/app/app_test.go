package app

import (
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/pkg/broker"
	"github.com/kiflet/backend/pkg/logger"
	"github.com/kiflet/backend/pkg/websocket"
)

// TestRefuseStandIns: production doesn't start with a provider that would
// send nothing or take no money, unless it is told it is a demo.
func TestRefuseStandIns(t *testing.T) {
	stand := config.Config{SMS: config.SMS{Provider: config.Mock}, Payments: config.Payments{Provider: config.Mock}}
	for _, tc := range []struct {
		name    string
		cfg     config.Config
		change  func(*config.Config)
		refused string
	}{
		{name: "development", cfg: stand},
		{
			name: "production", cfg: stand, refused: "SMS, payments would be stand-ins",
			change: func(c *config.Config) { c.Environment = "production" },
		},
		{
			name: "a demo", cfg: stand,
			change: func(c *config.Config) { c.Environment, c.AllowMockProviders = "production", true },
		},
		{name: "real providers", change: func(c *config.Config) { c.Environment = "production" }},
		{
			name: "the sandbox", refused: "SANDBOX_URL is set",
			change: func(c *config.Config) { c.Environment, c.SandboxURL = "production", "http://sandbox" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			if tc.change != nil {
				tc.change(&cfg)
			}
			err := refuseStandIns(&cfg)
			switch {
			case tc.refused == "" && err != nil:
				t.Errorf("refused: %v", err)
			case tc.refused != "" && (err == nil || !strings.Contains(err.Error(), tc.refused)):
				t.Errorf("error %v, want %q", err, tc.refused)
			}
		})
	}
}

// TestLoops: a process does the work of its roles, and no other's.
func TestLoops(t *testing.T) {
	inProcess := config.Queues{
		Tracking: config.InProcess, Live: config.InProcess, SMS: config.InProcess,
		Mail: config.InProcess, Webhooks: config.InProcess, Jobs: config.InProcess,
	}
	onRabbitMQ := config.Queues{
		Tracking: config.Queue, Live: config.Queue, SMS: config.Queue,
		Mail: config.Queue, Webhooks: config.Queue, Jobs: config.Queue,
	}
	const (
		live      = 1 // passing live updates on
		positions = 1 // storing the fixes RabbitMQ couldn't take
		senders   = 4 // texts, email, webhooks, and what wakes them
		consumers = 6 // tracking.ingest, four senders' queues, jobs.scheduled
		scheduler = 1
		relay     = 1
	)
	for _, tc := range []struct {
		name, roles string
		queues      config.Queues
		noJobs      bool
		want        int
	}{
		{"everything, without RabbitMQ", "all", inProcess, false, live + positions + senders + scheduler},
		{"everything, with it", "all", onRabbitMQ, false, live + positions + senders + consumers + scheduler + relay},
		{"web", "web", onRabbitMQ, false, live + positions},
		{"worker", "worker", onRabbitMQ, false, positions + senders + consumers},
		{"worker, without RabbitMQ", "worker", inProcess, false, positions + senders},
		{"scheduler", "scheduler", onRabbitMQ, false, scheduler},
		{"no timed jobs", "scheduler", inProcess, true, 0},
		{"relay", "relay", onRabbitMQ, false, relay},
		{"relay, with nothing to relay to", "relay", inProcess, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			roles, err := config.ParseRoles(tc.roles)
			if err != nil {
				t.Fatal(err)
			}
			conns := &connections{}
			if tc.queues == onRabbitMQ {
				conns.broker = &broker.Broker{}
			}
			w := workers{
				cfg: &config.Config{Roles: roles, Queues: tc.queues}, conns: conns,
				live:   newLive(tc.queues, conns, websocket.NewHub(logger.Discard()), logger.Discard()),
				queues: newQueues(tc.queues, conns.broker),
				svc:    &service.Services{}, noJobs: tc.noJobs, log: logger.Discard(),
			}
			if got := len(w.loops()); got != tc.want {
				t.Errorf("%d loops, want %d", got, tc.want)
			}
		})
	}
}
