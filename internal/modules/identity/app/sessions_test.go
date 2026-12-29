package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
)

// TestHowLongASessionLasts is when a session ends, from its start and from
// each use.
func TestHowLongASessionLasts(t *testing.T) {
	const day = 24 * time.Hour
	for name, c := range map[string]struct {
		kind     identity.SessionKind
		remember bool
		// lasts from its start; from a use, it ends then again, or as it did.
		lasts   time.Duration
		extends bool
	}{
		"a driver's":               {identity.SessionAPI, false, 30 * day, true},
		"the office's":             {identity.SessionWeb, false, 8 * time.Hour, true},
		"the office's, remembered": {identity.SessionWeb, true, 30 * day, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone(domain.RoleAdmin)
			in, err := p.sessions().Start(t.Context(), p, identity.NewSession{
				UserID: p.person.ID, TenantID: p.company.ID, Kind: c.kind, Remember: c.remember,
				From: identity.ClientInfo{UserAgent: strings.Repeat("የ", 400), DeviceID: strings.Repeat("d", 101)},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !in.ExpiresAt.Equal(now.Add(c.lasts)) || in.Principal.UserID != p.person.ID {
				t.Errorf("until %s for %+v", in.ExpiresAt, in.Principal)
			}
			args := p.args["CreateSession"]
			if args[2] != HashToken(in.Token) || len(in.Token) < 43 {
				t.Errorf("the token %q is kept as %v", in.Token, args[2])
			}
			device, _ := args[3].(*string)
			agent, _ := args[4].(*string)
			if len(*device) != 100 || len([]rune(*agent)) != 300 || args[5] != (*string)(nil) {
				t.Errorf("kept of the phone: %d, %d, %v", len(*device), len([]rune(*agent)), args[5])
			}

			p.session.Remember, p.session.LastSeenAt = c.remember, new(now.Add(-61*time.Second))
			if _, err := p.sessions().Authenticate(t.Context(), in.Token, c.kind); err != nil {
				t.Fatal(err)
			}
			want := p.session.ExpiresAt
			if c.extends {
				want = now.Add(c.lasts)
			}
			if until, _ := p.args["TouchSession"][0].(time.Time); !until.Equal(want) {
				t.Errorf("used, it lasts until %s, want %s", until, want)
			}
		})
	}
}

// TestWhomASessionLetsIn is what a request's token opens.
func TestWhomASessionLetsIn(t *testing.T) {
	idle := new(now.Add(-8*time.Hour - time.Second))
	for name, c := range map[string]struct {
		kind identity.SessionKind
		but  func(p *played)
		want error
		// upkeep is what is written down of it.
		upkeep string
	}{
		"in use":        {identity.SessionWeb, nil, nil, ""},
		"just begun":    {identity.SessionAPI, func(p *played) { p.session.LastSeenAt = nil }, nil, "TouchSession"},
		"ended":         {identity.SessionWeb, func(p *played) { p.session.Kind = "" }, identity.ErrSessionEnded, ""},
		"unused":        {identity.SessionWeb, func(p *played) { p.session.LastSeenAt = idle }, identity.ErrSessionIdle, "RevokeSession"},
		"unused phone":  {identity.SessionAPI, func(p *played) { p.session.LastSeenAt = idle }, nil, "TouchSession"},
		"remembered":    {identity.SessionWeb, func(p *played) { p.session.LastSeenAt, p.session.Remember = idle, true }, nil, "TouchSession"},
		"deactivated":   {identity.SessionWeb, func(p *played) { p.session.UserActive = false }, identity.ErrDeactivated, "RevokeAllUserSessions"},
		"suspended":     {identity.SessionAPI, func(p *played) { p.session.TenantActive = false }, identity.Suspended("help@kiflet.example"), ""},
		"the operator":  {identity.SessionWeb, func(p *played) { p.session.TenantActive, p.session.Role = false, domain.RolePlatformAdmin }, nil, ""},
		"unanswered":    {identity.SessionWeb, func(p *played) { p.fails = map[string]error{"GetSessionPrincipal": errLost} }, errLost, ""},
		"upkeep failed": {identity.SessionAPI, func(p *played) { p.session.LastSeenAt, p.fails = idle, map[string]error{"TouchSession": errLost} }, nil, "TouchSession"},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone(domain.RoleAdmin)
			if c.but != nil {
				c.but(p)
			}
			who, err := p.sessions().Authenticate(t.Context(), "token", c.kind)
			if !same(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if (who != nil) != (c.want == nil) || who != nil && who.UserID != p.person.ID {
				t.Errorf("let in %+v", who)
			}
			want := []string{"GetSessionPrincipal"}
			if c.upkeep != "" {
				want = append(want, c.upkeep)
			}
			if !slices.Equal(p.ran, want) {
				t.Errorf("ran %v, want %v", p.ran, want)
			}
		})
	}
	if _, err := someone(domain.RoleAdmin).sessions().Authenticate(t.Context(), "", identity.SessionWeb); !errors.Is(err, identity.ErrSessionEnded) {
		t.Errorf("without a token: %v", err)
	}
}

// TestSessionsThatCannotBeAsked is every other call when the database doesn't
// answer.
func TestSessionsThatCannotBeAsked(t *testing.T) {
	ctx, id := t.Context(), uuid.New()
	p := someone(domain.RoleAdmin)
	p.fails = map[string]error{}
	for _, query := range []string{
		"SessionStillValid", "RevokeSessionByUser", "RevokeAllUserSessions", "RevokeOtherUserSessions", "DeleteExpiredSessions",
		"CreateSession",
	} {
		p.fails[query] = errLost
	}
	s := p.sessions()
	_, active := s.Active(ctx, id)
	_, start := s.Start(ctx, p, identity.NewSession{Kind: identity.SessionWeb})
	for name, err := range map[string]error{
		"active": active, "start": start, "end": s.End(ctx, id, id), "end all": s.EndAll(ctx, p, id),
		"end others": s.EndOthers(ctx, id, id), "delete": s.DeleteExpired(ctx),
	} {
		if !errors.Is(err, errLost) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
