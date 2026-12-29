package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/pkg/hash"
)

var (
	theirForm = domain.SignUp{
		Company: " Gondar  Express", City: "gondar", Password: password, Plan: "starter", Cycle: "annual",
		Admin: domain.Details{Name: "Tigist Alemu", Phone: "+251 911 23 45 67", Email: "Tigist@example.com"},
	}
	// gondar is that form, waiting for its code.
	gondar = store.PendingSignup{
		ID: uuid.New(), Company: "Gondar Express", City: "Gondar", FullName: "Tigist Alemu", Email: "tigist@example.com",
		Phone: number, PasswordHash: "hashed", Plan: "starter", BillingCycle: "annual",
	}
	waiting = identity.WaitingSignUp{
		Company: "Gondar Express", City: "Gondar", Admin: "Tigist Alemu", Email: "tigist@example.com", Phone: number,
		Plan: "starter", Cycle: "annual",
	}
)

func TestStartingASignUp(t *testing.T) {
	t.Parallel() // passwords take long to hash
	p := someone(domain.RoleAdmin)
	token, got, err := p.signUp().Start(t.Context(), theirForm)
	if err != nil || got != waiting {
		t.Fatalf("%+v, %v", got, err)
	}
	kept := p.args["CreatePendingSignup"]
	if h, _ := kept[6].(string); kept[0] != HashToken(token) || !hash.CheckPassword(password, h) || kept[9] != now.Add(time.Hour) {
		t.Errorf("kept %v", kept)
	}
	if len(p.texted) != 1 || !strings.HasPrefix(p.texted[0].Body, "Kiflet: your sign-up code is ") || p.texted[0].Phone != number {
		t.Errorf("texted %v", p.texted)
	}
	// Nobody is told yet that somebody has the number.
	if p.asked("GetUserByPhone") || p.asked("GetUserByEmail") {
		t.Errorf("asked who has an account: %v", p.ran)
	}

	slices.Sort(p.ran)
	for _, query := range slices.Compact(p.ran) {
		p := someone(domain.RoleAdmin)
		p.fails = map[string]error{query: errLost}
		if token, _, err := p.signUp().Start(t.Context(), theirForm); !errors.Is(err, errLost) || token != "" {
			t.Errorf("%s fails: %v", query, err)
		}
	}

	p = someone(domain.RoleAdmin)
	if _, _, err := p.signUp().Start(t.Context(), domain.SignUp{}); err == nil || len(p.ran) > 0 {
		t.Errorf("an empty form: %v, %v", err, p.ran)
	}
}

func TestAWaitingSignUp(t *testing.T) {
	p := someone(domain.RoleAdmin)
	if _, err := p.signUp().Waiting(t.Context(), "token"); !errors.Is(err, identity.ErrSignUpExpired) {
		t.Errorf("none: %v", err)
	}
	if err := p.signUp().Resend(t.Context(), "token"); !errors.Is(err, identity.ErrSignUpExpired) || len(p.texted) > 0 {
		t.Errorf("another code for none: %v", err)
	}
	p.waiting = gondar
	if got, err := p.signUp().Waiting(t.Context(), "token"); err != nil || got != waiting {
		t.Errorf("%+v, %v", got, err)
	}
	if err := p.signUp().Resend(t.Context(), "token"); err != nil || len(p.texted) != 1 {
		t.Errorf("another code: %v, %v", err, p.texted)
	}
}

// newcomer is a sign-up whose code came, by someone nobody knows yet.
func newcomer() *played {
	p := someone(domain.RoleAdmin).sent(identity.CodeSignup)
	p.nobody, p.waiting = true, gondar
	return p
}

func TestCompletingASignUp(t *testing.T) {
	for plan, chosen := range map[string]string{"starter": "starter annual", "trial": "", "": ""} {
		p := newcomer()
		p.waiting.Plan = plan
		got, err := p.signUp().Complete(t.Context(), "token", " 123456 ", browser)
		if err != nil || got.Token == "" || p.chosen != chosen || (got.Invoice != nil) != (chosen != "") {
			t.Fatalf("%q: %+v, %v, chose %q", plan, got, err, p.chosen)
		}
		want := tenancy.NewCompany{
			Name: "Gondar Express", City: "Gondar", ContactPhone: number, ContactEmail: "tigist@example.com",
			Plan: "trial", MaxDrivers: 10, TrialEndsAt: now.Add(14 * 24 * time.Hour),
		}
		if !slices.Equal(p.made, []tenancy.NewCompany{want}) {
			t.Errorf("made %+v", p.made)
		}
		admin := p.args["CreateUser"]
		if h, _ := admin[5].(*string); admin[1] != domain.RoleAdmin || h == nil || *h != "hashed" || admin[7] != false {
			t.Errorf("its admin %v", admin)
		}
		if len(p.emailed) != 1 || p.emailed[0].Paragraphs[0] !=
			"Welcome to Kiflet. Gondar Express is set up, with a free trial for the next 14 days." {
			t.Errorf("emailed %v", p.emailed)
		}
		if !slices.Equal(p.did(), []audit.Action{"company_signup"}) || p.audited[0].EntityID != p.company.ID || p.audited[0].IP != browser.IP {
			t.Errorf("recorded %+v", p.audited)
		}
		if !p.asked("DeletePendingSignup") || !p.asked("ConsumeVerificationCode") {
			t.Errorf("the sign-up and its code stay: %v", p.ran)
		}
	}

	// A plan that can't be chosen leaves the company on its trial.
	p := newcomer()
	p.fails = map[string]error{"ChoosePlan": errLost}
	if got, err := p.signUp().Complete(t.Context(), "token", "123456", browser); err != nil || got.Invoice != nil {
		t.Errorf("a plan that fails: %+v, %v", got, err)
	}
}

func TestNotCompletingASignUp(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(p *played)
		code string
		want string
	}{
		"expired":      {func(p *played) { p.waiting = store.PendingSignup{} }, "123456", says(identity.ErrSignUpExpired)},
		"a wrong code": {func(*played) {}, "654321", "code: That code is wrong or has expired. Request a new one."},
		"the address is somebody's": {
			func(p *played) { p.nobody = false }, "123456",
			": Someone is already registered with this email address. Sign in, or reset your password from the sign-in page. " +
				"To register another company, start again with a different address.",
		},
		"the number is somebody's": {
			func(p *played) { p.nobody, p.onlyByPhone = false, true }, "123456",
			": Someone is already registered with this phone number. Sign in, or start again with a different number.",
		},
	} {
		p := newcomer()
		c.set(p)
		if _, err := p.signUp().Complete(t.Context(), "token", c.code, browser); says(err) != c.want || p.committed || len(p.made) > 0 {
			t.Errorf("%s: %v, made %v", name, err, p.made)
		}
	}
}

func TestRegisteringACompany(t *testing.T) {
	t.Parallel() // passwords take long to hash
	p := someone(domain.RoleAdmin)
	in, err := p.signUp().Register(t.Context(), theirForm, browser)
	if err != nil || in.Token == "" || len(p.made) != 1 || !p.asked("SetEmailVerified") || len(p.emailed)+len(p.texted) > 0 {
		t.Errorf("%+v, %v, ran %v", in, err, p.ran)
	}
	p = someone(domain.RoleAdmin)
	if _, err := p.signUp().Register(t.Context(), domain.SignUp{}, browser); err == nil || len(p.ran) > 0 {
		t.Errorf("an empty form: %v, ran %v", err, p.ran)
	}
}

// TestWhenMakingACompanyFails at each step in turn: there is a company with its
// admin, or nothing at all.
func TestWhenMakingACompanyFails(t *testing.T) {
	t.Parallel() // passwords take long to hash
	for name, call := range map[string]func(p *played) error{
		"with the code": func(p *played) error {
			_, err := p.signUp().Complete(t.Context(), "token", "123456", browser)
			return err
		},
		"without one": func(p *played) error {
			_, err := p.signUp().Register(t.Context(), theirForm, browser)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			good := newcomer()
			if err := call(good); err != nil {
				t.Fatal(err)
			}
			slices.Sort(good.ran)
			for _, query := range slices.Compact(good.ran) {
				if query == "ChoosePlan" {
					continue // the company is there without it
				}
				p := newcomer()
				p.fails = map[string]error{query: errLost}
				// Signing in comes after the company is saved.
				after := query == "CreateSession" || query == "GetSessionPrincipal"
				if err := call(p); !errors.Is(err, errLost) || p.committed != after {
					t.Errorf("%s fails: %v, saved: %v", query, err, p.committed)
				}
			}
		})
	}
}
