package app

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/notify"
)

// TestSendingACode is how many a number and the whole platform are sent. A
// number without an account behind it is counted like any other, and sent
// nothing.
func TestSendingACode(t *testing.T) {
	words := func(code string) string { return "Your code is " + code }
	for name, c := range map[string]struct {
		recent, today int64
		words         func(string) string
		want          error
		texts         int
	}{
		"the first":                      {0, 0, words, nil, 1},
		"the third in an hour":           {2, 50, words, nil, 1},
		"the fourth":                     {3, 50, words, identity.ErrCodeTooMany, 0},
		"80% of the day's":               {0, 79, words, nil, 1},
		"the day's last":                 {0, 99, words, nil, 1},
		"one more":                       {0, 100, words, identity.ErrCodesPaused, 0},
		"for nobody":                     {0, 0, nil, nil, 0},
		"for nobody, the fourth":         {3, 0, nil, identity.ErrCodeTooMany, 0},
		"for nobody, once none are left": {0, 100, nil, identity.ErrCodesPaused, 0},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone(domain.RoleDriver)
			p.recent, p.today = c.recent, c.today
			err := p.codes().Send(t.Context(), identity.NewCode{
				Phone: number, Purpose: identity.CodePINReset, TenantID: p.company.ID, Words: c.words,
			})
			if !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if p.committed != (c.want == nil) || p.asked("CreateVerificationCode") != (c.want == nil) || len(p.texted) != c.texts {
				t.Fatalf("after %v: %v", p.ran, p.texted)
			}
			if c.texts == 0 {
				return
			}
			text := p.texted[0]
			code := regexp.MustCompile(`\d{6}$`).FindString(text.Body)
			if code == "" || text.Phone != number || text.Purpose != notify.Code || text.TenantID != p.company.ID {
				t.Errorf("texted %+v", text)
			}
			// What is kept is no code, and is the one of this number and purpose.
			hash, _ := p.args["CreateVerificationCode"][2].(string)
			if strings.Contains(hash, code) || hash != p.codes().hash(number, identity.CodePINReset, code) ||
				hash == p.codes().hash(number, identity.CodeSignup, code) {
				t.Errorf("kept as %s", hash)
			}
		})
	}

	p := someone(domain.RoleDriver)
	p.today = 1_000_000
	c := NewCodes(CodesDeps{DB: p, Texts: p, Now: p.codes().now})
	if err := c.Send(t.Context(), identity.NewCode{Phone: number, Purpose: identity.CodeSignup, Words: words}); err != nil {
		t.Errorf("without a limit: %v", err)
	}
}

// TestCheckingACode is which are taken, and that each try counts.
func TestCheckingACode(t *testing.T) {
	for name, c := range map[string]struct {
		code string
		but  func(p *played)
		want error
	}{
		"right":                 {"123456", nil, nil},
		"wrong":                 {"654321", nil, identity.ErrCodeInvalid},
		"none was sent":         {"123456", func(p *played) { p.code.CodeHash = "" }, identity.ErrCodeInvalid},
		"for something else":    {"123456", func(p *played) { p.sent(identity.CodePINReset) }, identity.ErrCodeInvalid},
		"after five tries":      {"123456", func(p *played) { p.code.Attempts = 5 }, identity.ErrCodeAttempts},
		"used by someone first": {"123456", func(p *played) { p.used = true }, identity.ErrCodeInvalid},
		"not found out":         {"123456", func(p *played) { p.fails = map[string]error{"GetActiveVerificationCode": errLost} }, errLost},
		"not counted":           {"123456", func(p *played) { p.fails = map[string]error{"CountVerificationAttempt": errLost} }, errLost},
		"not used up":           {"123456", func(p *played) { p.fails = map[string]error{"ConsumeVerificationCode": errLost} }, errLost},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone(domain.RoleDriver).sent(identity.CodeTracking)
			if c.but != nil {
				c.but(p)
			}
			err := p.codes().Check(t.Context(), number, identity.CodeTracking, c.code)
			if !errors.Is(err, c.want) {
				t.Errorf("%v, want %v", err, c.want)
			}
			if c.want == nil && !p.asked("CountVerificationAttempt") {
				t.Errorf("the try isn't counted: %v", p.ran)
			}
		})
	}
}
