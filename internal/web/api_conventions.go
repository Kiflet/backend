package web

import (
	"context"
	"errors"
	"net/http"

	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/versions"
	"github.com/kiflet/backend/internal/service"
)

// The API's conventions for changing a record (docs/architecture.md,
// section 11, "Conventions"): a record's version is its ETag, and a change
// sent with If-Match goes ahead only on that version; a create sent with an
// Idempotency-Key runs once, and a replay gets the first answer.

// ifMatch is the request's context with the versions its If-Match names,
// which the service checks once it has locked the record.
func ifMatch(r *http.Request) context.Context {
	return service.ExpectVersions(r.Context(), versions.Parse(r.Header.Get("If-Match")))
}

// writeShipment answers with a shipment and its ETag.
func (s *Server) writeShipment(w http.ResponseWriter, r *http.Request, status int, sh shipments.Shipment) {
	w.Header().Set("ETag", versions.Tag(sh.Version))
	writeJSON(w, status, s.toAPIShipment(r, sh))
}

// apiChangeError answers a change the service refused. A version
// mismatch is answered 412 with the shipment as it is now, so the client
// can show it and try again from it.
func (s *Server) apiChangeError(w http.ResponseWriter, r *http.Request, id uuid.UUID, err error) {
	s.changeRefused(w, r, err, func() (int32, any, error) {
		cur, err := s.svc.Shipments.Get(r.Context(), apiActor(r).TenantID, id)
		return cur.Version, s.toAPIShipment(r, cur), err
	})
}

// changeRefused answers a change that was refused: a version mismatch with
// the record as it is now, so the client can show it and try again from it.
func (s *Server) changeRefused(w http.ResponseWriter, r *http.Request, err error, current func() (int32, any, error)) {
	if errors.Is(err, versions.ErrMismatch) {
		if version, now, gerr := current(); gerr == nil {
			writeVersioned(w, http.StatusPreconditionFailed, version, map[string]any{
				"error": apihttp.Failure{
					Code: versions.ErrMismatch.APICode(), Message: versions.ErrMismatch.Message,
					RequestID: chimw.GetReqID(r.Context()),
				},
				"current": now,
			})
			return
		}
	}
	s.apiError(w, r, err)
}

// writeVersioned answers with a record and its version as the ETag.
func writeVersioned(w http.ResponseWriter, status int, version int32, v any) {
	w.Header().Set("ETag", versions.Tag(version))
	writeJSON(w, status, v)
}
