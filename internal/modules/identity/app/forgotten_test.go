package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/hash"
)

// TestForgetting a password or a PIN: what is sent, and that the answer is
// the same whether anything is.
func TestForgetting(t *testing.T) {
	const none, link, code = "nothing", "a link", "a code"
	for name, c := range map[string]struct {
		// with is what they typed at the office; a driver types a number.
		role, with string
		but        func(p *played)
		sent       string
	}{
		"by email":                          {domain.RoleAdmin, " Almaz@Example.com ", nil, link},
		"by phone":                          {domain.RoleDispatcher, "+251911234567", nil, code},
		"a driver":                          {domain.RoleDriver, "", nil, code},
		"no such address":                   {domain.RoleAdmin, address, func(p *played) { p.nobody = true }, none},
		"no such number":                    {domain.RoleAdmin, number, func(p *played) { p.nobody = true }, none},
		"no such driver":                    {domain.RoleDriver, "", func(p *played) { p.nobody = true }, none},
		"an address nobody confirmed":       {domain.RoleAdmin, address, func(p *played) { p.person.EmailVerifiedAt = nil }, none},
		"a fourth link in an hour":          {domain.RoleAdmin, address, func(p *played) { p.recent = 3 }, none},
		"deactivated, by email":             {domain.RoleAdmin, address, func(p *played) { p.person.IsActive = false }, none},
		"deactivated, by phone":             {domain.RoleAdmin, number, func(p *played) { p.person.IsActive = false }, none},
		"a deactivated driver":              {domain.RoleDriver, "", func(p *played) { p.person.IsActive = false }, none},
		"a driver, at the office, by email": {domain.RoleDriver, address, nil, none},
		"a driver, at the office, by phone": {domain.RoleDriver, number, nil, none},
		"no password to forget":             {domain.RoleAdmin, number, func(p *played) { p.person.PasswordHash = nil }, none},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone(c.role)
			if c.but != nil {
				c.but(p)
			}
			if c.with == "" {
				if err := p.access().ForgotPIN(t.Context(), number); err != nil {
					t.Fatal(err)
				}
			} else {
				want := identity.ResetSent{By: identity.ResetBySMS, To: number}
				if strings.Contains(c.with, "@") {
					want = identity.ResetSent{By: identity.ResetByEmail, To: address}
				}
				if got, err := p.access().ForgotPassword(t.Context(), c.with, browser); err != nil || got != want {
					t.Fatalf("answered %+v, %v, want %+v", got, err, want)
				}
			}
			sent := none
			if len(p.texted) == 1 && p.texted[0].Purpose == notify.Code && p.texted[0].TenantID == p.company.ID &&
				strings.HasPrefix(p.texted[0].Body, "Kiflet: your ") {
				sent = code
			}
			if len(p.emailed) == 1 && p.emailed[0].Purpose == notify.EmailPasswordReset && p.emailed[0].To == address {
				sent = link
			}
			if sent != c.sent || len(p.texted)+len(p.emailed) > 1 {
				t.Errorf("sent %s, want %s: %v %v", sent, c.sent, p.texted, p.emailed)
			}
		})
	}

	for with, field := range map[string]string{"": "identifier", "almaz@": "identifier", "A <a@b.c>": "identifier", "12": "identifier"} {
		p := someone(domain.RoleAdmin)
		_, err := p.access().ForgotPassword(t.Context(), with, browser)
		if e, ok := apperror.As(err); !ok || e.Field != field || len(p.ran) != 0 {
			t.Errorf("%q: %v, after %v", with, err, p.ran)
		}
	}
	p := someone(domain.RoleDriver)
	if e, ok := apperror.As(p.access().ForgotPIN(t.Context(), "12")); !ok || e.Field != "phone" {
		t.Errorf("a driver's number that isn't one: %v", e)
	}
}

// ways to reset a password or a PIN.
type way struct {
	role    string
	purpose identity.CodePurpose
	chosen  string
	query   string
	reset   func(t *testing.T, p *played, number, chosen string) (*identity.SignedIn, error)
}

var ways = map[string]way{
	"a link": {domain.RoleAdmin, "", "another-horse-2", "ResetUserPassword",
		func(t *testing.T, p *played, _, chosen string) (*identity.SignedIn, error) {
			return p.access().ResetByLink(t.Context(), "token", chosen, browser)
		}},
	"a code": {domain.RoleAdmin, identity.CodePasswordReset, "another-horse-2", "UpdatePassword",
		func(t *testing.T, p *played, number, chosen string) (*identity.SignedIn, error) {
			return p.access().ResetByCode(t.Context(), number, " 123456 ", chosen, browser)
		}},
	"a driver's code": {domain.RoleDriver, identity.CodePINReset, "7391", "UpdatePIN",
		func(t *testing.T, p *played, number, chosen string) (*identity.SignedIn, error) {
			return p.access().ResetPIN(t.Context(), number, " 123456 ", chosen, browser)
		}},
}

// TestResetting is that whoever resets is signed in there, and out everywhere
// else.
func TestResetting(t *testing.T) {
	for name, w := range ways {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := someone(w.role).sent(w.purpose)
			in, err := w.reset(t, p, number, w.chosen)
			if err != nil || in.Token == "" {
				t.Fatalf("%+v, %v", in, err)
			}
			h, _ := p.args[w.query][len(p.args[w.query])-1].(*string)
			if h == nil {
				h, _ = p.args[w.query][1].(*string)
			}
			if h == nil || !hash.CheckPassword(w.chosen, *h) {
				t.Errorf("kept %v", p.args[w.query])
			}
			ended, began := slices.Index(p.ran, "RevokeAllUserSessions"), slices.Index(p.ran, "CreateSession")
			if ended < 0 || began < ended || !p.committed || len(p.did()) != 1 || !strings.HasSuffix(string(p.did()[0]), "_reset") {
				t.Errorf("ran %v, recorded %v", p.ran, p.did())
			}
			if w.purpose == "" && !p.asked("ExpireEmailTokens") {
				t.Error("the other links still work")
			}
		})
	}
}

// TestNotResetting is who can't, and that nothing is changed then.
func TestNotResetting(t *testing.T) {
	suspended := identity.Suspended("help@kiflet.example")
	for name, c := range map[string]struct {
		way    string
		number string
		chosen string
		but    func(p *played)
		want   error
		field  string
	}{
		"a link that is none":         {"a link", "", "", func(p *played) { p.link.Email = "" }, identity.ErrLinkExpired, ""},
		"a link to an old address":    {"a link", "", "", func(p *played) { p.link.CurrentEmail = new("new@example.com") }, identity.ErrLinkExpired, ""},
		"a link to no address now":    {"a link", "", "", func(p *played) { p.link.CurrentEmail = nil }, identity.ErrLinkExpired, ""},
		"a link of someone inactive":  {"a link", "", "", func(p *played) { p.link.IsActive = false }, identity.ErrLinkExpired, ""},
		"a link of a driver":          {"a link", "", "", func(p *played) { p.link.Role = domain.RoleDriver }, identity.ErrLinkExpired, ""},
		"a link, suspended":           {"a link", "", "", func(p *played) { p.company.Active = false }, suspended, ""},
		"a link, a short password":    {"a link", "", "short", nil, nil, "new_password"},
		"a code, a short password":    {"a code", "", "short", nil, nil, "new_password"},
		"a code, a number that isn't": {"a code", "12", "", nil, nil, "phone"},
		"a code, a wrong one":         {"a code", "", "", func(p *played) { p.code.CodeHash = "another" }, identity.ErrCodeInvalid, ""},
		"a code used meanwhile":       {"a code", "", "", func(p *played) { p.used = true }, identity.ErrCodeInvalid, ""},
		"a code, nobody":              {"a code", "", "", func(p *played) { p.nobody = true }, identity.ErrCodeInvalid, ""},
		"a code, a driver":            {"a code", "", "", func(p *played) { p.person.Role = domain.RoleDriver }, identity.ErrCodeInvalid, ""},
		"a code, suspended":           {"a code", "", "", func(p *played) { p.company.Active = false }, suspended, ""},
		"a driver, an easy PIN":       {"a driver's code", "", "1111", nil, nil, "new_pin"},
		"a driver, no number":         {"a driver's code", "12", "", nil, nil, "phone"},
		"a driver, a wrong code":      {"a driver's code", "", "", func(p *played) { p.code.CodeHash = "another" }, identity.ErrCodeInvalid, ""},
		"a driver, nobody":            {"a driver's code", "", "", func(p *played) { p.nobody = true }, identity.ErrCodeInvalid, ""},
		"a driver, deactivated":       {"a driver's code", "", "", func(p *played) { p.person.IsActive = false }, identity.ErrCodeInvalid, ""},
		"a driver, who isn't one":     {"a driver's code", "", "", func(p *played) { p.person.Role = domain.RoleAdmin }, identity.ErrCodeInvalid, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := ways[c.way]
			p := someone(w.role).sent(w.purpose)
			if c.but != nil {
				c.but(p)
			}
			if c.number == "" {
				c.number = number
			}
			if c.chosen == "" {
				c.chosen = w.chosen
			}
			in, err := w.reset(t, p, c.number, c.chosen)
			if in != nil || c.want != nil && !same(err, c.want) {
				t.Errorf("%v, want %v", err, c.want)
			}
			if e, ok := apperror.As(err); c.want == nil && (!ok || e.Field != c.field) {
				t.Errorf("%v, want one about %s", err, c.field)
			}
			if p.committed || p.asked(w.query) || p.asked("CreateSession") || len(p.did()) != 0 {
				t.Errorf("not reset, and yet: %v", p.ran)
			}
		})
	}
}

func TestResetFor(t *testing.T) {
	p := someone(domain.RoleAdmin)
	got, err := p.access().ResetFor(t.Context(), "token")
	if err != nil || got != (identity.ResetFor{Name: "Almaz", Email: address}) {
		t.Errorf("%+v, %v", got, err)
	}
	if p.args["GetEmailToken"][0] != HashToken("token") || !slices.Equal(p.ran, []string{"GetEmailToken"}) {
		t.Errorf("looking uses it up: %v", p.ran)
	}
}

// TestConfirmingAnAddress with the link sent to it, once or again.
func TestConfirmingAnAddress(t *testing.T) {
	for name, c := range map[string]struct {
		again bool
		did   []audit.Action
	}{"once": {false, []audit.Action{"email_verified"}}, "again": {true, nil}} {
		p := someone(domain.RoleAdmin)
		p.used = c.again
		got, err := p.access().ConfirmEmail(t.Context(), "token", browser)
		if err != nil || got != address || !slices.Equal(p.did(), c.did) {
			t.Errorf("%s: %q, %v, recorded %v", name, got, err, p.did())
		}
	}
	p := someone(domain.RoleAdmin)
	p.link.CurrentEmail = new("new@example.com")
	if _, err := p.access().ConfirmEmail(t.Context(), "token", browser); !errors.Is(err, identity.ErrLinkExpired) || p.asked("SetEmailVerified") {
		t.Errorf("an old address: %v", err)
	}
}

// TestAskingToConfirm is the email with the link, and when none is sent.
func TestAskingToConfirm(t *testing.T) {
	ask := func(p *played, why string) error {
		return p.InTx(t.Context(), func(ctx context.Context, tx *database.Tx) error {
			return p.access().askToConfirm(ctx, tx, accountOf(p.person), why)
		})
	}
	for why, paragraphs := range map[string]int{"": 3, "Welcome.": 4} {
		p := someone(domain.RoleAdmin)
		if err := ask(p, why); err != nil || len(p.emailed) != 1 {
			t.Fatalf("%v, sent %v", err, p.emailed)
		}
		m, args := p.emailed[0], p.args["CreateEmailToken"]
		link := m.Paragraphs[len(m.Paragraphs)-2]
		token, ok := strings.CutPrefix(link, "https://kiflet.example/verify-email/")
		if !ok || args[4] != HashToken(token) || args[3] != address || args[5] != now.Add(7*24*time.Hour) {
			t.Errorf("the link %s, kept as %v", link, args)
		}
		if m.To != address || m.Purpose != notify.EmailVerification || len(m.Paragraphs) != paragraphs || !strings.HasPrefix(m.Paragraphs[0]+" ", why) {
			t.Errorf("emailed %+v", m)
		}
	}
	p := someone(domain.RoleDriver)
	p.person.Email = nil
	if err := ask(p, ""); err != nil || len(p.emailed) != 0 {
		t.Errorf("without an address: %v, %v", err, p.emailed)
	}
}

func TestAskingForAnotherLink(t *testing.T) {
	for name, c := range map[string]struct {
		but  func(p *played)
		kind apperror.Kind
	}{
		"no address":        {func(p *played) { p.person.Email = nil }, apperror.KindInvalid},
		"already confirmed": {func(p *played) { p.person.EmailVerifiedAt = &now }, apperror.KindConflict},
		"three sent":        {func(p *played) { p.recent = 3 }, apperror.KindLimit},
		"nobody":            {func(p *played) { p.nobody = true }, apperror.KindNotFound},
	} {
		p := someone(domain.RoleAdmin)
		p.person.EmailVerifiedAt = nil
		c.but(p)
		err := p.access().ResendConfirmation(t.Context(), p.actor())
		if e, ok := apperror.As(err); !ok || e.Kind != c.kind || len(p.emailed) != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	p := someone(domain.RoleAdmin)
	p.person.EmailVerifiedAt, p.recent = nil, 2
	if err := p.access().ResendConfirmation(t.Context(), p.actor()); err != nil || len(p.emailed) != 1 {
		t.Errorf("a third: %v, %v", err, p.emailed)
	}
}

// TestSomeoneOfNoCompany can't be signed in: their company is gone.
func TestSomeoneOfNoCompany(t *testing.T) {
	p := someone(domain.RoleDriver)
	p.company.ID = uuid.New()
	if _, err := p.access().SignInDriver(t.Context(), number, pin, browser); err == nil || p.asked("CreateSession") {
		t.Errorf("signed in: %v", err)
	}
}
