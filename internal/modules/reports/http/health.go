package http

import (
	"context"
	"math"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/reports/app"
	"github.com/kiflet/backend/internal/modules/reports/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/jobs"
	"github.com/kiflet/backend/internal/platform/text"
)

// Server is what a server knows of itself.
type Server struct {
	Version   string
	StartedAt time.Time
	// Schema is the newest migration that it carries.
	Schema int64
	// Dashboards are how many are open on it now.
	Dashboards func() int
	Services   []Service
	Files      Files
}

// Service is a company that Kiflet works through, such as the one that sends its texts.
type Service struct {
	Code     string
	Provider string
	State    domain.ServiceState
}

// Files are where the pictures and the documents are.
type Files struct {
	// Bucket is that of the storage service; empty when they are on the server's own disk.
	Bucket string
	// OnDisk says that they are, and Room is what the disk has left, unless it can't be told.
	OnDisk bool
	Room   func() (free, total uint64, err error)
}

// GetPlatformHealth is how the system runs, for whoever runs Kiflet.
func (h *Handler) GetPlatformHealth(
	ctx context.Context, _ api.GetPlatformHealthRequestObject,
) (api.GetPlatformHealthResponseObject, error) {
	now, err := h.System.Health(ctx, identity.ActorFrom(ctx))
	if err != nil {
		return nil, err
	}
	out := api.PlatformHealth{
		Version: h.Server.Version, StartedAt: h.Server.StartedAt.UTC(), LiveConnections: h.Server.Dashboards(),
		TicketsWaiting: now.Questions, LastBackupAt: apihttp.UTC(now.LastBackupAt),
		Database: api.HealthDatabase{
			ReplyMs: milliseconds(now.Database.Reply), SizeBytes: int(now.Database.Size),
			ConnectionsOpen: now.Database.Open, ConnectionsUsed: now.Database.Used,
			SchemaVersion: int(now.Database.Schema), SchemaNeeded: int(h.Server.Schema),
		},
		Events:   api.HealthEvents{Waiting: now.Events, OldestSeconds: int(now.OldestEvent.Seconds())},
		Jobs:     make([]api.HealthJob, len(now.Jobs)),
		Messages: make([]api.HealthMessages, len(now.Messages)),
		Services: make([]api.HealthService, len(h.Server.Services)),
		Storage:  h.Server.Files.json(),
	}
	for i, j := range now.Jobs {
		out.Jobs[i] = jobJSON(j)
	}
	for i, m := range now.Messages {
		out.Messages[i] = messagesJSON(m)
	}
	for i, s := range h.Server.Services {
		out.Services[i] = api.HealthService{
			Service: apihttp.Code(text.KindService, s.Code), Provider: s.Provider,
			State: apihttp.Code(text.KindServiceState, s.State),
		}
	}
	return api.GetPlatformHealth200JSONResponse(out), nil
}

func jobJSON(j jobs.Status) api.HealthJob {
	out := api.HealthJob{
		Job:   api.CodeLabel{Code: j.Job.Name, Label: j.Job.Label},
		State: apihttp.Code(text.KindJobState, j.State), EverySeconds: int(j.Job.Every.Seconds()),
	}
	if last := j.Last; last != nil {
		out.LastRunAt, out.TookMs = apihttp.UTC(&last.StartedAt), new(int(last.Took.Milliseconds()))
		out.LastOkAt, out.Error = apihttp.UTC(last.LastOK), last.Error
		out.Runs, out.Failures = last.Runs, last.Failures
	}
	return out
}

func messagesJSON(m app.Messages) api.HealthMessages {
	return api.HealthMessages{
		Channel: apihttp.Code(text.KindService, m.Channel), Status: apihttp.Code(text.KindSMSState, m.Status),
		Count: m.Count, OldestAt: m.Oldest.UTC(),
	}
}

func (f Files) json() api.HealthStorage {
	if !f.OnDisk {
		out := api.HealthStorage{Place: "s3"}
		if f.Bucket != "" {
			out.Bucket = &f.Bucket
		}
		return out
	}
	out := api.HealthStorage{Place: "local"}
	if free, total, err := f.Room(); err == nil {
		out.FreeBytes, out.TotalBytes = new(int(free)), new(int(total)) //nolint:gosec // no disk is that large
		out.Low = domain.LittleRoom(free, total)
	}
	return out
}

// milliseconds are a time in them, to a hundredth.
func milliseconds(d time.Duration) float64 {
	const hundredth = 10 * time.Microsecond
	return math.Round(float64(d)/float64(hundredth)) / 100
}
