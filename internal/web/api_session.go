package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/oapi-codegen/runtime/types"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// The operations of signing in, signing up and choosing a new password,
// and what the dashboard's frame shows (GET /me), for Kiflet/web. The
// session is the Go pages' own cookie, so someone signed in to one is
// signed in to the other.

// mountSessionAPI adds them to /api/v1. They share the pages' limits, so
// trying passwords or codes here and there is counted once.
func (s *Server) mountSessionAPI(r chi.Router, signIn, lookup, strict func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly)
		r.With(signIn).Post("/session", s.apiSignIn)
		r.Delete("/session", s.apiSignOut)

		r.Get("/plans", s.apiPlans)
		r.Get("/signup/options", s.apiSignupOptions)
		r.Get("/signup", s.apiPendingSignup)
		r.With(strict).Post("/signup", s.apiSignup)
		r.With(strict).Post("/signup/verify", s.apiSignupVerify)
		r.With(strict).Post("/signup/resend", s.apiSignupResend)

		r.With(strict).Post("/password/forgot", s.apiForgotPassword)
		r.With(lookup).Get("/password/reset/{token}", s.apiPasswordReset)
		r.With(strict).Post("/password/reset/{token}", s.apiResetPassword)
		r.With(strict).Post("/password/reset-phone", s.apiResetPasswordByCode)
		r.With(lookup).Post("/email/verify/{token}", s.apiVerifyEmail)

		r.With(s.requireSession).Get("/me", s.apiMe)
	})
}

// requireSession lets in someone signed in to the dashboard. It answers as
// the API does, where the pages' requireStaff sends them to sign in.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "Sign in required.")
			return
		}
		p, err := s.svc.Auth.Authenticate(r.Context(), c.Value, service.SessionWeb)
		if err != nil {
			if _, ended := service.AsError(err); ended {
				s.clearSessionCookie(w)
			}
			s.apiError(w, r, err)
			return
		}
		next.ServeHTTP(w, withPrincipal(r, p))
	})
}

// requireOwnPassword refuses someone who signed in with a password they
// were given until they have chosen their own.
func (s *Server) requireOwnPassword(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal(r).MustChangeCredential {
			writeJSONError(w, r, http.StatusForbidden, "password_change_required", "Choose your own password first.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireCompany refuses Kiflet's operator, who works for no company.
func (s *Server) requireCompany(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if principal(r).IsPlatformAdmin() {
			writeJSONError(w, r, http.StatusForbidden, "forbidden", "This is for a company's own staff.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// signedIn sets the session's cookie and answers with what the web app
// needs to choose the next page. persist is when the cookie ends; zero
// keeps it until the browser closes.
func (s *Server) signedIn(w http.ResponseWriter, res *service.LoginResult, persist time.Time, out api.SignedIn) {
	s.setSessionCookie(w, res.Token, persist)
	out.Role, out.MustChangePassword = roleCode(res.Principal), res.Principal.MustChangeCredential
	writeJSON(w, http.StatusCreated, out)
}

func roleCode(p *service.Principal) api.CodeLabel {
	return api.CodeLabel{Code: p.Role, Label: text.Label(text.English, text.Office, text.KindRole, p.Role)}
}

func (s *Server) apiSignIn(w http.ResponseWriter, r *http.Request) {
	var in api.SignInJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	remember := in.Remember != nil && *in.Remember
	res, err := s.svc.Auth.StaffLogin(r.Context(), in.Identifier, in.Password, remember, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	var persist time.Time
	if remember {
		persist = res.ExpiresAt
	}
	s.signedIn(w, res, persist, api.SignedIn{})
}

// apiSignOut ends the session. One that has already ended is no error; one
// that couldn't be ended is, and keeps its cookie to try again.
func (s *Server) apiSignOut(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		p, err := s.svc.Auth.Authenticate(r.Context(), c.Value, service.SessionWeb)
		if err == nil {
			err = s.svc.Auth.Logout(r.Context(), p, clientInfo(r))
		}
		if _, ended := service.AsError(err); err != nil && !ended {
			s.apiError(w, r, err)
			return
		}
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiSignupOptions(w http.ResponseWriter, r *http.Request) {
	places, plans := geo.Places(), service.SignupPlans()
	towns, options := make([]string, len(places)), make([]api.PlanOption, len(plans))
	for i, p := range places {
		towns[i] = p.Name
	}
	for i, p := range plans {
		options[i] = api.PlanOption{
			Code: p.Code, Name: p.Name, MaxDrivers: int(p.MaxDrivers), SmsIncluded: int(p.SMSIncluded),
			MonthlySantim: p.MonthlyETB * 100, AnnualSantim: model.PeriodPrice(p.MonthlyETB, model.CycleAnnual) * 100,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"towns": towns, "trial_days": model.TrialDays, "plans": options})
}

// apiPlans is what the landing page says of the plans.
func (s *Server) apiPlans(w http.ResponseWriter, _ *http.Request) {
	out := api.Plans{TrialDays: model.TrialDays, VatPercent: model.VATPercent, ExtraTextSantim: model.SMSOverageSantim, SupportEmail: s.cfg.SupportEmail, Plans: []api.PublicPlan{}}
	for _, p := range model.Plans {
		if p.Code == model.PlanTrial {
			continue
		}
		plan := api.PublicPlan{Code: p.Code, Label: p.Name, SelfServe: p.SelfServe, Drivers: int(p.MaxDrivers), Texts: int(p.SMSIncluded)}
		if p.MonthlyETB > 0 {
			monthly := int(p.MonthlyETB * 100)
			annual := int(model.PeriodPrice(p.MonthlyETB*100, model.CycleAnnual))
			plan.MonthlySantim, plan.AnnualSantim = &monthly, &annual
		}
		out.Plans = append(out.Plans, plan)
	}
	writeJSON(w, http.StatusOK, out)
}

func pendingSignup(ps identity.PendingSignup) api.PendingSignup {
	return api.PendingSignup{
		Company: ps.Company, City: ps.City, FullName: ps.FullName, Email: ps.Email, Phone: ps.Phone,
		Plan: ps.Plan, Cycle: ps.BillingCycle,
	}
}

func (s *Server) apiPendingSignup(w http.ResponseWriter, r *http.Request) {
	ps, err := s.svc.Tenants.PendingSignup(r.Context(), s.signupToken(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, pendingSignup(ps))
}

func (s *Server) apiSignup(w http.ResponseWriter, r *http.Request) {
	var in api.NewSignup
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	token, err := s.svc.Tenants.StartSignup(r.Context(), service.SignupInput{
		Company: in.Company, City: deref(in.City), AdminName: in.FullName, Email: in.Email, Phone: in.Phone,
		Password: in.Password, Plan: deref(in.Plan), Cycle: deref(in.Cycle),
	})
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	ps, err := s.svc.Tenants.PendingSignup(r.Context(), token)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.setSignupCookie(w, token)
	writeJSON(w, http.StatusCreated, pendingSignup(ps))
}

func (s *Server) apiSignupVerify(w http.ResponseWriter, r *http.Request) {
	var in api.VerifySignupJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	res, err := s.svc.Tenants.CompleteSignup(r.Context(), s.signupToken(r), in.Code, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.clearSignupCookie(w)
	var out api.SignedIn
	if res.Invoice != nil {
		out.InvoiceId = (*types.UUID)(&res.Invoice.ID.Bytes)
	}
	s.signedIn(w, res.LoginResult, time.Time{}, out)
}

func (s *Server) apiSignupResend(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Tenants.ResendSignupCode(r.Context(), s.signupToken(r)); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in api.ForgotPasswordJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	sent, err := s.svc.Auth.RequestReset(r.Context(), in.Identifier, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"by": sent.By, "to": sent.To})
}

func (s *Server) apiPasswordReset(w http.ResponseWriter, r *http.Request) {
	who, err := s.svc.Auth.PasswordResetFor(r.Context(), chi.URLParam(r, "token"))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": who.Name, "email": who.Email})
}

func (s *Server) apiResetPassword(w http.ResponseWriter, r *http.Request) {
	var in api.ResetPasswordJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	res, err := s.svc.Auth.ResetPassword(r.Context(), chi.URLParam(r, "token"), in.NewPassword, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.signedIn(w, res, time.Time{}, api.SignedIn{})
}

func (s *Server) apiResetPasswordByCode(w http.ResponseWriter, r *http.Request) {
	var in api.ResetPasswordByCodeJSONBody
	if err := decodeJSON(r, &in); err != nil {
		s.apiError(w, r, err)
		return
	}
	res, err := s.svc.Auth.ResetPasswordByCode(r.Context(), in.Phone, in.Code, in.NewPassword, clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	s.signedIn(w, res, time.Time{}, api.SignedIn{})
}

func (s *Server) apiVerifyEmail(w http.ResponseWriter, r *http.Request) {
	email, err := s.svc.Auth.VerifyEmail(r.Context(), chi.URLParam(r, "token"), clientInfo(r))
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"email": email})
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	out := api.Me{
		Role: roleCode(p), MustChangePassword: p.MustChangeCredential, TimeZone: s.cfg.Timezone.String(),
		Actions: []string{}, Simulated: []string{},
	}
	out.Person.Id, out.Person.Name, out.Person.Phone = p.UserID.Bytes, p.Name, p.Phone
	out.Person.Email, out.Person.EmailConfirmed = p.Email, p.EmailVerified
	nav := service.NavigationOf(p)
	out.Navigation = make([]api.NavSection, len(nav))
	for i, n := range nav {
		out.Navigation[i] = api.NavSection{Section: n.Section, Pages: n.Pages}
	}

	if p.IsPlatformAdmin() {
		n, err := s.svc.Support.Waiting(r.Context())
		if err != nil {
			s.apiError(w, r, err)
			return
		}
		out.Counts.Support = int(n)
		writeJSON(w, http.StatusOK, out)
		return
	}

	n, err := s.svc.Alerts.Unread(r.Context(), p)
	if err != nil {
		s.apiError(w, r, err)
		return
	}
	out.Counts.Alerts = int(n)
	out.Company = &api.MyCompany{Id: p.TenantID.Bytes, Name: p.TenantName}
	st := service.StandingOf(p, time.Now())
	out.Standing = standing(st, p.CanManageCompany())
	if !st.ReadOnly() && !p.MustChangeCredential {
		out.Actions = append(out.Actions, "book_shipment")
	}
	if p.CanManageCompany() {
		out.Simulated = s.simulated()
	}
	writeJSON(w, http.StatusOK, out)
}

// simulated is what only pretends to work on this server.
func (s *Server) simulated() []string {
	out := []string{}
	for _, m := range []struct {
		what string
		mock bool
	}{{"sms", s.mockSMS}, {"email", s.mockMail}, {"payments", s.mockPay}} {
		if m.mock {
			out = append(out, m.what)
		}
	}
	return out
}

// standing is a company's standing as the API sends it. Only someone who
// can put it right is offered the way to.
func standing(st service.Standing, canManage bool) *api.Standing {
	out := &api.Standing{
		State: st.State, ReadOnly: st.ReadOnly(), DaysLeft: st.DaysLeft,
		TrialEndsAt: utcSet(st.TrialEnds), EndsAt: utcSet(st.Ends), ReadOnlyAt: utcSet(st.ReadOnlyAt),
	}
	if st.DebtNumber != "" {
		out.Invoice = &api.StandingInvoice{Number: st.DebtNumber, DueAt: st.DebtDue.UTC()}
	}
	if a := st.Action(); a != "" && canManage {
		out.Action = &a
	}
	return out
}

// utcSet is utc for a time whose zero value means none.
func utcSet(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return utc(&t)
}
