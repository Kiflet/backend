package web

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/identity"
	identityhttp "github.com/kiflet/backend/internal/modules/identity/http"
	"github.com/kiflet/backend/internal/platform/api"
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
		r.Get("/signup/options", s.ops.GetSignupOptions)
		r.With(strict).Post("/signup", s.ops.StartSignup)
		r.Group(func(r chi.Router) {
			r.Use(identityhttp.ReadSignUp)
			r.Get("/signup", s.ops.GetSignup)
			r.With(strict).Post("/signup/verify", s.ops.VerifySignup)
			r.With(strict).Post("/signup/resend", s.ops.ResendSignupCode)
		})

		r.With(strict).Post("/password/forgot", s.ops.ForgotPassword)
		r.With(lookup).Get("/password/reset/{token}", s.ops.GetPasswordReset)
		r.With(strict).Post("/password/reset/{token}", s.ops.ResetPassword)
		r.With(strict).Post("/password/reset-phone", s.ops.ResetPasswordByCode)
		r.With(lookup).Post("/email/verify/{token}", s.ops.VerifyEmail)

		r.With(s.requireSession).Get("/me", s.ops.GetMe)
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

// Standing is a company's standing as the API sends it. Only someone who
// can put it right is offered the way to.
func Standing(st service.Standing, canManage bool) *api.Standing {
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
	return apihttp.UTC(&t)
}
