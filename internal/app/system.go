package app

import (
	"math"
	"slices"
	"time"

	reportsapp "github.com/kiflet/backend/internal/modules/reports/app"
	reportsdomain "github.com/kiflet/backend/internal/modules/reports/domain"
	reportshttp "github.com/kiflet/backend/internal/modules/reports/http"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/disk"
	"github.com/kiflet/backend/migrations"
	"github.com/kiflet/backend/pkg/metrics"
)

// health is how the system runs, and what this server says of itself.
type health struct {
	system *reportsapp.System
	server reportshttp.Server
}

// newServer is what this server says of itself on the page of the system's health.
// dashboards are how many are open on it.
func newServer(cfg *config.Config, mods modules, version string, dashboards func() int) (reportshttp.Server, error) {
	schema, err := migrations.Latest()
	if err != nil {
		return reportshttp.Server{}, err
	}
	return reportshttp.Server{
		Version: version, StartedAt: time.Now(), Schema: schema, Dashboards: dashboards,
		Services: outsideServices(cfg, simulated(cfg, mods.billing.providers)),
		Files: reportshttp.Files{
			OnDisk: cfg.Storage.Type == config.LocalDisk, Bucket: cfg.Storage.S3.Bucket,
			Room: func() (free, total uint64, err error) { return disk.Room(cfg.Storage.Path) },
		},
	}, nil
}

// outsideServices are the companies that the app works through, and how real each is here.
// pretend are those that only pretend to work.
func outsideServices(cfg *config.Config, pretend []string) []reportshttp.Service {
	out := []reportshttp.Service{
		{Code: reportsdomain.SMS, Provider: cfg.SMS.Provider},
		{Code: reportsdomain.Email, Provider: cfg.Mail.Provider},
		{Code: reportsdomain.Payments, Provider: cfg.Payments.Provider},
	}
	for i, s := range out {
		// The sandbox plays no one's email.
		played := cfg.SandboxURL != "" && s.Code != reportsdomain.Email && s.Provider != config.None
		switch {
		case slices.Contains(pretend, s.Code):
			out[i].State = reportsdomain.Simulated
		case played:
			out[i].State = reportsdomain.Sandbox
		default:
			out[i].State = reportsdomain.Live
		}
	}
	return out
}

// watchDisk says on /metrics how much of the disk is free, on a server that keeps the
// files itself.
func watchDisk(cfg *config.Config) {
	if cfg.Storage.Type != config.LocalDisk {
		return
	}
	metrics.WatchDisk(func() float64 {
		free, total, err := disk.Room(cfg.Storage.Path)
		if err != nil || total == 0 {
			return math.NaN()
		}
		return float64(free) / float64(total)
	})
}
