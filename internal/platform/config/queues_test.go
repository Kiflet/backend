package config

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestQueues: work goes through RabbitMQ when there is one, unless a setting
// switches it back, and never without one.
func TestQueues(t *testing.T) {
	t.Setenv("APP_SECRET_FILE", filepath.Join(t.TempDir(), "secret"))
	for _, tc := range []struct {
		name, url, sms string
		want           Queues
		refused        string
	}{
		{
			name: "without RabbitMQ",
			want: Queues{Tracking: InProcess, Live: InProcess, SMS: InProcess, Mail: InProcess, Webhooks: InProcess, Jobs: InProcess},
		},
		{
			name: "with it", url: "amqp://rabbit",
			want: Queues{RabbitMQURL: "amqp://rabbit", Tracking: Queue, Live: Queue, SMS: Queue, Mail: Queue, Webhooks: Queue, Jobs: Queue},
		},
		{
			name: "one switched back", url: "amqp://rabbit", sms: InProcess,
			want: Queues{RabbitMQURL: "amqp://rabbit", Tracking: Queue, Live: Queue, SMS: InProcess, Mail: Queue, Webhooks: Queue, Jobs: Queue},
		},
		{name: "a queue without RabbitMQ", sms: Queue, refused: "WORKER_SMS=queue needs RABBITMQ_URL"},
		{name: "neither", url: "amqp://rabbit", sms: "kafka", refused: "WORKER_SMS must be queue or inprocess"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("RABBITMQ_URL", tc.url)
			t.Setenv("WORKER_SMS", tc.sms)
			c, err := Load()
			if tc.refused != "" {
				if err == nil || !strings.Contains(err.Error(), tc.refused) {
					t.Fatalf("error %v, want %q", err, tc.refused)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Queues != tc.want {
				t.Errorf("queues %+v, want %+v", c.Queues, tc.want)
			}
		})
	}
}
