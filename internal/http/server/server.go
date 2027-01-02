// Package server is the app's HTTP interface: the API (api/openapi/v1.yaml), the providers'
// calls, the live socket and the driver app. It says who may ask for what, and hands each
// request to the module whose it is. The pages people see are Kiflet/web's.
//
// It is apart from internal/http, which the modules' operations are written with, because it
// is put together from the modules.
package server

import (
	"context"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	gorillaws "github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"

	apihttp "github.com/kiflet/backend/internal/http"
	billinghttp "github.com/kiflet/backend/internal/modules/billing/http"
	"github.com/kiflet/backend/internal/modules/identity"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/config"
	"github.com/kiflet/backend/pkg/websocket"
)

// Sessions say who is signed in (identity/app.Sessions).
type Sessions interface {
	Authenticate(ctx context.Context, token string, kind identity.SessionKind) (*identity.Principal, error)
	Active(ctx context.Context, id uuid.UUID) (bool, error)
}

// Keys say which company's own system is asking (integrations/app.Keys).
type Keys interface {
	Authenticate(ctx context.Context, key string, from identity.ClientInfo) (identity.Actor, error)
}

// TextCallbacks answer the SMS provider's calls (notify/http.Callbacks).
type TextCallbacks interface {
	Received(w http.ResponseWriter, r *http.Request)
	Reported(w http.ResponseWriter, r *http.Request)
}

// Database is asked whether it can be reached.
type Database interface {
	Ping(ctx context.Context) error
}

// Deps is what the server is made of.
type Deps struct {
	Config   *config.Config
	Database Database
	Hub      *websocket.Hub
	// Redis, when not nil, keeps the counts of the request limits, shared by every instance.
	Redis redis.UniversalClient

	// Operations are the API's, which the modules implement.
	Operations *api.ServerInterfaceWrapper
	// Noted goes before the driver's sync and reports (driversync/http.Handler).
	Noted func(http.HandlerFunc) http.HandlerFunc
	// Replays has a create run once for each Idempotency-Key.
	Replays  apihttp.Replays
	Sessions Sessions
	Cookies  identityhttp.Cookies
	Keys     Keys
	Texts    TextCallbacks
	// Payments answer the payment providers' calls, by the provider's code, and Simulator
	// plays the providers; nil unless payments are simulated (billing/http).
	Payments  map[string]http.Handler
	Simulator *billinghttp.Simulator

	Now func() time.Time
	Log *slog.Logger
}

// Server answers every request.
type Server struct {
	Deps

	assets fs.FS
	// driverBuild is the driver app's version, served as /driver/build.json
	// (driverapp.go). Nil with DEV_RELOAD, which works it out on each request.
	driverBuild []byte
	upgrader    gorillaws.Upgrader
}

// New builds the server.
func New(d Deps) (*Server, error) {
	assets, err := openAssets(d.Config.HTTP.DevReload)
	if err != nil {
		return nil, err
	}
	s := &Server{Deps: d, assets: assets, upgrader: gorillaws.Upgrader{
		ReadBufferSize:   1024,
		WriteBufferSize:  4096,
		HandshakeTimeout: 10 * time.Second,
		CheckOrigin:      sameOrigin,
	}}
	if !d.Config.HTTP.DevReload {
		if s.driverBuild, err = driverBuild(assets); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// refuse answers with an error in the API's shape.
func refuse(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	apihttp.WriteFailure(w, r, status, apihttp.Failure{Code: code, Message: msg})
}
