package app

import (
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
)

// What the queries do is tested on Postgres (tests/integration). Here is what
// the use cases make of what they find, and what they leave undone.

var (
	now     = time.Date(2026, 12, 29, 9, 30, 0, 0, time.UTC)
	errLost = errors.New("the connection was lost")
	browser = identity.ClientInfo{IP: "10.1.1.1", UserAgent: "Firefox/121.0"}
)

const (
	password = "correct-horse-1"
	pin      = "2580"
	number   = "0911234567" // as it is kept
	address  = "almaz@example.com"
)

// played plays Postgres, with one person in it, and the modules that the use
// cases call.
type played struct {
	pgx.Tx
	// person is who is found, whoever is asked for, unless nobody is there.
	person store.User
	nobody bool
	// company is theirs.
	company tenancy.Company
	// session is the one a token opens; without a kind, none does.
	session store.GetSessionPrincipalRow
	code    store.VerificationCode
	link    store.GetEmailTokenRow
	// office is who is listed as the company's staff, and waiting the sign-up a
	// token names; without a company, none does.
	office  []store.User
	waiting store.PendingSignup
	// recent is how many codes or links they were sent within the hour, and
	// today how many codes everybody was within the day.
	recent, today int64
	// used says that a code was used meanwhile, or an address confirmed.
	used bool
	// fails are the errors of queries, by their name.
	fails map[string]error

	// onlyByPhone says that their address is nobody's.
	onlyByPhone bool
	// readOnly refuses what a company that hasn't paid may not do.
	readOnly error

	ran       []string
	args      map[string][]any
	audited   []audit.Entry
	made      []tenancy.NewCompany
	chosen    string
	texted    []notify.Text
	emailed   []notify.Email
	committed bool
}

// someone is the person, in an active company, whose session, code and link
// all work.
func someone(role string) *played {
	id, company := uuid.New(), uuid.New()
	return &played{
		person: store.User{
			ID: id, TenantID: company, Role: role, FullName: "Almaz", IsActive: true, Phone: new(number), Email: new(address),
			PasswordHash: kept(password), PinHash: kept(pin), EmailVerifiedAt: &now,
		},
		company: tenancy.Company{ID: company, Active: true, Settings: tenancy.Settings{Name: "Abay Freight"}},
		session: store.GetSessionPrincipalRow{
			SessionID: uuid.New(), Kind: "any", UserID: id, TenantID: company, Role: role, UserActive: true, TenantActive: true,
			LastSeenAt: &now, ExpiresAt: now.Add(time.Hour),
		},
		link: store.GetEmailTokenRow{
			TenantID: company, UserID: id, Email: address, FullName: "Almaz", Role: role, IsActive: true,
			CurrentEmail: new(address),
		},
	}
}

// kept is a password or a PIN as it is kept, hashed as cheaply as can be.
func kept(secret string) *string {
	h, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
	if err != nil {
		panic(err)
	}
	return new(string(h))
}

func (p *played) sessions() *Sessions {
	return NewSessions(SessionsDeps{
		DB: p, Now: func() time.Time { return now }, SupportEmail: "help@kiflet.example",
		Log: slog.New(slog.DiscardHandler),
	})
}

func (p *played) codes() *Codes {
	return NewCodes(CodesDeps{
		DB: p, Texts: p, Secret: []byte("secret"), PerDay: 100, Now: func() time.Time { return now },
		Log: slog.New(slog.DiscardHandler),
	})
}

func (p *played) access() *Access {
	return NewAccess(AccessDeps{
		DB: p, Sessions: p.sessions(), Codes: p.codes(), Companies: (*theirs)(p), Audit: (*log)(p),
		Texts: p, Emails: (*post)(p), Now: func() time.Time { return now },
		Names: Names{App: "Kiflet", Site: "https://kiflet.example", SupportEmail: "help@kiflet.example"},
	})
}

func (p *played) team() *Team {
	return NewTeam(TeamDeps{
		DB: p, Accounts: NewAccounts(p, p.access()), Access: p.access(), Companies: (*theirs)(p), Standing: (*paying)(p),
		Audit: (*log)(p), Texts: p, Names: p.access().names,
	})
}

func (p *played) signUp() *SignUp {
	return NewSignUp(SignUpDeps{
		DB: p, Accounts: NewAccounts(p, p.access()), Access: p.access(), Companies: (*theirs)(p), Billing: (*paying)(p),
		Plans: domain.Plans{
			Trial: "trial", TrialDays: 14, TrialDrivers: 10, Offered: []string{"trial", "starter"},
			Cycles: []string{"monthly", "annual"},
		},
		Log: slog.New(slog.DiscardHandler),
	})
}

// sent makes a code for a purpose that works.
func (p *played) sent(purpose identity.CodePurpose) *played {
	p.code = store.VerificationCode{ID: uuid.New(), CodeHash: p.codes().hash(number, purpose, "123456")}
	return p
}

func (p *played) actor() identity.Actor {
	return identity.Actor{UserID: p.person.ID, TenantID: p.person.TenantID, Name: "Almaz", Role: p.person.Role}
}

// did are the actions recorded.
func (p *played) did() []audit.Action {
	var out []audit.Action
	for _, e := range p.audited {
		out = append(out, e.Action)
	}
	return out
}

func (p *played) asked(query string) bool { return slices.Contains(p.ran, query) }

func (p *played) InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error {
	return database.Run(ctx, p, fn)
}

func (p *played) Commit(context.Context) error   { p.committed = true; return nil }
func (p *played) Rollback(context.Context) error { return nil }

func (p *played) run(sql string, args []any) (name string, err error) {
	name, _, _ = strings.Cut(strings.TrimPrefix(sql, "-- name: "), " ")
	p.ran = append(p.ran, name)
	if p.args == nil {
		p.args = map[string][]any{}
	}
	p.args[name] = args
	return name, p.fails[name]
}

func (p *played) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	_, err := p.run(sql, args)
	if p.used {
		return pgconn.NewCommandTag("UPDATE 0"), err
	}
	return pgconn.NewCommandTag("UPDATE 1"), err
}

func (p *played) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	name, err := p.run(sql, args)
	if err != nil {
		return row{err: err}
	}
	switch name {
	case "GetUserByID", "GetUserByPhone", "GetUserByEmail", "GetUserForUpdate":
		if p.nobody || p.onlyByPhone && name == "GetUserByEmail" {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: p.person}
	case "CreateUser":
		return row{of: created(args)}
	case "UpdateUserProfile":
		return row{of: p.changed(args)}
	case "GetPendingSignup":
		if p.waiting.Company == "" {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: p.waiting}
	case "IncrementFailedLoginAttempts":
		p.person.FailedLoginAttempts++
		return row{of: p.person}
	case "CreateSession":
		expires, _ := args[6].(time.Time)
		return row{of: store.Session{ID: p.session.SessionID, ExpiresAt: expires}}
	case "GetSessionPrincipal":
		if p.session.Kind == "" {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: p.session}
	case "SessionStillValid":
		return row{of: true}
	case "CountVerificationCodesSince", "CountEmailTokensSince":
		return row{of: p.recent}
	case "GetActiveVerificationCode":
		if p.code.CodeHash == "" {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: p.code}
	case "CountVerificationAttempt":
		if p.code.Attempts >= triesPerCode {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: p.code.Attempts + 1}
	case "CreateVerificationCode":
		return row{of: store.VerificationCode{}}
	case "GetEmailToken":
		if p.link.Email == "" {
			return row{err: pgx.ErrNoRows}
		}
		return row{of: p.link}
	}
	return row{err: errors.New("no such query: " + name)}
}

// Query answers the one query of many rows, with the office.
func (p *played) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if _, err := p.run(sql, args); err != nil {
		return nil, err
	}
	return &rows{of: p.office}, nil
}

// created is the person that CreateUser makes of its arguments.
func created(args []any) store.User {
	u := store.User{ID: uuid.New(), Version: 1, IsActive: true, CreatedAt: now}
	u.TenantID, _ = args[0].(uuid.UUID)
	u.Role, _ = args[1].(string)
	u.FullName, _ = args[2].(string)
	u.Phone, _ = args[3].(*string)
	u.Email, _ = args[4].(*string)
	u.PasswordHash, _ = args[5].(*string)
	u.PinHash, _ = args[6].(*string)
	u.PasswordResetRequired, _ = args[7].(bool)
	u.VehicleID, _ = args[8].(*uuid.UUID)
	return u
}

// changed is the person as UpdateUserProfile leaves them.
func (p *played) changed(args []any) store.User {
	u := p.person
	was := u.Email
	u.Version++
	u.FullName, _ = args[2].(string)
	u.Phone, _ = args[3].(*string)
	u.Email, _ = args[4].(*string)
	if u.Email == nil || was == nil || *was != *u.Email {
		u.EmailVerifiedAt = nil
	}
	return u
}

// rows are rows of people.
type rows struct {
	pgx.Rows
	of []store.User
	at int
}

func (r *rows) Next() bool           { r.at++; return r.at <= len(r.of) }
func (r *rows) Scan(to ...any) error { return row{of: r.of[r.at-1]}.Scan(to...) }
func (r *rows) Close()               {}
func (r *rows) Err() error           { return nil }

// row is one row: a struct's fields in order, or one value.
type row struct {
	of  any
	err error
}

func (r row) Scan(to ...any) error {
	if r.err != nil {
		return r.err
	}
	v := reflect.ValueOf(r.of)
	if v.Kind() != reflect.Struct {
		reflect.ValueOf(to[0]).Elem().Set(v)
		return nil
	}
	for i, dest := range to {
		reflect.ValueOf(dest).Elem().Set(v.Field(i))
	}
	return nil
}

// Queue and CodesSince play the notify module's texts.
func (p *played) Queue(_ context.Context, _ *database.Tx, m notify.Text) {
	p.texted = append(p.texted, m)
}

func (p *played) CodesSince(context.Context, database.Conn, time.Time) (int64, error) {
	return p.today, p.fails["CodesSince"]
}

// post plays its email.
type post played

func (p *post) Queue(_ context.Context, _ *database.Tx, m notify.Email) {
	p.emailed = append(p.emailed, m)
}

// log plays the audit log.
type log played

func (l *log) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	l.audited = append(l.audited, e)
}

// theirs plays the tenancy module.
type theirs played

func (c *theirs) Get(_ context.Context, _ database.Conn, id uuid.UUID) (tenancy.Company, error) {
	c.ran = append(c.ran, "Company")
	if id != c.company.ID {
		return tenancy.Company{}, tenancy.ErrNoCompany
	}
	return c.company, c.fails["Company"]
}

func (c *theirs) Create(_ context.Context, _ database.Conn, n tenancy.NewCompany) (tenancy.Company, error) {
	c.ran = append(c.ran, "NewCompany")
	c.made = append(c.made, n)
	return c.company, c.fails["NewCompany"]
}

// paying plays billing.
type paying played

func (b *paying) RequireWritable(_ context.Context, _ database.Conn, tenantID uuid.UUID) error {
	b.ran = append(b.ran, "Standing")
	if tenantID != b.company.ID {
		return tenancy.ErrNoCompany
	}
	if b.readOnly != nil {
		return b.readOnly
	}
	return b.fails["Standing"]
}

// invoice is what a plan chosen at sign-up is billed with.
var invoice = uuid.New()

func (b *paying) ChoosePlan(
	_ context.Context, _ *identity.Principal, plan, cycle string, _ identity.ClientInfo,
) (uuid.UUID, error) {
	b.ran = append(b.ran, "ChoosePlan")
	b.chosen = plan + " " + cycle
	return invoice, b.fails["ChoosePlan"]
}
