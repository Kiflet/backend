package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// ErrNoReport is a report that isn't there, or isn't the driver's.
var ErrNoReport = apperror.NotFound("Report not found. They are kept 30 days.")

// Phones are the phones that drivers use, and what they report of themselves.
type Phones struct {
	q   *store.Queries
	now func() time.Time
}

// NewPhones makes Phones.
func NewPhones(conn database.Conn, now func() time.Time) *Phones {
	return &Phones{q: store.New(conn), now: now}
}

// report keeps what a phone says with a sync.
func (p *Phones) report(ctx context.Context, said domain.Device) error {
	d := said.Bounded()
	h := d.Health
	var offset *int32
	if d.ClockOffset != nil {
		offset = new(int32(d.ClockOffset.Seconds()))
	}
	err := p.q.ReportDevice(ctx, store.ReportDeviceParams{
		TenantID: d.TenantID, DriverID: d.DriverID, DeviceID: d.ID,
		Platform: d.App.Platform, AppVersion: database.OrNull(d.App.Version), AppBuild: database.OrNull(d.App.Build),
		Model: database.OrNull(h.Model), OsVersion: database.OrNull(h.OSVersion),
		BatteryLevel: column(d.Battery), PowerSaving: d.PowerSaving, TrackingPaused: d.TrackingPaused,
		Pending: column(d.Pending), StorageKb: column(d.StorageKB), ClockOffsetSeconds: offset,
		OldestPendingAt: h.OldestWaitingAt, PositionsWaiting: column(h.PositionsWaiting),
		DataTodayKb:        column(h.DataTodayKB),
		LocationPermission: database.OrNull(h.Location), LocationPrecise: h.Precise,
		Notifications: h.Notifications, BatteryExempt: h.BatteryExempt, Recording: h.Recording, LastFixAt: h.LastFixAt,
	})
	if err != nil {
		return fmt.Errorf("a phone's report of itself: %w", err)
	}
	return nil
}

// List is a driver's phones, the one used last first.
func (p *Phones) List(ctx context.Context, tenantID, driverID uuid.UUID) ([]driversync.Device, error) {
	rows, err := p.q.ListDevices(ctx, store.ListDevicesParams{DriverID: driverID, TenantID: tenantID})
	if err != nil {
		return nil, fmt.Errorf("a driver's phones: %w", err)
	}
	out := make([]driversync.Device, len(rows))
	for i, r := range rows {
		out[i] = deviceOf(r)
	}
	return out, nil
}

func deviceOf(r store.DriverDevice) domain.Device {
	d := domain.Device{
		TenantID: r.TenantID, DriverID: r.DriverID, ID: r.DeviceID,
		App: appOf(r.Platform, r.AppVersion, r.AppBuild),
		Health: domain.Health{
			Model: database.OrZero(r.Model), OSVersion: database.OrZero(r.OsVersion),
			Location: database.OrZero(r.LocationPermission), Precise: r.LocationPrecise,
			Notifications: r.Notifications, BatteryExempt: r.BatteryExempt, Recording: r.Recording,
			LastFixAt: r.LastFixAt, PositionsWaiting: number(r.PositionsWaiting),
			OldestWaitingAt: r.OldestPendingAt, DataTodayKB: number(r.DataTodayKb),
		},
		Battery: number(r.BatteryLevel), PowerSaving: r.PowerSaving, TrackingPaused: r.TrackingPaused,
		Pending: number(r.Pending), StorageKB: number(r.StorageKb),
		RecordingStoppedAt: database.OrZero(r.RecordingStoppedAt), FirstSyncAt: r.FirstSyncAt, LastSyncAt: r.LastSyncAt,
	}
	if off := r.ClockOffsetSeconds; off != nil {
		d.ClockOffset = new(time.Duration(*off) * time.Second)
	}
	return d
}

func appOf(platform string, version, build *string) domain.App {
	return domain.App{Platform: platform, Version: database.OrZero(version), Build: database.OrZero(build)}
}

// LastSync is when a driver's app was last heard from; zero for one that never was. The
// caller has found the driver in their company.
func (*Phones) LastSync(ctx context.Context, conn database.Conn, driverID uuid.UUID) (time.Time, error) {
	at, err := store.New(conn).GetLastSync(ctx, driverID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, fmt.Errorf("a driver's last sync: %w", err)
	}
	return database.OrZero(at), nil
}

// KeepReport keeps a report that a driver sent from their app's Help, and says its ID.
func (p *Phones) KeepReport(
	ctx context.Context, by identity.Actor, from domain.App, said domain.Report,
) (uuid.UUID, error) {
	if err := said.Check(); err != nil {
		return uuid.Nil, err
	}
	if said.Log == nil {
		said.Log = []domain.LogLine{}
	}
	raw, err := json.Marshal(said)
	if err != nil {
		return uuid.Nil, fmt.Errorf("a driver's report: %w", err)
	}
	from = from.Bounded()
	id, err := p.q.AddDiagnostics(ctx, store.AddDiagnosticsParams{
		DriverID: by.UserID, TenantID: by.TenantID, DeviceID: domain.DeviceID(said.DeviceID), Platform: from.Platform,
		AppVersion: database.OrNull(from.Version), AppBuild: database.OrNull(from.Build), Report: raw,
	})
	if err != nil {
		return uuid.Nil, fmt.Errorf("a driver's report: %w", err)
	}
	return id, nil
}

// ListDiagnostics are a driver's reports, newest first, without their contents.
func (p *Phones) ListDiagnostics(
	ctx context.Context, tenantID, driverID uuid.UUID,
) ([]driversync.Diagnostics, error) {
	rows, err := p.q.ListDiagnostics(ctx, store.ListDiagnosticsParams{DriverID: driverID, TenantID: tenantID})
	if err != nil {
		return nil, fmt.Errorf("a driver's reports: %w", err)
	}
	out := make([]driversync.Diagnostics, len(rows))
	for i, r := range rows {
		out[i] = domain.Diagnostics{
			ID: r.ID, DeviceID: r.DeviceID, CreatedAt: r.CreatedAt,
			App: appOf(r.Platform, r.AppVersion, r.AppBuild),
		}
	}
	return out, nil
}

// Diagnostics is one report's contents, as the app sent it, or ErrNoReport.
func (p *Phones) Diagnostics(ctx context.Context, tenantID, driverID, id uuid.UUID) (json.RawMessage, error) {
	raw, err := p.q.GetDiagnostics(ctx, store.GetDiagnosticsParams{ID: id, DriverID: driverID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoReport
	}
	if err != nil {
		return nil, fmt.Errorf("a driver's report: %w", err)
	}
	return raw, nil
}

// DeleteOld deletes every company's reports and phones past keeping.
func (p *Phones) DeleteOld(ctx context.Context) error {
	now := p.now()
	if err := p.q.PruneDevices(ctx, store.PruneDevicesParams{
		ReportsBefore: now.Add(-domain.DiagnosticsRetention),
		DevicesBefore: now.Add(-domain.DeviceRetention),
	}); err != nil {
		return fmt.Errorf("phones no longer used, and old reports: %w", err)
	}
	return nil
}

// Forget deletes all that a driver's phones said, in conn's transaction.
func (*Phones) Forget(ctx context.Context, conn database.Conn, tenantID, driverID uuid.UUID) error {
	if err := store.New(conn).ForgetDevices(ctx, store.ForgetDevicesParams{
		DriverID: driverID, TenantID: tenantID,
	}); err != nil {
		return fmt.Errorf("what a driver's phones said: %w", err)
	}
	return nil
}

// column is a bounded number as it is stored.
func column(n *int) *int32 {
	if n == nil {
		return nil
	}
	return new(int32(*n))
}

func number(n *int32) *int {
	if n == nil {
		return nil
	}
	return new(int(*n))
}
