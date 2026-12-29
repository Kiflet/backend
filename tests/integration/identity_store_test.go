//go:build integration

package integration

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	"github.com/kiflet/backend/internal/modules/identity"
	identityapp "github.com/kiflet/backend/internal/modules/identity/app"
	identitydomain "github.com/kiflet/backend/internal/modules/identity/domain"
	identitystore "github.com/kiflet/backend/internal/modules/identity/store"
	tenancyapp "github.com/kiflet/backend/internal/modules/tenancy/app"
)

// accessOf is the identity module's use cases on the tests' database, which
// shows them every company's rows: what keeps companies apart is the queries.
func accessOf() (*identityapp.Access, *identityapp.Sessions) {
	quiet := slog.New(slog.DiscardHandler)
	log := auditapp.NewLog(quiet)
	sessions := identityapp.NewSessions(identityapp.SessionsDeps{DB: pool, Now: time.Now, Log: quiet})
	return identityapp.NewAccess(identityapp.AccessDeps{
		DB: inTx{pool}, Sessions: sessions, Audit: log, Now: time.Now,
		Companies: tenancyapp.NewCompanies(tenancyapp.CompaniesDeps{DB: inTx{pool}, Audit: log}),
	}), sessions
}

// TestAccessOfAnotherCompany (FR-002, FR-004): an administrator gives no one
// of another company a PIN or a password, and nobody changes another's.
func TestAccessOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Giving Freight"), e.company("Kept Freight")
	driver, _, _ := theirs.addDriver("Kept Driver")
	ctx, us, them := t.Context(), uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	owner := scalar[uuid.UUID](t, `SELECT id FROM users WHERE email = $1`, theirs.email)
	stored := func() string {
		return scalar[string](t, `SELECT jsonb_agg(to_jsonb(u) ORDER BY id)::text FROM users u WHERE tenant_id = $1`, them)
	}
	was := stored()
	access, sessions := accessOf()

	admin := identity.Actor{UserID: uuid.New(), TenantID: us, Role: "admin"}
	for who, id := range map[string]uuid.UUID{"a driver": uuid.MustParse(driver), "the owner": owner} {
		if _, err := access.GiveTemporary(ctx, admin, id); !errors.Is(err, identity.ErrNoUser) {
			t.Errorf("a temporary one for %s of theirs: %v", who, err)
		}
	}
	mixed := identity.Actor{UserID: owner, TenantID: us, Role: "admin"}
	if err := access.ChangePassword(ctx, mixed, uuid.Nil, "correct-horse-1", "another-horse-2"); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("another password: %v", err)
	}
	if err := access.ResendConfirmation(ctx, mixed); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("another link: %v", err)
	}

	if now := stored(); now != was {
		t.Errorf("after what was refused, theirs were %s and are %s", was, now)
	}

	q := identitystore.New(pool)
	email := scalar[string](t, `SELECT email FROM users WHERE id = $1`, owner)
	exec(t, `UPDATE users SET email_verified_at = NULL WHERE id = $1`, owner)
	was = stored()
	if n, err := q.SetEmailVerified(ctx, identitystore.SetEmailVerifiedParams{ID: owner, TenantID: us, Email: &email}); err != nil || n != 0 {
		t.Errorf("their address, confirmed by us: %d, %v", n, err)
	}
	if err := q.ResetUserPassword(ctx, identitystore.ResetUserPasswordParams{ID: owner, TenantID: us, PasswordHash: new("x")}); err != nil {
		t.Error(err)
	}
	if now := stored(); now != was {
		t.Errorf("theirs were %s and are %s", was, now)
	}

	// A session ends for the person it is of, and nobody else.
	session := scalar[uuid.UUID](t, `SELECT id FROM sessions WHERE user_id = $1 AND revoked_at IS NULL LIMIT 1`, owner)
	us1 := scalar[uuid.UUID](t, `SELECT id FROM users WHERE email = $1`, ours.email)
	for name, end := range map[string]func() error{
		"one":    func() error { return sessions.End(ctx, us1, session) },
		"others": func() error { return sessions.EndOthers(ctx, us1, uuid.New()) },
		"all":    func() error { return sessions.EndAll(ctx, pool, us1) },
	} {
		if err := end(); err != nil {
			t.Error(err)
		}
		if ok, err := sessions.Active(ctx, session); err != nil || !ok {
			t.Errorf("we ended %s of ours, and theirs is over: %t, %v", name, ok, err)
		}
	}
	if list, err := sessions.List(ctx, us1); err != nil || len(list) != 0 {
		t.Errorf("we are still signed in: %+v, %v", list, err)
	}
	if list, err := sessions.List(ctx, owner); err != nil || len(list) != 1 || list[0].ID != session {
		t.Errorf("their sessions: %+v, %v", list, err)
	}
}

// TestLinksOfAnotherCompany (FR-002): a link sent by email is counted and used
// up for the person it was sent to.
func TestLinksOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ctx, q := t.Context(), identitystore.New(pool)
	us := uuid.MustParse(e.company("Linking Freight").tenant())
	theirs := e.company("Linked Freight")
	them, owner := uuid.MustParse(theirs.tenant()), scalar[uuid.UUID](t, `SELECT id FROM users WHERE email = $1`, theirs.email)
	token := uuid.NewString()
	err := q.CreateEmailToken(ctx, identitystore.CreateEmailTokenParams{
		TenantID: them, UserID: owner, Purpose: "password_reset", Email: theirs.email,
		TokenHash: identityapp.HashToken(token), ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	count := func(company uuid.UUID) int64 {
		n, err := q.CountEmailTokensSince(ctx, identitystore.CountEmailTokensSinceParams{
			TenantID: company, UserID: owner, Purpose: "password_reset", CreatedAt: time.Now().Add(-time.Hour),
		})
		if err != nil {
			t.Error(err)
		}
		return n
	}
	if ours, others := count(us), count(them); ours != 0 || others != 1 {
		t.Errorf("sent by us %d and by them %d, want none and 1", ours, others)
	}
	access, _ := accessOf()
	works := func() bool {
		who, err := access.ResetFor(ctx, token)
		if err != nil && !errors.Is(err, identity.ErrLinkExpired) {
			t.Error(err)
		}
		return who.Email == theirs.email
	}
	for _, c := range []struct {
		company uuid.UUID
		works   bool
	}{{us, true}, {them, false}} {
		err := q.ExpireEmailTokens(ctx, identitystore.ExpireEmailTokensParams{TenantID: c.company, UserID: owner, Purpose: "password_reset"})
		if got := works(); err != nil || got != c.works {
			t.Errorf("used up by %s: works %t, %v", c.company, got, err)
		}
	}
}

// TestPeopleOfAnotherCompany (FR-004): an administrator sees and changes the
// people of their own company alone.
func TestPeopleOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Hiring Freight"), e.company("Staffed Freight")
	ctx, us, them := t.Context(), uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	owner := scalar[uuid.UUID](t, `SELECT id FROM users WHERE email = $1`, theirs.email)
	stored := func() string {
		return scalar[string](t, `SELECT jsonb_agg(to_jsonb(u) ORDER BY id)::text FROM users u WHERE tenant_id = $1`, them)
	}
	was := stored()
	access, _ := accessOf()
	team := identityapp.NewTeam(identityapp.TeamDeps{
		DB: inTx{pool}, Access: access, Accounts: identityapp.NewAccounts(inTx{pool}, access),
	})

	admin := identity.Actor{UserID: uuid.New(), TenantID: us, Role: "admin"}
	list, err := team.List(ctx, us, "")
	if err != nil {
		t.Fatal(err)
	}
	for group, people := range list {
		for _, p := range people {
			if p.TenantID != us {
				t.Errorf("%s of theirs is listed as a %s of ours", p.Name, group)
			}
		}
	}
	if _, err := team.Member(ctx, us, owner); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("their owner: %v", err)
	}
	change := identityapp.MemberChange{ID: owner, Apply: func(d *identitydomain.Details) { d.Name = "Taken Over" }}
	if _, err := team.Change(ctx, admin, change); !errors.Is(err, identity.ErrNoStaff) {
		t.Errorf("another name for their owner: %v", err)
	}
	if err := team.SetActive(ctx, admin, owner, false); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("their owner, deactivated: %v", err)
	}

	q := identitystore.New(pool)
	_, err = q.UpdateUserProfile(ctx, identitystore.UpdateUserProfileParams{ID: owner, TenantID: us, FullName: "Taken Over"})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("their owner's details, changed by us: %v", err)
	}
	if err := q.SetUserRole(ctx, identitystore.SetUserRoleParams{ID: owner, TenantID: us, Role: "dispatcher"}); err != nil {
		t.Error(err)
	}
	if err := q.SetUserActive(ctx, identitystore.SetUserActiveParams{ID: owner, TenantID: us}); err != nil {
		t.Error(err)
	}
	if now := stored(); now != was {
		t.Errorf("theirs were %s and are %s", was, now)
	}

	users := identityapp.NewUsers(pool)
	if found, err := users.People(ctx, us, []uuid.UUID{owner}); err != nil || len(found) != 0 {
		t.Errorf("their owner is one of ours: %v, %v", found, err)
	}
	if n, err := users.CountStaff(ctx, pool, us); err != nil || n != 1 {
		t.Errorf("we are %d, %v", n, err)
	}
}
