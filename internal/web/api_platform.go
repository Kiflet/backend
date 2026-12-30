package web

import (
	"io/fs"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
	"github.com/kiflet/backend/migrations"
)

// The operations of the pages of Kiflet's operator (FR-049), for
// Kiflet/web (docs/migration.md, phase 4, wave 8). A question is read,
// answered and closed as the company does it (api_account.go).

func (s *Server) mountPlatformAPI(r chi.Router) {
	r.Route("/platform", func(r chi.Router) {
		r.Use(appOnly, s.requireSession, s.requireOwnPassword, s.requireAPIRole((*service.Principal).IsPlatformAdmin))
		r.With(apihttp.ReadablePages).Get("/companies", asStaff(s.ops.ListCompanies))
		r.Get("/companies/{id}", asStaff(s.ops.GetCompany))
		r.Post("/companies/{id}/trial", asStaff(s.replays.Once(s.ops.ExtendTrial)))
		r.Put("/companies/{id}/offer", asStaff(s.ops.SetEnterpriseOffer))
		r.Delete("/companies/{id}/offer", asStaff(s.ops.WithdrawEnterpriseOffer))
		r.Post("/companies/{id}/suspend", asStaff(s.ops.SuspendCompany))
		r.Post("/companies/{id}/restore", asStaff(s.ops.RestoreCompany))
		r.Post("/companies/{id}/delete", s.apiDeleteCompany)
		r.Get("/billing", asStaff(s.ops.GetPlatformBilling))
		r.Get("/invoices/{id}", asStaff(s.ops.GetPlatformInvoice))
		r.Post("/invoices/{id}/paid", asStaff(s.replays.Once(s.ops.MarkInvoicePaid)))
		r.Post("/invoices/{id}/cancel", asStaff(s.ops.CancelInvoice))
		r.Post("/payments/{id}/refunded", asStaff(s.replays.Once(s.ops.MarkPaymentRefunded)))
		r.With(apihttp.ReadablePages).Get("/tickets", asStaff(s.ops.ListPlatformTickets))
		r.Get("/audit", asStaff(s.ops.ListPlatformAudit))
		r.Get("/health", s.apiPlatformHealth)
	})
}

func (s *Server) apiDeleteCompany(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.apiNotFound(w, r)
		return
	}
	var in api.CompanyDeletion
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	_, err = s.svc.Data.DeleteCompany(r.Context(), principal(r), id, in.Confirm, clientInfo(r))
	s.done(w, r, err)
}

// ---------------------------------------------------------------------------
// The system's health
// ---------------------------------------------------------------------------

func (s *Server) apiPlatformHealth(w http.ResponseWriter, r *http.Request) {
	h, err := s.svc.Health.Check(r.Context(), principal(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out := api.PlatformHealth{
		Version: s.version, StartedAt: s.started.UTC(), TicketsWaiting: int(h.WaitingTickets),
		Database: api.HealthDatabase{
			ReplyMs: math.Round(float64(h.DBLatency.Microseconds())/10) / 100, SizeBytes: int(h.DBSize), ConnectionsOpen: int(h.PoolTotal), ConnectionsUsed: int(h.PoolInUse),
			SchemaVersion: int(h.Migration), SchemaNeeded: int(latestMigration()),
		},
		Events: api.HealthEvents{Waiting: int(h.Events.Waiting), OldestSeconds: int(h.Events.OldestSeconds)},
		Jobs:   make([]api.HealthJob, len(h.Jobs)), Messages: make([]api.HealthMessages, len(h.Outbox)), Services: s.healthServices(), Storage: s.healthStorage(),
	}
	if h.LastBackup != nil {
		out.LastBackupAt = apihttp.UTC(h.LastBackup)
	}
	if s.hub != nil {
		out.LiveConnections = s.hub.ClientCount()
	}
	for i, j := range h.Jobs {
		out.Jobs[i] = healthJob(j)
	}
	for i, m := range h.Outbox {
		out.Messages[i] = api.HealthMessages{Channel: officeCode(text.KindService, m.Channel), Status: officeCode(text.KindSMSState, m.Status), Count: int(m.Messages), OldestAt: m.Oldest.UTC()}
	}
	writeJSON(w, http.StatusOK, out)
}

func healthJob(j service.JobHealth) api.HealthJob {
	out := api.HealthJob{Job: api.CodeLabel{Code: j.Name, Label: j.Label}, State: officeCode(text.KindJobState, j.State()), EverySeconds: int(j.Every.Seconds())}
	if j.Run != nil {
		took := int(j.Run.DurationMs)
		out.LastRunAt, out.TookMs, out.LastOkAt = utcSet(j.Run.StartedAt), &took, apihttp.UTC(j.Run.LastOkAt)
		out.Runs, out.Failures, out.Error = int(j.Run.Runs), int(j.Run.Failures), j.Run.Error
	}
	return out
}

func (s *Server) healthServices() []api.HealthService {
	sandbox := s.cfg.SandboxURL != ""
	out := []api.HealthService{}
	for _, v := range []struct {
		code, provider string
		mock, sandbox  bool
	}{
		{"sms", s.cfg.SMS.Provider, s.mockSMS, sandbox},
		{"email", s.cfg.Mail.Provider, s.mockMail, false},
		{"payments", s.cfg.Payments.Provider, s.simulator != nil, sandbox && s.cfg.Payments.Provider != config.None},
	} {
		state := service.ServiceLive
		switch {
		case v.mock:
			state = service.ServiceSimulated
		case v.sandbox:
			state = service.ServiceSandbox
		}
		out = append(out, api.HealthService{Service: officeCode(text.KindService, v.code), Provider: v.provider, State: officeCode(text.KindServiceState, state)})
	}
	return out
}

func (s *Server) healthStorage() api.HealthStorage {
	if s.cfg.Storage.Type != "local" {
		return api.HealthStorage{Place: "s3", Bucket: textOrNil(s.cfg.Storage.S3.Bucket)}
	}
	out := api.HealthStorage{Place: "local"}
	if free, total, low, ok := s.diskRoom(); ok {
		f, t := int(free), int(total)
		out.FreeBytes, out.TotalBytes, out.Low = &f, &t, low
	}
	return out
}

// diskRoom is what is left where this server keeps files, and whether that
// is little.
func (s *Server) diskRoom() (free, total uint64, low, ok bool) {
	free, total, err := diskSpace(s.cfg.Storage.Path)
	return free, total, free < total/10 || free < 1<<30, err == nil
}

// latestMigration is the newest schema migration this build carries.
func latestMigration() int64 {
	entries, _ := fs.ReadDir(migrations.FS, ".")
	var latest int64
	for _, e := range entries {
		v, err := strconv.ParseInt(strings.SplitN(e.Name(), "_", 2)[0], 10, 64)
		if err == nil && v > latest {
			latest = v
		}
	}
	return latest
}
