package app

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/driversync/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

var _ driversync.Devices = (*Service)(nil)

func (s *Service) Report(ctx context.Context, d driversync.Device) error {
	h := d.Health
	p := store.ReportDeviceParams{
		TenantID: d.TenantID, DriverID: d.DriverID, DeviceID: clip(d.ID, 100),
		Platform: platform(d.App.Platform), AppVersion: words(d.App.Version, 40), AppBuild: words(d.App.Build, 40),
		Model: words(h.Model, 80), OsVersion: words(h.OSVersion, 40),
		PowerSaving: d.PowerSaving, TrackingPaused: d.TrackingPaused, Pending: count(d.Pending), StorageKb: count(d.StorageKB),
		OldestPendingAt: moment(h.OldestWaitingAt), PositionsWaiting: count(h.PositionsWaiting), DataTodayKb: count(h.DataTodayKB),
		LocationPrecise: h.Precise, Notifications: h.Notifications, BatteryExempt: h.BatteryExempt,
		Recording: h.Recording, LastFixAt: moment(h.LastFixAt),
	}
	if b := count(d.Battery); b != nil && *b <= 100 {
		p.BatteryLevel = b
	}
	if d.ClockOffset != nil {
		// A phone set to another century says no more than one a year out.
		const year = 365 * 24 * 3600
		off := int32(max(-year, min(year, d.ClockOffset.Seconds())))
		p.ClockOffsetSeconds = &off
	}
	if slices.Contains([]string{driversync.LocationAlways, driversync.LocationWhileUsing, driversync.LocationDenied}, h.Location) {
		p.LocationPermission = &h.Location
	}
	return s.q.ReportDevice(ctx, p)
}

func (s *Service) List(ctx context.Context, tenantID, driverID pgtype.UUID) ([]driversync.Device, error) {
	rows, err := s.q.ListDevices(ctx, store.ListDevicesParams{DriverID: driverID, TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	out := make([]driversync.Device, len(rows))
	for i, r := range rows {
		out[i] = driversync.Device{
			TenantID: r.TenantID, DriverID: r.DriverID, ID: r.DeviceID,
			App: driversync.App{Platform: r.Platform, Version: text(r.AppVersion), Build: text(r.AppBuild)},
			Health: driversync.Health{
				Model: text(r.Model), OSVersion: text(r.OsVersion), Location: text(r.LocationPermission), Precise: r.LocationPrecise,
				Notifications: r.Notifications, BatteryExempt: r.BatteryExempt, Recording: r.Recording, LastFixAt: when(r.LastFixAt),
				PositionsWaiting: number(r.PositionsWaiting), OldestWaitingAt: when(r.OldestPendingAt), DataTodayKB: number(r.DataTodayKb),
			},
			Battery: number(r.BatteryLevel), PowerSaving: r.PowerSaving, TrackingPaused: r.TrackingPaused,
			Pending: number(r.Pending), StorageKB: number(r.StorageKb),
			RecordingStoppedAt: r.RecordingStoppedAt.Time, FirstSyncAt: r.FirstSyncAt.Time, LastSyncAt: r.LastSyncAt.Time,
		}
		if r.ClockOffsetSeconds != nil {
			off := time.Duration(*r.ClockOffsetSeconds) * time.Second
			out[i].ClockOffset = &off
		}
	}
	return out, nil
}

func (s *Service) AddDiagnostics(ctx context.Context, d driversync.Diagnostics) (pgtype.UUID, error) {
	return s.q.AddDiagnostics(ctx, store.AddDiagnosticsParams{
		DriverID: d.DriverID, TenantID: d.TenantID, DeviceID: clip(d.DeviceID, 100), Platform: platform(d.App.Platform),
		AppVersion: words(d.App.Version, 40), AppBuild: words(d.App.Build, 40), Report: d.Report,
	})
}

func (s *Service) ListDiagnostics(ctx context.Context, tenantID, driverID pgtype.UUID) ([]driversync.Diagnostics, error) {
	rows, err := s.q.ListDiagnostics(ctx, store.ListDiagnosticsParams{DriverID: driverID, TenantID: tenantID})
	if err != nil {
		return nil, err
	}
	out := make([]driversync.Diagnostics, len(rows))
	for i, r := range rows {
		out[i] = driversync.Diagnostics{
			ID: r.ID, TenantID: tenantID, DriverID: driverID, DeviceID: r.DeviceID, CreatedAt: r.CreatedAt.Time,
			App: driversync.App{Platform: r.Platform, Version: text(r.AppVersion), Build: text(r.AppBuild)},
		}
	}
	return out, nil
}

func (s *Service) Diagnostics(ctx context.Context, tenantID, driverID, id pgtype.UUID) (json.RawMessage, error) {
	raw, err := s.q.GetDiagnostics(ctx, store.GetDiagnosticsParams{ID: id, DriverID: driverID, TenantID: tenantID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperror.NotFound("Report not found. They are kept 30 days.")
	}
	return raw, err
}

func (s *Service) PruneDevices(ctx context.Context, now time.Time) error {
	return s.q.PruneDevices(ctx, store.PruneDevicesParams{
		ReportsBefore: pgtype.Timestamptz{Time: now.Add(-driversync.DiagnosticsRetention), Valid: true},
		DevicesBefore: pgtype.Timestamptz{Time: now.Add(-driversync.DeviceRetention), Valid: true},
	})
}

func (s *Service) Forget(ctx context.Context, conn database.Conn, tenantID, driverID pgtype.UUID) error {
	return store.New(conn).ForgetDevices(ctx, store.ForgetDevicesParams{DriverID: driverID, TenantID: tenantID})
}

// platform is a known platform; anything else is the PWA, which sends none.
func platform(p string) string {
	if p == driversync.PlatformAndroid || p == driversync.PlatformIOS {
		return p
	}
	return driversync.PlatformPWA
}

// What a phone sends is kept within bounds, never refused: a sync carries
// deliveries, which a strange battery level mustn't hold up.

func clip(s string, n int) string {
	r := []rune(s)
	return string(r[:min(len(r), n)])
}

func words(s string, n int) *string {
	if s == "" {
		return nil
	}
	s = clip(s, n)
	return &s
}

func count(n *int) *int32 {
	if n == nil || *n < 0 {
		return nil
	}
	v := int32(min(*n, math.MaxInt32)) //nolint:gosec // G115: bounded
	return &v
}

func moment(t *time.Time) pgtype.Timestamptz {
	if t == nil || t.Year() < 2000 || t.Year() > 2200 {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func text(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func number(n *int32) *int {
	if n == nil {
		return nil
	}
	v := int(*n)
	return &v
}

func when(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}
