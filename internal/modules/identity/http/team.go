package http

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/app"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/platform/versions"
)

// ListTeam is who is in the company's office, and the roles to choose from.
func (h *Handler) ListTeam(ctx context.Context, r api.ListTeamRequestObject) (api.ListTeamResponseObject, error) {
	caller := identity.PrincipalFrom(ctx)
	list, err := h.team.List(ctx, caller.TenantID, valueOf(r.Params.Q))
	if err != nil {
		return nil, err
	}
	out := api.ListTeam200JSONResponse{
		Members: members(list[domain.TeamMember], caller),
		Waiting: members(list[domain.TeamWaiting], caller),
		Former:  members(list[domain.TeamFormer], caller),
		Roles:   make([]api.RoleOption, len(domain.StaffRoles)),
	}
	for i, code := range domain.StaffRoles {
		out.Roles[i] = api.RoleOption{
			Code: code, Label: role(code).Label,
			Can: text.Label(text.English, text.Office, text.KindRoleHelp, code),
		}
	}
	return out, nil
}

// GetStaff is someone in the office.
func (h *Handler) GetStaff(ctx context.Context, r api.GetStaffRequestObject) (api.GetStaffResponseObject, error) {
	body, tag, err := h.member(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.GetStaff200JSONResponse{Body: body, Headers: api.GetStaff200ResponseHeaders{ETag: &tag}}, nil
}

// InviteStaff adds someone to the office.
func (h *Handler) InviteStaff(
	ctx context.Context, r api.InviteStaffRequestObject,
) (api.InviteStaffResponseObject, error) {
	added, err := h.team.Invite(ctx, identity.ActorFrom(ctx), domain.Details{
		Name: r.Body.FullName, Email: valueOf(r.Body.Email), Phone: valueOf(r.Body.Phone), Role: r.Body.Role,
	})
	if err != nil {
		return nil, err
	}
	return invited{api.PersonAdded{
		Id: added.ID, Name: added.Name, Credential: h.credential(added.Account, added.Temporary),
	}}, nil
}

// invited is the answer with someone just added and how they sign in. Their
// password is shown this once, so what a replay is answered with, which is kept
// for a day, is without it.
type invited struct{ api.PersonAdded }

// VisitInviteStaffResponse writes it.
func (o invited) VisitInviteStaffResponse(w http.ResponseWriter) error {
	kept := o.PersonAdded
	kept.Credential.Value = nil
	apihttp.KeepForReplays(w, kept)
	w.Header().Set("Location", "/api/v1/team/"+o.Id.String())
	apihttp.WriteJSON(w, http.StatusCreated, o.PersonAdded)
	return nil
}

// UpdateStaff changes someone in the office, and answers with them.
func (h *Handler) UpdateStaff(
	ctx context.Context, r api.UpdateStaffRequestObject,
) (api.UpdateStaffResponseObject, error) {
	_, err := h.team.Change(ctx, identity.ActorFrom(ctx), app.MemberChange{
		ID: r.Id, Expected: versions.Parse(valueOf(r.Params.IfMatch)),
		Apply: func(d *domain.Details) {
			set(&d.Name, r.Body.FullName)
			set(&d.Email, r.Body.Email)
			set(&d.Phone, r.Body.Phone)
			set(&d.Role, r.Body.Role)
		},
	})
	old := errors.Is(err, versions.ErrMismatch)
	if err != nil && !old {
		return nil, err
	}
	body, tag, err := h.member(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	if old {
		// Made from a copy that is no longer current: here is the one that is.
		var out api.UpdateStaff412JSONResponse
		out.Body.Error, out.Body.Current, out.Headers.ETag = apihttp.Mismatch(ctx).Error, body, &tag
		return out, nil
	}
	return api.UpdateStaff200JSONResponse{Body: body, Headers: api.UpdateStaff200ResponseHeaders{ETag: &tag}}, nil
}

// SetStaffActive deactivates someone in the office, or lets them back in.
func (h *Handler) SetStaffActive(
	ctx context.Context, r api.SetStaffActiveRequestObject,
) (api.SetStaffActiveResponseObject, error) {
	by := identity.ActorFrom(ctx)
	if _, err := h.team.Member(ctx, by.TenantID, r.Id); err != nil {
		return nil, err
	}
	active := r.Body.Active.Value
	if active == nil {
		return nil, apperror.Invalid("active", "Say whether they can sign in: true or false.")
	}
	if err := h.team.SetActive(ctx, by, r.Id, *active); err != nil {
		return nil, err
	}
	body, tag, err := h.member(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.SetStaffActive200JSONResponse{
		Body: body, Headers: api.SetStaffActive200ResponseHeaders{ETag: &tag},
	}, nil
}

// ResetStaffPassword gives someone in the office a password to sign in with
// once.
func (h *Handler) ResetStaffPassword(
	ctx context.Context, r api.ResetStaffPasswordRequestObject,
) (api.ResetStaffPasswordResponseObject, error) {
	by := identity.ActorFrom(ctx)
	who, err := h.team.Member(ctx, by.TenantID, r.Id)
	if err != nil {
		return nil, err
	}
	given, err := h.access.GiveTemporary(ctx, by, r.Id)
	if err != nil {
		return nil, err
	}
	return api.ResetStaffPassword200JSONResponse(h.credential(who, given)), nil
}

// AnonymiseStaff removes the details of someone who left the office.
func (h *Handler) AnonymiseStaff(
	ctx context.Context, r api.AnonymiseStaffRequestObject,
) (api.AnonymiseStaffResponseObject, error) {
	by := identity.ActorFrom(ctx)
	if _, err := h.team.Member(ctx, by.TenantID, r.Id); err != nil {
		return nil, err
	}
	if err := h.details.AnonymisePerson(ctx, by, r.Id); err != nil {
		return nil, err
	}
	body, tag, err := h.member(ctx, r.Id)
	if err != nil {
		return nil, err
	}
	return api.AnonymiseStaff200JSONResponse{
		Body: body, Headers: api.AnonymiseStaff200ResponseHeaders{ETag: &tag},
	}, nil
}

// member is someone in the caller's office as they are now, and their version.
func (h *Handler) member(ctx context.Context, id uuid.UUID) (api.TeamMember, string, error) {
	caller := identity.PrincipalFrom(ctx)
	who, err := h.team.Member(ctx, caller.TenantID, id)
	if err != nil {
		return api.TeamMember{}, "", err
	}
	return memberOf(who, caller), versions.Tag(who.Version), nil
}

func members(of []identity.Account, caller *identity.Principal) []api.TeamMember {
	out := make([]api.TeamMember, len(of))
	for i, a := range of {
		out[i] = memberOf(a, caller)
	}
	return out
}

func memberOf(a identity.Account, caller *identity.Principal) api.TeamMember {
	out := api.TeamMember{
		Id: a.ID, Name: a.Name, Email: a.Email, Phone: a.Phone, Role: role(a.Role), You: a.ID == caller.UserID,
		Active: a.Active, InvitedAt: a.AddedAt.UTC(), LastSignInAt: apihttp.UTC(a.LastSignIn),
		DetailsRemovedAt: apihttp.UTC(a.DetailsRemovedAt), Actions: []string{},
	}
	switch {
	case a.DetailsRemovedAt != nil:
	case out.You:
		out.Actions = []string{"edit"}
	case a.Active:
		out.Actions = []string{"edit", "change_role", "reset_password", "deactivate"}
	default:
		out.Actions = []string{"edit", "change_role", "reset_password", "reactivate", "anonymise"}
	}
	return out
}

// credential is a password that someone was just given, to show this once.
func (h *Handler) credential(to identity.Account, given identity.Temporary) api.Credential {
	c := api.Credential{Kind: "password", Value: &given.Value, SignInAt: h.site + "/login", SignInAs: to.SignInAs()}
	if given.Texted {
		c.TextedTo = new(phone.Mask(valueOf(to.Phone)))
	}
	return c
}

func role(code string) api.CodeLabel { return apihttp.Code(text.KindRole, code) }
