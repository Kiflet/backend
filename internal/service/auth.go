package service

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/db"
	"github.com/kiflet/backend/internal/model"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/phone"
	"github.com/kiflet/backend/pkg/hash"
)

// Session kinds: "api" sessions carry a bearer token (the driver app);
// "web" sessions a cookie (the dashboard).
const (
	SessionAPI = identity.SessionAPI
	SessionWeb = identity.SessionWeb
)

const (
	maxFailedLogins = 5
	lockoutDuration = 15 * time.Minute
)

var (
	errWeakPIN  = &Error{Kind: KindInvalid, Field: "new_pin", Message: "Choose a PIN of 4 to 6 digits that isn't a simple sequence like 1234 or 1111."}
	errWeakPass = &Error{Kind: KindInvalid, Field: "new_password", Message: "Use at least 8 characters."}
)

// Bcrypt hashes of nothing in particular, compared against when the account
// does not exist (or has no credential of that kind) so that response time
// does not reveal which accounts do. One per cost, as PINs are hashed more
// cheaply than passwords.
var (
	dummyHash, _    = hash.Password("timing-equaliser")
	dummyPINHash, _ = hash.PIN("timing-equaliser")
)

// credential is one way of proving who you are: a driver's PIN or a staff
// password.
type credential struct {
	stored *string
	check  func(candidate, hashed string) bool
	dummy  string
}

func pinOf(u db.User) credential {
	return credential{u.PinHash, hash.CheckPIN, dummyPINHash}
}

func passwordOf(u db.User) credential {
	return credential{u.PasswordHash, hash.CheckPassword, dummyHash}
}

var errOfficeAccount = &Error{Kind: KindUnauthorized, Message: "This number belongs to an office account. Sign in to the dashboard instead."}

// AuthService signs people in and keeps track of their sessions.
type AuthService struct{ *core }

// ClientInfo describes where a request came from.
type (
	ClientInfo  = identity.ClientInfo
	LoginResult = identity.LoginResult
)

// DriverLogin signs a driver into the app with phone and PIN (FR-002). A
// driver has one device: signing in elsewhere ends the other sessions.
func (s *AuthService) DriverLogin(ctx context.Context, rawPhone, pin string, ci ClientInfo) (*LoginResult, error) {
	p, err := phone.Normalize(rawPhone)
	if err != nil {
		return nil, invalid("phone", err.Error())
	}
	u, err := s.userByPhone(ctx, s.q, &p)
	if isNoRows(err) {
		hash.CheckPIN(pin, dummyPINHash)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if u.Role != model.RoleDriver {
		// Only the account's own password earns the pointer to the
		// dashboard: anything else is wrong login details, as for a number
		// nobody has, so a stranger learns nothing about whose number it is.
		if err := s.checkCredential(ctx, u, passwordOf(u), pin, ci); err != nil {
			return nil, err
		}
		return nil, errOfficeAccount
	}
	if err := s.checkCredential(ctx, u, pinOf(u), pin, ci); err != nil {
		return nil, err
	}
	if err := s.admit(ctx, u, ci); err != nil {
		return nil, err
	}
	// A driver is signed in on one phone: the new session and the end of the
	// others go together.
	var res *LoginResult
	err = s.tx(ctx, func(q *db.Queries, _ *database.Tx) error {
		var err error
		if res, err = s.sessions.Start(ctx, q.Conn(), u.ID, u.TenantID, SessionAPI, false, ci); err != nil {
			return err
		}
		return s.sessions.EndOthers(ctx, q.Conn(), u.ID, res.Principal.SessionID)
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// StaffLogin signs office staff into the dashboard with email or phone and
// password (FR-001).
func (s *AuthService) StaffLogin(ctx context.Context, identifier, password string, remember bool, ci ClientInfo) (*LoginResult, error) {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" || password == "" {
		return nil, invalid("identifier", "Enter your email or phone and your password.")
	}
	var u db.User
	var err error
	if strings.Contains(identifier, "@") {
		u, err = s.userByEmail(ctx, s.q, identifier)
	} else if p, perr := phone.Normalize(identifier); perr == nil {
		u, err = s.userByPhone(ctx, s.q, &p)
	} else {
		return nil, invalid("identifier", "Enter a valid email address or phone number.")
	}
	if isNoRows(err) {
		hash.CheckPassword(password, dummyHash)
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, err
	}
	if u.Role == model.RoleDriver {
		// As in DriverLogin: only the driver's own PIN gets the pointer to
		// the app.
		if err := s.checkCredential(ctx, u, pinOf(u), password, ci); err != nil {
			return nil, err
		}
		return nil, ErrWrongApp
	}
	if err := s.checkCredential(ctx, u, passwordOf(u), password, ci); err != nil {
		return nil, err
	}
	if err := s.admit(ctx, u, ci); err != nil {
		return nil, err
	}
	return s.startSession(ctx, u, SessionWeb, remember, ci)
}

// checkCredential checks a credential, maintaining the failed-attempt
// lockout. The lock clears the count, so once it has expired the account
// has its full number of attempts again.
func (s *AuthService) checkCredential(ctx context.Context, u db.User, c credential, candidate string, ci ClientInfo) error {
	now := s.now()
	if u.LockedUntil != nil && u.LockedUntil.After(now) {
		c.check(candidate, c.dummy)
		return ErrAccountLocked
	}
	ok := false
	if c.stored == nil {
		c.check(candidate, c.dummy)
	} else {
		ok = c.check(candidate, *c.stored)
	}
	if ok {
		return nil
	}
	actor := userActor(u, ci)
	attempts, err := s.users.FailedLogin(ctx, s.q.Conn(), u.ID)
	if err != nil {
		return err
	}
	if attempts >= maxFailedLogins {
		if err := s.users.Lock(ctx, s.q.Conn(), u.ID, now.Add(lockoutDuration)); err != nil {
			return err
		}
		s.audit(ctx, s.q, actor, "login_locked", "user", u.ID, nil, map[string]any{"attempts": attempts})
		return ErrAccountLocked
	}
	s.audit(ctx, s.q, actor, "login_failed", "user", u.ID, nil, nil)
	return ErrInvalidCredentials
}

// admit lets in someone whose credential was right, if their account and
// company are active.
func (s *AuthService) admit(ctx context.Context, u db.User, ci ClientInfo) error {
	if !u.IsActive {
		return ErrAccountInactive
	}
	if u.Role != model.RolePlatformAdmin {
		t, err := s.tenant(ctx, s.q, u.TenantID)
		if err != nil {
			return err
		}
		if !t.IsActive {
			return s.suspended()
		}
	}
	if err := s.users.LoggedIn(ctx, s.q.Conn(), u.ID); err != nil {
		return err
	}
	s.audit(ctx, s.q, userActor(u, ci), "login", "user", u.ID, nil, nil)
	return nil
}

func (s *AuthService) startSession(ctx context.Context, u db.User, kind string, remember bool, ci ClientInfo) (*LoginResult, error) {
	return s.sessions.Start(ctx, s.q.Conn(), u.ID, u.TenantID, kind, remember, ci)
}

// Authenticate resolves a session token to its principal, enforcing
// revocation, deactivation, suspension and the idle timeout on every request.
func (s *AuthService) Authenticate(ctx context.Context, token, kind string) (*Principal, error) {
	return s.sessions.Authenticate(ctx, token, kind)
}

// SessionActive reports whether a session still lets its holder in: not
// signed out or expired, the person active, and their company not
// suspended. Connections that stay open, like the dashboard's live feed,
// ask it now and then.
func (s *AuthService) SessionActive(ctx context.Context, id uuid.UUID) (bool, error) {
	return s.sessions.Active(ctx, id)
}

func (s *AuthService) Logout(ctx context.Context, p *Principal, ci ClientInfo) error {
	if err := s.sessions.End(ctx, p.SessionID); err != nil {
		return err
	}
	source := SourceDashboard
	if p.IsDriver() {
		source = SourceApp
	}
	s.audit(ctx, s.q, p.Actor(source, ci.IP, ci.UserAgent), "logout", "user", p.UserID, nil, nil)
	return nil
}

// Sessions lists the caller's active sessions.
func (s *AuthService) Sessions(ctx context.Context, p *Principal) ([]identity.Session, error) {
	return s.sessions.List(ctx, p.UserID)
}

// RevokeSession ends one of the caller's own sessions.
func (s *AuthService) RevokeSession(ctx context.Context, p *Principal, id uuid.UUID) error {
	return s.sessions.EndUsers(ctx, p.UserID, id)
}

// RevokeOtherSessions signs the caller out everywhere else.
func (s *AuthService) RevokeOtherSessions(ctx context.Context, p *Principal) error {
	return s.sessions.EndOthers(ctx, s.q.Conn(), p.UserID, p.SessionID)
}

// ChangePassword sets a staff member's password. After an admin reset the
// current password is the temporary one just used to sign in, so it is not
// asked for again.
func (s *AuthService) ChangePassword(ctx context.Context, p *Principal, current, next string, ci ClientInfo) error {
	if p.IsDriver() {
		return ErrUnauthorized
	}
	if err := checkPassword(next); err != nil {
		return err
	}
	u, err := s.user(ctx, s.q, p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	if !u.PasswordResetRequired && (u.PasswordHash == nil || !hash.CheckPassword(current, *u.PasswordHash)) {
		return &Error{Kind: KindInvalid, Field: "current_password", Message: "Your current password is incorrect."}
	}
	if u.PasswordHash != nil && hash.CheckPassword(next, *u.PasswordHash) {
		return ErrSamePassword
	}
	h, err := hash.Password(next)
	if err != nil {
		return err
	}
	return s.tx(ctx, func(q *db.Queries, _ *database.Tx) error {
		if err := s.users.SetPassword(ctx, q.Conn(), u.ID, h, false); err != nil {
			return err
		}
		if err := s.sessions.EndOthers(ctx, q.Conn(), u.ID, p.SessionID); err != nil {
			return err
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "password_changed", "user", u.ID, nil, nil)
		return nil
	})
}

// ChangePIN sets a driver's PIN.
func (s *AuthService) ChangePIN(ctx context.Context, p *Principal, current, next string, ci ClientInfo) error {
	if !p.IsDriver() {
		return ErrUnauthorized
	}
	if err := checkPIN(next); err != nil {
		return err
	}
	u, err := s.user(ctx, s.q, p.TenantID, p.UserID)
	if err != nil {
		return err
	}
	if !u.PasswordResetRequired && (u.PinHash == nil || !hash.CheckPIN(current, *u.PinHash)) {
		return &Error{Kind: KindInvalid, Field: "current_pin", Message: "Your current PIN is incorrect."}
	}
	if u.PinHash != nil && hash.CheckPIN(next, *u.PinHash) {
		return &Error{Kind: KindInvalid, Field: "new_pin", Message: "Choose a PIN different from the current one."}
	}
	h, err := hash.PIN(next)
	if err != nil {
		return err
	}
	if err := s.users.SetPIN(ctx, s.q.Conn(), u.ID, h, false); err != nil {
		return err
	}
	s.audit(ctx, s.q, p.Actor(SourceApp, ci.IP, ci.UserAgent), "pin_changed", "user", u.ID, nil, nil)
	return nil
}

// RequestPINReset texts a reset code to a driver who forgot their PIN. It
// says nothing about whether the number belongs to a driver, even once the
// hourly limit is reached.
func (s *AuthService) RequestPINReset(ctx context.Context, rawPhone string) error {
	p, err := phone.Normalize(rawPhone)
	if err != nil {
		return invalid("phone", err.Error())
	}
	u, err := s.userByPhone(ctx, s.q, &p)
	if err != nil && !isNoRows(err) {
		return err
	}
	if err != nil || u.Role != model.RoleDriver || !u.IsActive {
		// Recorded, not sent: the hourly limit then applies to every
		// number alike, and doesn't single out drivers' numbers.
		return s.issueCode(ctx, uuid.Nil, p, codePurposePINReset, nil)
	}
	return s.issueCode(ctx, u.TenantID, p, codePurposePINReset, func(code string) string {
		return fmt.Sprintf("%s: your PIN reset code is %s. It expires in 10 minutes. Never share it.", s.cfg.AppName, code)
	})
}

// ConfirmPINReset sets a new PIN with a reset code and signs the driver in.
func (s *AuthService) ConfirmPINReset(ctx context.Context, rawPhone, code, newPIN string, ci ClientInfo) (*LoginResult, error) {
	p, err := phone.Normalize(rawPhone)
	if err != nil {
		return nil, invalid("phone", err.Error())
	}
	if err := checkPIN(newPIN); err != nil {
		return nil, err
	}
	if err := s.checkCode(ctx, p, codePurposePINReset, strings.TrimSpace(code)); err != nil {
		return nil, err
	}
	u, err := s.userByPhone(ctx, s.q, &p)
	if err != nil || u.Role != model.RoleDriver || !u.IsActive {
		return nil, errCodeInvalid
	}
	h, err := hash.PIN(newPIN)
	if err != nil {
		return nil, err
	}
	var res *LoginResult
	err = s.tx(ctx, func(q *db.Queries, _ *database.Tx) error {
		if err := s.users.SetPIN(ctx, q.Conn(), u.ID, h, false); err != nil {
			return err
		}
		if err := s.sessions.EndAll(ctx, q.Conn(), u.ID); err != nil {
			return err
		}
		s.audit(ctx, q, userActor(u, ci), "pin_reset", "user", u.ID, nil, nil)
		var err error
		res, err = s.sessions.Start(ctx, q.Conn(), u.ID, u.TenantID, SessionAPI, false, ci)
		return err
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ResetCredential issues a temporary PIN (drivers) or password (staff) that
// must be changed at next sign-in. It is texted to the user when they have a
// phone and returned so the admin can pass it on; it is never stored in
// plain text or shown again.
func (s *AuthService) ResetCredential(ctx context.Context, p *Principal, userID uuid.UUID, ci ClientInfo) (temp string, texted bool, err error) {
	if userID == p.UserID {
		return "", false, invalid("", "Change your own password from your account page.")
	}
	u, err := s.user(ctx, s.q, p.TenantID, userID)
	if isNoRows(err) {
		return "", false, notFound("User not found.")
	}
	if err != nil {
		return "", false, err
	}
	if u.Role == model.RoleDriver && !p.CanManageFleet() || u.Role != model.RoleDriver && !p.CanManageCompany() {
		return "", false, ErrUnauthorized
	}
	if u.AnonymisedAt != nil {
		return "", false, errAnonymised
	}

	var body string
	err = s.tx(ctx, func(q *db.Queries, tx *database.Tx) error {
		if u.Role == model.RoleDriver {
			temp = randomDigits(6)
			for checkPIN(temp) != nil {
				temp = randomDigits(6)
			}
			h, err := hash.PIN(temp)
			if err != nil {
				return err
			}
			if err := s.users.SetPIN(ctx, q.Conn(), u.ID, h, true); err != nil {
				return err
			}
			body = fmt.Sprintf("%s: your temporary driver app PIN is %s. You'll choose a new one when you sign in.", p.TenantName, temp)
		} else {
			temp = temporaryPassword()
			h, err := hash.Password(temp)
			if err != nil {
				return err
			}
			if err := s.users.SetPassword(ctx, q.Conn(), u.ID, h, true); err != nil {
				return err
			}
			body = fmt.Sprintf("%s: your temporary dashboard password is %s. You'll choose a new one when you sign in.", p.TenantName, temp)
		}
		if err := s.sessions.EndAll(ctx, q.Conn(), u.ID); err != nil {
			return err
		}
		if u.Phone != nil {
			s.texts.Queue(ctx, tx, notify.Text{TenantID: p.TenantID, Phone: *u.Phone, Body: body, Purpose: notify.Credential})
			texted = true
		}
		s.audit(ctx, q, p.Actor(SourceDashboard, ci.IP, ci.UserAgent), "credential_reset", "user", u.ID, nil, nil)
		return nil
	})
	return temp, texted, err
}

func checkPassword(pw string) error {
	if utf8.RuneCountInString(pw) < 8 {
		return errWeakPass
	}
	if len(pw) > 72 { // bcrypt ignores anything longer
		return &Error{Kind: KindInvalid, Field: "new_password", Message: "Use at most 72 characters."}
	}
	return nil
}

// checkPIN rejects PINs that are not 4–6 digits or are trivially guessable.
func checkPIN(pin string) error {
	if len(pin) < 4 || len(pin) > 6 {
		return errWeakPIN
	}
	same, up, down := true, true, true
	for i := 0; i < len(pin); i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return errWeakPIN
		}
		if i > 0 {
			same = same && pin[i] == pin[i-1]
			up = up && pin[i] == pin[i-1]+1
			down = down && pin[i] == pin[i-1]-1
		}
	}
	if same || up || down {
		return errWeakPIN
	}
	return nil
}

const passwordAlphabet = "abcdefghjkmnpqrstuvwxyzABCDEFGHJKMNPQRSTUVWXYZ23456789"

// temporaryPassword is ten characters with nothing easily misread.
func temporaryPassword() string {
	b := []byte(randomToken(16))
	out := make([]byte, 0, 10)
	for _, c := range b {
		if strings.IndexByte(passwordAlphabet, c) >= 0 {
			out = append(out, c)
		}
		if len(out) == 10 {
			return string(out)
		}
	}
	return temporaryPassword()
}
