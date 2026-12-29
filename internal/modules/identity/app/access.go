package app

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/hash"
)

// db is where the people are (database.Pool).
type db interface {
	database.Conn
	InTx(ctx context.Context, fn func(ctx context.Context, tx *database.Tx) error) error
}

// auditLog records who did what (audit/app.Log).
type auditLog interface {
	Write(ctx context.Context, conn database.Conn, e audit.Entry)
}

// companies finds a company (tenancy/app.Companies).
type companies interface {
	Get(ctx context.Context, conn database.Conn, id uuid.UUID) (tenancy.Company, error)
}

// emails queues email (notify/app.Emails).
type emails interface {
	Queue(ctx context.Context, tx *database.Tx, m notify.Email)
}

// Access is how people prove who they are: signing in and out, and choosing a
// PIN or a password, with help when they have forgotten it.
type Access struct {
	db        db
	sessions  *Sessions
	codes     *Codes
	companies companies
	audit     auditLog
	texts     texts
	emails    emails
	now       func() time.Time
	names     Names
}

// Names are how the product calls itself to the people it writes to.
type Names struct {
	App string
	// Site is the address of the web app, for the links in email.
	Site string
	// SupportEmail is where a suspended company's people are told to write.
	SupportEmail string
}

// AccessDeps are what Access needs.
type AccessDeps struct {
	DB        db
	Sessions  *Sessions
	Codes     *Codes
	Companies companies
	Audit     auditLog
	Texts     texts
	Emails    emails
	Now       func() time.Time
	Names     Names
}

// NewAccess makes Access.
func NewAccess(d AccessDeps) *Access {
	return &Access{
		db: d.DB, sessions: d.Sessions, codes: d.Codes, companies: d.Companies, audit: d.Audit,
		texts: d.Texts, emails: d.Emails, now: d.Now, names: d.Names,
	}
}

// personByPhone and personByEmail look past the company whose work it is: a
// number or an address is one account's among every company's. Without one, it
// is identity.ErrNoUser.
func personByPhone(ctx context.Context, conn database.Conn, phone string) (store.User, error) {
	return person(store.New(conn).GetUserByPhone(database.ForEveryCompany(ctx), &phone))
}

func personByEmail(ctx context.Context, conn database.Conn, email string) (store.User, error) {
	return person(store.New(conn).GetUserByEmail(database.ForEveryCompany(ctx), email))
}

func personByID(ctx context.Context, conn database.Conn, company, id uuid.UUID) (store.User, error) {
	return person(store.New(conn).GetUserByID(ctx, store.GetUserByIDParams{ID: id, TenantID: company}))
}

func person(u store.User, err error) (store.User, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return u, identity.ErrNoUser
	}
	if err != nil {
		return u, fmt.Errorf("find a person: %w", err)
	}
	return u, nil
}

// self is a person acting on their own account before they have signed in.
func self(u store.User, from identity.ClientInfo) identity.Actor {
	return identity.Actor{
		UserID: u.ID, TenantID: u.TenantID, Name: u.FullName, Role: u.Role, IP: from.IP, UserAgent: from.UserAgent,
	}
}

// record writes to the audit log what someone did to their own account.
func (a *Access) record(ctx context.Context, conn database.Conn, by identity.Actor, did audit.Action, with any) {
	a.audit.Write(ctx, conn, audit.Entry{
		Action: did, EntityType: audit.OnPerson, EntityID: by.UserID, NewValue: with,
	}.By(by))
}

// open says whether a person's company lets its people in. The platform's
// operator always gets in.
func (a *Access) open(ctx context.Context, conn database.Conn, u store.User) error {
	if u.Role == domain.RolePlatformAdmin {
		return nil
	}
	c, err := a.companies.Get(ctx, conn, u.TenantID)
	if err != nil {
		return err
	}
	if !c.Active {
		return identity.Suspended(a.names.SupportEmail)
	}
	return nil
}

// credential is a way of proving who one is: a driver's PIN or an office
// person's password.
type credential struct {
	// kept is its hash, nil for someone who has none.
	kept  *string
	check func(candidate, kept string) bool
	// nobodys is the hash of nobody's.
	nobodys func() string
}

func pinOf(u store.User) credential {
	return credential{kept: u.PinHash, check: hash.CheckPIN, nobodys: nobodysPIN}
}

func passwordOf(u store.User) credential {
	return credential{kept: u.PasswordHash, check: hash.CheckPassword, nobodys: nobodysPassword}
}

// is says whether it is what someone typed. Without one to compare with it
// takes as long to say no, so that the time doesn't tell who has an account.
func (c credential) is(typed string) bool {
	if c.kept == nil {
		c.check(typed, c.nobodys())
		return false
	}
	return c.check(typed, *c.kept)
}

// The hashes compared with when there is no account: one of each, since PINs
// are hashed more cheaply than passwords.
var (
	nobodysPassword = sync.OnceValue(func() string { return nobodys(hash.Password) })
	nobodysPIN      = sync.OnceValue(func() string { return nobodys(hash.PIN) })
)

func nobodys(with func(string) (string, error)) string {
	h, err := with("nobody's")
	if err != nil {
		return "" // only for something longer than bcrypt takes
	}
	return h
}
