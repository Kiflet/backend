package app

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/kiflet/backend/internal/modules/messaging"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/pkg/broker"
)

// Every kind of message the processes send each other, as releases before
// the rewrite wrote it (docs/rewrite.md, section 8). While a new release
// starts, the old one's processes still run, so each reads the other's: a
// type may be renamed or moved, but its examples here never change. A new
// field is one an older process passes over: it gets an example of its own.
func TestMessagesStayTheSame(t *testing.T) {
	for _, c := range []struct {
		name string
		into any
		text string
	}{
		{"the envelope of every message", new(broker.Envelope), `{
			"id": "5b0c4f0e-6d5a-4c1b-9d53-0d7f0a2f4c11", "type": "shipment.status_changed", "version": 1,
			"tenant_id": "8f14e45f-ceea-467f-a5b5-2f2f3b1a7c10", "occurred_at": "2026-12-27T08:15:30.123456Z",
			"trace_id": "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01", "payload": {"any": "thing"}}`},
		{"an envelope that names no company or trace", new(broker.Envelope), `{
			"id": "5b0c4f0e-6d5a-4c1b-9d53-0d7f0a2f4c11", "type": "jobs.scheduled", "version": 1,
			"occurred_at": "2026-12-27T08:15:30Z", "payload": {"job": "alerts"}}`},
		{"tracking.positions", new(tracking.Batch), `{
			"tenant_id": "8f14e45f-ceea-467f-a5b5-2f2f3b1a7c10", "driver_id": "c9f0f895-fb98-4b91-99f5-1fd0297e236d",
			"driver_name": "Abebe Kebede", "device_id": "phone-1", "pings": [
				{"client_id": "p1", "shipment_id": "45c48cce-2e2d-4fbd-aa1a-fc51c7c6ad26", "lat": 9.0054, "lng": 38.7636,
					"accuracy": 12.5, "speed": 16.7, "heading": 92, "battery": 81, "recorded_at": "2026-12-27T08:15:00Z"},
				{"client_id": "p2", "shipment_id": "45c48cce-2e2d-4fbd-aa1a-fc51c7c6ad26", "lat": 8.98, "lng": 38.79, "recorded_at": "2026-12-27T08:16:00Z"}]}`},
		{"notify.sms, notify.code, notify.email and webhook.deliver", new(workMessage), `{
			"ids": ["45c48cce-2e2d-4fbd-aa1a-fc51c7c6ad26", "d3d94468-02a4-4259-b55d-38e6d163e820"]}`},
		{"jobs.scheduled", new(jobMessage), `{"job": "alerts"}`},
		{"shipment.status_changed", new(shipments.Changed), `{
			"shipment_id": "45c48cce-2e2d-4fbd-aa1a-fc51c7c6ad26", "tracking_number": "ET-20261227-7K3M9QX2PA",
			"status": "delayed", "type": "status_changed", "from_status": "in_transit", "to_status": "delayed",
			"reason": "traffic", "driver_id": "c9f0f895-fb98-4b91-99f5-1fd0297e236d",
			"actor_id": "c9f0f895-fb98-4b91-99f5-1fd0297e236d", "source": "app", "lat": 9.0054, "lng": 38.7636,
			"occurred_at": "2026-12-27T08:15:00Z", "load_driver_id": "c9f0f895-fb98-4b91-99f5-1fd0297e236d"}`},
		{"shipment.edited, and given to another driver", new(shipments.Changed), `{
			"shipment_id": "45c48cce-2e2d-4fbd-aa1a-fc51c7c6ad26", "tracking_number": "ET-20261227-7K3M9QX2PA",
			"status": "assigned", "type": "edited", "source": "dashboard", "occurred_at": "2026-12-27T08:15:00Z",
			"load_driver_id": "c9f0f895-fb98-4b91-99f5-1fd0297e236d", "previous_driver_id": "d3d94468-02a4-4259-b55d-38e6d163e820",
			"new_driver": true, "visible_to_driver": true, "fields": ["destination_city", "eta"]}`},
		{"broadcast.sent", new(messaging.Broadcast), `{
			"broadcast_id": "6512bd43-d9ca-46e0-a990-0a82652dca04", "sender_id": "8f14e45f-ceea-467f-a5b5-2f2f3b1a7c10",
			"driver_ids": ["c9f0f895-fb98-4b91-99f5-1fd0297e236d"]}`},
		{"a live update, through Postgres", new(liveNote), `{
			"t": "8f14e45f-ceea-467f-a5b5-2f2f3b1a7c10", "m": {"type": "shipment", "data": {"id": "45c48cce-2e2d-4fbd-aa1a-fc51c7c6ad26"}}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			dec := json.NewDecoder(bytes.NewReader([]byte(c.text)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(c.into); err != nil {
				t.Fatalf("an old message can't be read: %v", err)
			}
			got, err := json.Marshal(c.into)
			if err != nil {
				t.Fatal(err)
			}
			var want bytes.Buffer
			if err := json.Compact(&want, []byte(c.text)); err != nil {
				t.Fatal(err)
			}
			if string(got) != want.String() {
				t.Errorf("written now:\n%s\nwant, as before:\n%s", got, want.String())
			}
		})
	}
}
