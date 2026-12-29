package app

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/identity/domain"
	"github.com/kiflet/backend/internal/modules/identity/store"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
	"github.com/kiflet/backend/pkg/hash"
)

// dawit is someone new, as an admin types them.
var dawit = domain.Details{Name: " Dawit  Bekele", Phone: "+251 922 33 44 55", Email: "Dawit@example.com", Role: domain.RoleDispatcher}

// says is the message of a refusal, and the field it is about.
func says(err error) string {
	e, ok := apperror.As(err)
	if !ok {
		return ""
	}
	return e.Field + ": " + e.Message
}

func TestInviting(t *testing.T) {
	t.Parallel() // passwords take long to hash
	for name, c := range map[string]struct {
		phone, email string
		signInAs     string
		texted       bool
		emailed      int
		// tells is what the email says of the password.
		tells string
	}{
		"by phone and email": {dawit.Phone, dawit.Email, "dawit@example.com", true, 1, "We've texted a temporary password"},
		"by email":           {"", dawit.Email, "dawit@example.com", false, 1, "Almaz will give you a temporary password"},
		"by phone":           {dawit.Phone, "", "0922334455", true, 0, ""},
	} {
		t.Run(name, func(t *testing.T) {
			d := dawit
			d.Phone, d.Email = c.phone, c.email
			p := someone(domain.RoleAdmin)
			got, err := p.team().Invite(t.Context(), p.actor(), d)
			if err != nil || !p.committed {
				t.Fatalf("%v, saved: %v", err, p.committed)
			}
			if got.Name != "Dawit Bekele" || got.Role != domain.RoleDispatcher || got.TenantID != p.person.TenantID ||
				got.SignInAs() != c.signInAs || got.Texted != c.texted || !got.MustChoose {
				t.Errorf("added %+v", got)
			}
			made := p.args["CreateUser"]
			if h, _ := made[5].(*string); h == nil || !hash.CheckPassword(got.Value, *h) || made[6] != (*string)(nil) {
				t.Errorf("their password %q isn't the one kept", got.Value)
			}
			if c.texted != (len(p.texted) == 1) || len(p.emailed) != c.emailed {
				t.Fatalf("texted %v, emailed %v", p.texted, p.emailed)
			}
			if c.texted {
				want := "Abay Freight: your dashboard account is ready. Sign in at https://kiflet.example/login as " + c.signInAs +
					" with temporary password " + got.Value + "."
				if m := p.texted[0]; m.Body != want || m.Phone != "0922334455" || m.Purpose != notify.Credential || m.TenantID != p.person.TenantID {
					t.Errorf("texted %+v", m)
				}
			}
			if c.emailed > 0 && !strings.Contains(p.emailed[0].Paragraphs[0], c.tells) {
				t.Errorf("emailed %q", p.emailed[0].Paragraphs[0])
			}
			if !slices.Equal(p.did(), []audit.Action{"staff_created"}) || p.audited[0].EntityID != got.ID || p.audited[0].UserID != p.person.ID {
				t.Errorf("recorded %+v", p.audited)
			}
		})
	}
}

func TestNotInviting(t *testing.T) {
	t.Parallel() // passwords take long to hash
	const taken = "This phone number is already used by an account at another company on Kiflet. " +
		"A phone number can belong to only one account, so use a different one."
	unique := func(constraint string) map[string]error {
		return map[string]error{"CreateUser": &pgconn.PgError{Code: uniqueViolation, ConstraintName: constraint}}
	}
	broke := apperror.Limit("Pay first.")
	for name, c := range map[string]struct {
		set  func(p *played, d *domain.Details)
		want string
	}{
		"without a name": {func(_ *played, d *domain.Details) { d.Name = "" }, "full_name: Enter the full name."},
		"unpaid":         {func(p *played, _ *domain.Details) { p.readOnly = broke }, ": Pay first."},
		"a colleague's number": {
			func(p *played, _ *domain.Details) { p.fails = unique("users_phone_key") },
			"phone: Someone is already registered with this phone number.",
		},
		"a colleague's address": {
			func(p *played, _ *domain.Details) { p.fails = unique("users_email_key") },
			"email: Someone is already registered with this email address.",
		},
		"another company's number": {
			func(p *played, _ *domain.Details) { p.fails, p.person.TenantID = unique("users_phone_key"), uuid.New() },
			"phone: " + taken,
		},
		"another company's address": {
			func(p *played, _ *domain.Details) { p.fails, p.person.TenantID = unique("users_email_key"), uuid.New() },
			"email: " + strings.ReplaceAll(taken, "phone number", "email address"),
		},
	} {
		p, d := someone(domain.RoleAdmin), dawit
		c.set(p, &d)
		if _, err := p.team().Invite(t.Context(), admin(p), d); says(err) != c.want || p.committed || len(p.texted) > 0 {
			t.Errorf("%s: %v, saved: %v", name, err, p.committed)
		}
	}
	p := someone(domain.RoleDispatcher)
	if _, err := p.team().Invite(t.Context(), p.actor(), dawit); !errors.Is(err, identity.ErrNotAllowed) || len(p.ran) > 0 {
		t.Errorf("by a dispatcher: %v, ran %v", err, p.ran)
	}
}

func TestListingTheTeam(t *testing.T) {
	p := someone(domain.RoleAdmin)
	p.office = []store.User{
		{FullName: "Almaz", IsActive: true, LastLoginAt: &now},
		{FullName: "Dawit", IsActive: true, PasswordResetRequired: true},
		{FullName: "Hana", Email: new("hana@example.com"), AnonymisedAt: &now},
	}
	for search, want := range map[string][3]int{"": {1, 1, 1}, "dawit": {0, 1, 0}, "example.com": {0, 0, 1}, "nobody": {}} {
		list, err := p.team().List(t.Context(), p.person.TenantID, search)
		if got := [3]int{len(list[domain.TeamMember]), len(list[domain.TeamWaiting]), len(list[domain.TeamFormer])}; err != nil || got != want {
			t.Errorf("%q: %v members, waiting and former, want %v; %v", search, got, want, err)
		}
	}
}

func TestMember(t *testing.T) {
	p := someone(domain.RoleDispatcher)
	if got, err := p.team().Member(t.Context(), p.person.TenantID, p.person.ID); err != nil || got.ID != p.person.ID || got.Name != "Almaz" || !got.EmailConfirmed {
		t.Errorf("%+v, %v", got, err)
	}
	p = someone(domain.RoleDriver)
	if _, err := p.team().Member(t.Context(), p.person.TenantID, p.person.ID); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("a driver: %v", err)
	}
}

func TestChangingSomeone(t *testing.T) {
	const own, others = true, false
	for name, c := range map[string]struct {
		role  string // of the person
		by    string // the caller's role
		self  bool
		set   func(p *played, d *domain.Details)
		want  string // the refusal
		is    string // the name and role they have then
		link  bool   // whether a new address is sent a link
		asked bool   // whether their role was changed
	}{
		"a name": {
			domain.RoleDispatcher, domain.RoleAdmin, others,
			func(_ *played, d *domain.Details) { d.Name = "Almaz Kebede" }, "", "Almaz Kebede dispatcher", false, false,
		},
		"one's own address": {
			domain.RoleDispatcher, domain.RoleDispatcher, own,
			func(_ *played, d *domain.Details) { d.Email = "new@example.com" }, "", "Almaz dispatcher", true, false,
		},
		"no address any more": {
			domain.RoleDispatcher, domain.RoleAdmin, others,
			func(_ *played, d *domain.Details) { d.Email = "" }, "", "Almaz dispatcher", false, false,
		},
		"a role": {
			domain.RoleDispatcher, domain.RoleAdmin, others,
			func(_ *played, d *domain.Details) { d.Role = domain.RoleFleetManager }, "", "Almaz fleet_manager", false, true,
		},
		"one's own role, by an admin": {
			domain.RoleAdmin, domain.RoleAdmin, own,
			func(_ *played, d *domain.Details) { d.Role = domain.RoleDispatcher }, "role: You can't change your own role.", "", false, false,
		},
		"one's own role, by a dispatcher": {
			domain.RoleDispatcher, domain.RoleDispatcher, own,
			func(_ *played, d *domain.Details) { d.Role = domain.RoleAdmin }, "", "Almaz dispatcher", false, false,
		},
		"the last admin's role": {
			domain.RoleAdmin, domain.RoleAdmin, others,
			func(p *played, d *domain.Details) { d.Role = domain.RoleDispatcher },
			": The company needs at least one active admin.", "", false, false,
		},
		"an admin's role, with another": {
			domain.RoleAdmin, domain.RoleAdmin, others,
			func(p *played, d *domain.Details) {
				p.office = []store.User{{ID: uuid.New(), Role: domain.RoleAdmin, IsActive: true}}
				d.Role = domain.RoleDispatcher
			}, "", "Almaz dispatcher", false, true,
		},
		"someone else, by a dispatcher": {
			domain.RoleDispatcher, domain.RoleDispatcher, others,
			func(_ *played, d *domain.Details) { d.Name = "Taken Over" }, says(identity.ErrNotAllowed), "", false, false,
		},
		"a driver": {
			domain.RoleDriver, domain.RoleAdmin, others,
			func(*played, *domain.Details) {}, says(identity.ErrNoStaff), "", false, false,
		},
		"no way to sign in": {
			domain.RoleDispatcher, domain.RoleAdmin, others,
			func(_ *played, d *domain.Details) { d.Phone, d.Email = "", "" },
			"email: Enter an email address or phone number to sign in with.", "", false, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := someone(c.role)
			by := identity.Actor{UserID: uuid.New(), TenantID: p.person.TenantID, Role: c.by, Name: "Selam"}
			if c.self {
				by.UserID = p.person.ID
			}
			got, err := p.team().Change(t.Context(), by, MemberChange{
				ID: p.person.ID, Apply: func(d *domain.Details) { c.set(p, d) },
			})
			if says(err) != c.want || p.committed != (c.want == "") {
				t.Fatalf("%v, saved: %v", err, p.committed)
			}
			if err != nil {
				return
			}
			if is := got.Name + " " + got.Role; is != c.is || (len(p.emailed) == 1) != c.link || p.asked("SetUserRole") != c.asked {
				t.Errorf("%s, emailed %v, ran %v", is, p.emailed, p.ran)
			}
			if c.link && p.emailed[0].Paragraphs[0] != "Your Kiflet account at Abay Freight now uses this email address." {
				t.Errorf("emailed %q", p.emailed[0].Paragraphs[0])
			}
			if !slices.Equal(p.did(), []audit.Action{"staff_updated"}) {
				t.Errorf("recorded %v", p.did())
			}
		})
	}
}

// TestNotChangingSomeone who isn't there, whose details were removed, or who
// changed since.
func TestNotChangingSomeone(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(p *played)
		want error
	}{
		"nobody":          {func(p *played) { p.nobody = true }, identity.ErrNoStaff},
		"details removed": {func(p *played) { p.person.AnonymisedAt = &now }, identity.ErrAnonymised},
		"an old copy":     {func(p *played) { p.person.Version = 3 }, versions.ErrMismatch},
	} {
		p := someone(domain.RoleDispatcher)
		p.person.Version = 2
		c.set(p)
		_, err := p.team().Change(t.Context(), admin(p), MemberChange{
			ID: p.person.ID, Expected: versions.Parse(versions.Tag(2)), Apply: func(d *domain.Details) { d.Name = "New" },
		})
		if !errors.Is(err, c.want) || p.committed {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSetActive(t *testing.T) {
	broke := apperror.Limit("Pay first.")
	for name, c := range map[string]struct {
		role   string
		set    func(p *played)
		active bool
		want   string
		did    []audit.Action
		ended  bool // whether they were signed out
	}{
		"leaving":         {domain.RoleDispatcher, func(*played) {}, false, "", []audit.Action{"user_deactivated"}, true},
		"as they are":     {domain.RoleDispatcher, func(*played) {}, true, "", nil, false},
		"the last admin":  {domain.RoleAdmin, func(*played) {}, false, ": The company needs at least one active admin.", nil, false},
		"back":            {domain.RoleDispatcher, func(p *played) { p.person.IsActive = false }, true, "", []audit.Action{"user_reactivated"}, false},
		"a driver":        {domain.RoleDriver, func(*played) {}, false, says(identity.ErrNoUser), nil, false},
		"back, unpaid":    {domain.RoleDispatcher, func(p *played) { p.person.IsActive, p.readOnly = false, broke }, true, ": Pay first.", nil, false},
		"details removed": {domain.RoleDispatcher, func(p *played) { p.person.IsActive, p.person.AnonymisedAt = false, &now }, true, says(identity.ErrAnonymised), nil, false},
	} {
		p := someone(c.role)
		c.set(p)
		err := p.team().SetActive(t.Context(), admin(p), p.person.ID, c.active)
		if says(err) != c.want || !slices.Equal(p.did(), c.did) || p.asked("SetUserActive") != (c.did != nil) || p.asked("RevokeAllUserSessions") != c.ended {
			t.Errorf("%s: %v, recorded %v, ran %v", name, err, p.did(), p.ran)
		}
	}
	p := someone(domain.RoleAdmin)
	if err := p.team().SetActive(t.Context(), p.actor(), p.person.ID, false); says(err) != ": You can't deactivate your own account." {
		t.Errorf("oneself: %v", err)
	}
	by := identity.Actor{UserID: uuid.New(), TenantID: p.person.TenantID, Role: domain.RoleDispatcher}
	if err := p.team().SetActive(t.Context(), by, p.person.ID, false); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("by a dispatcher: %v", err)
	}
}
