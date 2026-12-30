// Package http is the driversync module's operations of the API: the driver app's sync,
// the configuration that it works by, and the reports that drivers send from its Help.
// Each reads its request, calls one use case and writes the answer; who may call it, and
// how old an app may be, is internal/web's router's to check.
package http

import (
	"context"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync/app"
	"github.com/kiflet/backend/internal/modules/driversync/domain"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/database"
)

// syncs is the driver app's round trip (app.Sync).
type syncs interface {
	Sync(ctx context.Context, by identity.Actor, sent app.Sent) (app.Answer, error)
}

// reports keep what drivers send from the app's Help (app.Phones).
type reports interface {
	KeepReport(ctx context.Context, by identity.Actor, from domain.App, said domain.Report) (uuid.UUID, error)
}

// Handler answers the operations.
type Handler struct {
	syncs   syncs
	reports reports
	config  config
	now     func() time.Time
}

// Deps are what a Handler needs.
type Deps struct {
	Syncs   syncs
	Reports reports
	// Setup is what the deployment says of the driver app.
	Setup Setup
	Now   func() time.Time
}

// New makes a Handler.
func New(d Deps) (*Handler, error) {
	c, err := newConfig(d.Setup)
	if err != nil {
		return nil, err
	}
	return &Handler{syncs: d.Syncs, reports: d.Reports, config: c, now: d.Now}, nil
}

// noted is what a request says beside its body.
type noted struct {
	// arrived is when it reached us, before its body was read: a body with photos can
	// take minutes to upload, which mustn't count as the phone's clock being slow.
	arrived time.Time
	from    domain.App
}

type notedKey struct{}

// Noted notes when a request arrived and which app sent it, by its headers, for the
// operation behind it. The PWA sends none.
func (h *Handler) Noted(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		n := noted{arrived: h.now(), from: domain.App{
			Platform: r.Header.Get("X-App-Platform"),
			Version:  r.Header.Get("X-App-Version"),
			Build:    r.Header.Get("X-App-Build"),
		}}
		next(w, r.WithContext(context.WithValue(r.Context(), notedKey{}, n)))
	}
}

func notedOf(ctx context.Context) noted {
	n, _ := ctx.Value(notedKey{}).(noted)
	return n
}

// DriverSync takes in what a driver's phone sent, and answers with what it should hold.
func (h *Handler) DriverSync(
	ctx context.Context, r api.DriverSyncRequestObject,
) (api.DriverSyncResponseObject, error) {
	a, err := h.syncs.Sync(ctx, identity.ActorFrom(ctx), sentOf(notedOf(ctx), *r.Body))
	if err != nil {
		return nil, err
	}
	return api.DriverSync200JSONResponse(answerOf(a, h.config.tag)), nil
}

// SendDriverDiagnostics keeps a report that a driver sent from their app's Help. An app
// too old to sync can still send one: it may say why.
func (h *Handler) SendDriverDiagnostics(
	ctx context.Context, r api.SendDriverDiagnosticsRequestObject,
) (api.SendDriverDiagnosticsResponseObject, error) {
	said := domain.Report{DeviceID: r.Body.DeviceId, Log: make([]domain.LogLine, len(r.Body.Log))}
	if r.Body.Device != nil {
		said.Device = new(healthOf(*r.Body.Device))
	}
	for i, l := range r.Body.Log {
		said.Log[i] = domain.LogLine{At: l.At, Kind: l.Kind, Detail: database.OrZero(l.Detail)}
	}
	id, err := h.reports.KeepReport(ctx, identity.ActorFrom(ctx), notedOf(ctx).from, said)
	if err != nil {
		return nil, err
	}
	return api.SendDriverDiagnostics201JSONResponse{Id: id}, nil
}
