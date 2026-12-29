package http

import (
	"context"
	"time"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/api"
)

// Frame is what other modules say in the dashboard's frame (GET /me).
type Frame struct {
	// Standing is how the caller's company is with paying.
	Standing func(*identity.Principal) *api.Standing
	// Alerts is how many alerts the caller hasn't seen.
	Alerts func(context.Context, *identity.Principal) (int, error)
	// Questions is how many of the companies' questions wait for the operator.
	Questions func(context.Context) (int, error)
	// Simulated is what only pretends to work on this server.
	Simulated []string
	Zone      *time.Location
}

// GetMe is who is signed in, and what the dashboard's frame shows them.
func (h *Handler) GetMe(ctx context.Context, _ api.GetMeRequestObject) (api.GetMeResponseObject, error) {
	me, err := h.me(ctx, identity.PrincipalFrom(ctx))
	if err != nil {
		return nil, err
	}
	return api.GetMe200JSONResponse(me), nil
}

// UpdateMe changes the caller's own details.
func (h *Handler) UpdateMe(ctx context.Context, r api.UpdateMeRequestObject) (api.UpdateMeResponseObject, error) {
	p := *identity.PrincipalFrom(ctx)
	now, err := h.team.Change(ctx, identity.ActorFrom(ctx), app.MemberChange{
		ID: p.UserID, Apply: func(d *domain.Details) {
			set(&d.Name, r.Body.FullName)
			set(&d.Phone, r.Body.Phone)
			set(&d.Email, r.Body.Email)
		},
	})
	if err != nil {
		return nil, err
	}
	p.Name, p.Phone, p.Email, p.EmailVerified = now.Name, valueOf(now.Phone), valueOf(now.Email), now.EmailConfirmed
	me, err := h.me(ctx, &p)
	if err != nil {
		return nil, err
	}
	return api.UpdateMe200JSONResponse(me), nil
}

func (h *Handler) me(ctx context.Context, p *identity.Principal) (api.Me, error) {
	out := api.Me{
		Role: role(p.Role), MustChangePassword: p.MustChangeCredential, TimeZone: h.frame.Zone.String(),
		Navigation: navigation(p), Actions: []string{}, Simulated: []string{},
	}
	out.Person.Id, out.Person.Name, out.Person.Phone = p.UserID, p.Name, p.Phone
	out.Person.Email, out.Person.EmailConfirmed = p.Email, p.EmailVerified
	var err error
	if p.IsPlatformAdmin() {
		out.Counts.Support, err = h.frame.Questions(ctx)
		return out, err
	}
	if out.Counts.Alerts, err = h.frame.Alerts(ctx, p); err != nil {
		return out, err
	}
	out.Company = &api.MyCompany{Id: p.TenantID, Name: p.TenantName}
	out.Standing = h.frame.Standing(p)
	if !out.Standing.ReadOnly && !p.MustChangeCredential {
		out.Actions = append(out.Actions, "book_shipment")
	}
	if p.CanManageCompany() {
		out.Simulated = append(out.Simulated, h.frame.Simulated...)
	}
	return out, nil
}

// navigation is the pages the caller sees: none until they have chosen a
// password of their own.
func navigation(p *identity.Principal) []api.NavSection {
	out := []api.NavSection{}
	if p.MustChangeCredential {
		return out
	}
	for _, s := range domain.Navigation(p.Role) {
		pages := make([]string, len(s.Pages))
		for i, page := range s.Pages {
			pages[i] = string(page)
		}
		out = append(out, api.NavSection{Section: s.Name, Pages: pages})
	}
	return out
}

// set changes to when there is a value to change it to.
func set(to, v *string) {
	if v != nil {
		*to = *v
	}
}

// valueOf is what p points to, or the zero value for a field left out.
func valueOf[T any](p *T) T {
	if p == nil {
		return *new(T)
	}
	return *p
}
