package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/identity"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/internal/service"
)

// The operations of signing in, signing up and choosing a new password,
// and what the dashboard's frame shows (GET /me), for Kiflet/web.

// mountSessionAPI adds them to /api/v1.
func (s *Server) mountSessionAPI(r chi.Router, signIn, lookup, strict func(http.Handler) http.Handler) {
	r.Group(func(r chi.Router) {
		r.Use(appOnly)
		r.With(signIn).Post("/session", s.ops.SignIn)
		r.With(s.maybeSession).Delete("/session", s.ops.SignOut)

		r.Get("/plans", s.apiPlans)
		r.Get("/signup/options", s.apiSignupOptions)
		r.Get("/signup", s.apiPendingSignup)
		r.With(strict).Post("/signup", s.apiSignup)
		r.With(strict).Post("/signup/verify", s.apiSignupVerify)
		r.With(strict).Post("/signup/resend", s.apiSignupResend)

		r.With(strict).Post("/password/forgot", s.ops.ForgotPassword)
		r.With(lookup).Get("/password/reset/{token}", s.ops.GetPasswordReset)
		r.With(strict).Post("/password/reset/{token}", s.ops.ResetPassword)
		r.With(strict).Post("/password/reset-phone", s.ops.ResetPasswordByCode)
		r.With(lookup).Post("/email/verify/{token}", s.ops.VerifyEmail)

		r.With(s.requireSession).Get("/me", s.apiMe)
	})
}

// requireSession lets in someone signed in to the dashboard. It answers as
// the API does, where the pages' requireStaff sends them to sign in.
func (s *Server) requireSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(identityhttp.CookieName)
		if err != nil {
			writeJSONError(w, r, http.StatusUnauthorized, "unauthorized", "Sign in required.")
			return
		}
		p, err := s.sessions.Authenticate(r.Context(), c.Value, identity.SessionWeb)
		if err != nil {
			if _, ended := service.AsError(err); ended {
				http.SetCookie(w, s.cookies.Ended())
			}
			s.apiError(w, r, err)
			return
		}
		next.ServeHTTP(w, withPrincipal(r, p))
	})
}

// maybeSession is requireSession for signing out, which someone whose session
// has already ended may ask for too. When it can't tell, the request fails
// and the cookie stays, to try again.
func (s *Server) maybeSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(identityhttp.CookieName); err == nil {
			p, err := s.sessions.Authenticate(r.Context(), c.Value, identity.SessionWeb)
			if _, ended := service.AsError(err); err != nil && !ended {
				s.apiError(w, r, err)
				return
			}
			if err == nil {
				r = withPrincipal(r, p)
				r = r.WithContext(identity.WithActor(r.Context(), actor(r)))
			}
		}
		next.ServeHTTP(w, r)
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
	out := api.Plans{TrialDays: model.TrialDays, VatPercent: model.VATPercent, ExtraTextSantim: model.SMSOverageSantim, SupportEmail: s.cfg.Support.Email, Plans: []api.PublicPlan{}}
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
	http.SetCookie(w, s.cookies.For(res.Token, time.Time{}))
	out := identityhttp.Welcome(res.Principal)
	if res.Invoice != nil {
		out.InvoiceId = &res.Invoice.ID
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) apiSignupResend(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Tenants.ResendSignupCode(r.Context(), s.signupToken(r)); err != nil {
		s.apiError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request) {
	p := principal(r)
	out := api.Me{
		Role: identityhttp.Welcome(p).Role, MustChangePassword: p.MustChangeCredential, TimeZone: s.cfg.Timezone.String(),
		Actions: []string{}, Simulated: []string{},
	}
	out.Person.Id, out.Person.Name, out.Person.Phone = p.UserID, p.Name, p.Phone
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
	out.Company = &api.MyCompany{Id: p.TenantID, Name: p.TenantName}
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
