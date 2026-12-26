package service

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/kiflet/backend/internal/modules/driversync"
)

// maxDiagnosticsLines is the most lines of an app's log a report holds.
const maxDiagnosticsLines = 2000

// DiagnosticsReport is what the driver app's "Send a report" posts: how the
// phone is, and the app's own log of what happened, with no customer data.
type DiagnosticsReport struct {
	DeviceID string             `json:"device_id"`
	Device   *driversync.Health `json:"device,omitempty"`
	Log      []DiagnosticsLine  `json:"log"`
}

// DiagnosticsLine is one thing the app noted: when, what kind, and more.
type DiagnosticsLine struct {
	At     string `json:"at"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
}

// SendDiagnostics keeps a driver's report for support to read on their page.
func (s *SyncService) SendDiagnostics(ctx context.Context, p *Principal, app driversync.App, r DiagnosticsReport) (pgtype.UUID, error) {
	if !p.IsDriver() {
		return pgtype.UUID{}, ErrNotDriver
	}
	if len(r.Log) > maxDiagnosticsLines {
		return pgtype.UUID{}, invalid("log", "A report holds up to 2,000 lines.")
	}
	if r.Log == nil {
		r.Log = []DiagnosticsLine{}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return s.devices.AddDiagnostics(ctx, driversync.Diagnostics{
		TenantID: p.TenantID, DriverID: p.UserID, DeviceID: r.DeviceID, App: app, Report: raw,
	})
}
