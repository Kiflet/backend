package http

import (
	"context"
	"net/http"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// ListSessions is where the caller is signed in.
func (h *Handler) ListSessions(
	ctx context.Context, _ api.ListSessionsRequestObject,
) (api.ListSessionsResponseObject, error) {
	p := identity.PrincipalFrom(ctx)
	list, err := h.sessions.List(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	out := api.ListSessions200JSONResponse{Sessions: make([]api.BrowserSession, len(list))}
	for i, s := range list {
		out.Sessions[i] = api.BrowserSession{
			Id: s.ID, Current: s.ID == p.SessionID, Device: domain.Device(s.UserAgent), Ip: s.IP,
			StartedAt: s.CreatedAt.UTC(), LastActiveAt: utc(s.LastSeen),
		}
	}
	return out, nil
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}

// RevokeSession signs the caller out somewhere: here too, when that is the
// session they ask with.
func (h *Handler) RevokeSession(
	ctx context.Context, r api.RevokeSessionRequestObject,
) (api.RevokeSessionResponseObject, error) {
	p := identity.PrincipalFrom(ctx)
	if r.Id == p.SessionID {
		if err := h.access.SignOut(ctx, identity.ActorFrom(ctx), p.SessionID); err != nil {
			return nil, err
		}
		return signedOut{h.cookies.Ended()}, nil
	}
	if err := h.sessions.End(ctx, p.UserID, r.Id); err != nil {
		return nil, err
	}
	return api.RevokeSession200JSONResponse{OKJSONResponse: done}, nil
}

// RevokeOtherSessions signs the caller out everywhere else.
func (h *Handler) RevokeOtherSessions(
	ctx context.Context, _ api.RevokeOtherSessionsRequestObject,
) (api.RevokeOtherSessionsResponseObject, error) {
	p := identity.PrincipalFrom(ctx)
	if err := h.sessions.EndOthers(ctx, p.UserID, p.SessionID); err != nil {
		return nil, err
	}
	return api.RevokeOtherSessions200JSONResponse{OKJSONResponse: done}, nil
}

// signedOut is the answer that takes the session's cookie away. The generated
// ones can't: the specification doesn't name the header.
type signedOut struct{ cookie *http.Cookie }

// VisitSignOutResponse writes it for SignOut.
func (o signedOut) VisitSignOutResponse(w http.ResponseWriter) error { return o.write(w) }

// VisitRevokeSessionResponse writes it for RevokeSession.
func (o signedOut) VisitRevokeSessionResponse(w http.ResponseWriter) error { return o.write(w) }

func (o signedOut) write(w http.ResponseWriter) error {
	http.SetCookie(w, o.cookie)
	apihttp.WriteJSON(w, http.StatusOK, done)
	return nil
}
