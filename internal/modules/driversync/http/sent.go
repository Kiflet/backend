package http

import (
	"cmp"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync/app"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tracking"
	"github.com/kiflet/backend/internal/platform/api"
)

// sentOf is what a phone sent, from the request.
func sentOf(n noted, r api.SyncRequest) app.Sent {
	from := n.from
	from.Version = cmp.Or(from.Version, r.AppVersion)
	s := app.Sent{
		Arrived: n.arrived, PhoneTime: r.DeviceTime, Since: r.Since,
		Phone: domain.Device{
			ID: r.DeviceId, App: from, Battery: r.Battery, PowerSaving: r.PowerSaving,
			TrackingPaused: r.TrackingPaused, Pending: r.Pending, StorageKB: r.StorageKb,
		},
		Statuses:   make([]app.SentStatus, len(r.Statuses)),
		Deliveries: make([]proof.Recorded, len(r.Pods)),
		Messages:   make([]app.SentMessage, len(r.Messages)),
		Fixes:      make([]tracking.Fix, len(r.Locations)),
	}
	if r.Device != nil {
		s.Phone.Health = healthOf(*r.Device)
	}
	if c := r.Settings; c != nil {
		s.Settings = &fleet.AppSettings{
			Language: (*string)(c.Language), BatterySaver: c.BatterySaver, Vibrate: c.Vibrate,
		}
	}
	for i, st := range r.Statuses {
		s.Statuses[i] = app.SentStatus{Load: loadID(st.ShipmentId), StatusChange: shipments.StatusChange{
			Status: st.Status, Reason: st.Reason, Note: st.Note, Lat: st.Lat, Lng: st.Lng,
			At: st.RecordedAt, ClientID: st.ClientId,
		}}
	}
	for i, d := range r.Pods {
		s.Deliveries[i] = deliveryOf(d)
	}
	for i, m := range r.Messages {
		s.Messages[i] = app.SentMessage{
			Load: loadID(m.ShipmentId), ClientID: m.ClientId, Text: m.Text, At: m.RecordedAt,
		}
	}
	for i, l := range r.Locations {
		s.Fixes[i] = tracking.Fix{
			ClientID: l.ClientId, ShipmentID: loadID(l.ShipmentId), Lat: l.Lat, Lng: l.Lng,
			Accuracy: l.Accuracy, Speed: l.Speed, Heading: l.Heading, Battery: l.Battery, RecordedAt: l.RecordedAt,
		}
	}
	return s
}

func deliveryOf(d api.SyncPOD) proof.Recorded {
	said := proof.Recorded{
		Load: loadID(d.ShipmentId), ClientID: d.ClientId, At: d.RecordedAt,
		ReceivedBy: d.RecipientName, ReceivedByPhone: d.RecipientPhone, Notes: d.Notes,
		Lat: d.Lat, Lng: d.Lng, AwayBecause: d.LocationReason, Signature: d.Signature, Photos: d.Photos,
	}
	if d.SignatureFile != nil {
		said.SignatureFile = new(fileOf(*d.SignatureFile))
	}
	for _, f := range d.PhotoFiles {
		said.PhotoFiles = append(said.PhotoFiles, fileOf(f))
	}
	return said
}

func fileOf(f api.SyncPODFile) proof.Named {
	return proof.Named{Key: f.Key, TakenAt: f.TakenAt, Lat: f.Lat, Lng: f.Lng}
}

func healthOf(d api.DeviceHealth) domain.Health {
	return domain.Health{
		Model: d.Model, OSVersion: d.OsVersion, Location: d.Location, Precise: d.Precise,
		Notifications: d.Notifications, BatteryExempt: d.BatteryExempt, Recording: d.Recording,
		LastFixAt: d.LastFixAt, PositionsWaiting: d.PositionsWaiting, OldestWaitingAt: d.OldestWaitingAt,
		DataTodayKB: d.DataTodayKb,
	}
}

// loadID is the load that an item names; none when it names what can't be one, so that
// the item is answered as one for a load that isn't there, and the others are taken.
func loadID(said string) uuid.UUID {
	id, err := uuid.Parse(said)
	if err != nil {
		return uuid.Nil
	}
	return id
}
