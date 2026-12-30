package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/data/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/database/databasetest"
	"github.com/kiflet/backend/pkg/storage"
)

var (
	now     = time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
	company = uuid.New()
	abebe   = uuid.New()
	almaz   = identity.Actor{TenantID: company, UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	kebede  = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Kebede", Role: "platform_admin"}
	clerk   = identity.Actor{TenantID: company, UserID: uuid.New(), Role: "dispatcher"}
)

// played plays Postgres and the other modules, and keeps what each was asked to do, in order.
type played struct {
	*databasetest.Postgres

	did   []string
	wrote []audit.Entry
	// breaks is what fails.
	breaks string
	who    identity.User
	// left are how many loads of others are still to be cleared.
	left int
}

func newPlayed() *played {
	p := &played{Postgres: databasetest.New(), who: identity.User{
		ID: abebe, TenantID: company, FullName: "Abebe", Role: "driver", Phone: new("+251911000001"),
	}}
	p.Finds["HoldCompany"] = []any{store.HoldCompanyRow{
		Name: "Abay Freight", Shipments: 40, People: 6, Vehicles: 3, Invoices: 2,
	}}
	return p
}

// do notes something done, or fails at it.
func (p *played) do(what string) error {
	p.did = append(p.did, what)
	if p.breaks == what {
		return errDown
	}
	return nil
}

func (p *played) Write(_ context.Context, _ database.Conn, e audit.Entry) {
	p.wrote = append(p.wrote, e)
}

func (p *played) DeleteTenant(context.Context, database.Conn, uuid.UUID) error {
	return p.do("delete the audit log")
}

func (p *played) Delete(_ context.Context, key string) error {
	if err := p.do("remove " + key); err != nil {
		return err
	}
	if key == "gone.pdf" {
		return storage.ErrFileNotFound
	}
	return nil
}

func (p *played) Download(_ context.Context, key string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("the bytes of " + key)), p.do("open")
}

func (p *played) CancelOpen(context.Context, database.Conn, uuid.UUID) ([]string, error) {
	return []string{"KF-0007", "KF-0009"}, p.do("cancel the invoices")
}

func (p *played) TenantKeys(context.Context, database.Conn, uuid.UUID) ([]string, error) {
	return []string{"upload.jpg"}, p.do("list the uploads")
}

func (p *played) EndAll(context.Context, database.Conn, uuid.UUID) error { return p.do("sign out") }

// These are apart, since their methods have the same names.
type (
	playedCompanies  struct{ *played }
	playedPeople     struct{ *played }
	playedLoads      struct{ *played }
	playedDeliveries struct{ *played }
	// playedModule is one that keeps something of a person.
	playedModule struct {
		*played
		keeps string
	}
)

func (p playedCompanies) Get(context.Context, database.Conn, uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{Settings: tenancy.Settings{Name: "Abay Freight"}}, p.do("find the company")
}

func (p playedCompanies) Delete(context.Context, database.Conn, uuid.UUID) error {
	return p.do("delete the company")
}

func (p playedPeople) Get(_ context.Context, _ database.Conn, tenantID, id uuid.UUID) (identity.User, error) {
	if tenantID != p.who.TenantID || id != p.who.ID {
		return identity.User{}, identity.ErrNoUser
	}
	return p.who, nil
}

func (p playedPeople) Forget(_ context.Context, _ database.Conn, _, _ uuid.UUID, name string) error {
	return p.do("call them " + name)
}

func (p playedLoads) ToForget(_ context.Context, _ database.Conn, _ time.Time, most int32) ([]uuid.UUID, error) {
	n := min(p.left, int(most))
	p.left -= n
	return make([]uuid.UUID, n), p.do("choose loads")
}

func (p playedLoads) Forget(context.Context, database.Conn, []uuid.UUID) ([]string, error) {
	return []string{"gone.pdf"}, p.do("clear the loads")
}

func (p playedLoads) Documents(context.Context, database.Conn, uuid.UUID) ([]string, error) {
	return []string{"waybill.pdf"}, p.do("list the documents")
}

func (p playedDeliveries) Forget(context.Context, database.Conn, []uuid.UUID) ([]string, error) {
	return []string{"photo.jpg"}, p.do("clear the deliveries")
}

func (p playedDeliveries) Pictures(context.Context, database.Conn, uuid.UUID) ([]string, error) {
	return []string{"signature.png"}, p.do("list the pictures")
}

func (p *played) ForgetLoads(context.Context, database.Conn, []uuid.UUID) error {
	return p.do("delete the texts about them")
}

func (m playedModule) Rename(_ context.Context, _ database.Conn, _, _ uuid.UUID, name string) error {
	return m.do("rename in the " + m.keeps + " to " + name)
}

type (
	playedPhones   struct{ playedModule }
	playedMessages struct{ playedModule }
)

func (m playedPhones) Forget(context.Context, database.Conn, uuid.UUID, uuid.UUID) error {
	return m.do("forget the " + m.keeps)
}

func (m playedMessages) Forget(_ context.Context, _ database.Conn, _ uuid.UUID, to string) error {
	return m.do("delete the " + m.keeps + " to " + to)
}

func (p *played) people() *People {
	module := func(keeps string) playedModule { return playedModule{p, keeps} }
	return NewPeople(PeopleDeps{
		DB: p, Accounts: playedPeople{p}, Sessions: p, Audit: p,
		Names:  []Named{module("history"), module("questions")},
		Phones: []Phones{playedPhones{module("phones")}, playedPhones{module("push tokens")}},
		Texts:  playedMessages{module("texts")}, Emails: playedMessages{module("email")},
	})
}

func (p *played) keeping() *Keeping {
	return NewKeeping(KeepingDeps{
		DB: p, Loads: playedLoads{p}, Deliveries: playedDeliveries{p}, Texts: p, Files: p,
		Log: slog.New(slog.DiscardHandler),
	})
}

func (p *played) companies() *Companies {
	return NewCompanies(CompaniesDeps{
		DB: p, Companies: playedCompanies{p}, Loads: playedLoads{p}, Deliveries: playedDeliveries{p}, Uploads: p,
		Invoices: p, Audit: p, Files: p, Log: slog.New(slog.DiscardHandler),
	})
}

func (p *played) exports() *Exports {
	return NewExports(ExportsDeps{
		DB: p, Companies: playedCompanies{p}, Files: p, Audit: p, Now: func() time.Time { return now },
	})
}

func same(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s: %+v, want %+v", what, got, want)
	}
}

// refused says whether an error is one of a kind, for a person to read.
func refused(t *testing.T, what string, err error, kind apperror.Kind, says string) {
	t.Helper()
	if e, ok := apperror.As(err); !ok || e.Kind != kind || !strings.Contains(e.Message, says) {
		t.Errorf("%s: %v, want %q", what, err, says)
	}
}

func TestAnonymisePerson(t *testing.T) {
	p := newPlayed()
	if err := p.people().AnonymisePerson(t.Context(), almaz, abebe); err != nil || !p.Committed {
		t.Fatalf("%v, kept %v", err, p.Committed)
	}
	same(t, "a driver", p.did, []string{
		"call them Former driver", "rename in the history to Former driver", "rename in the questions to Former driver",
		"forget the phones", "forget the push tokens", "delete the texts to +251911000001", "sign out",
	})
	if !p.Did("AllowForgetting") {
		t.Error("the history may not change")
	}
	same(t, "the audit log", p.wrote, []audit.Entry{audit.Entry{
		Action: "user_anonymised", EntityType: "user", EntityID: abebe, NewValue: map[string]string{"role": "driver"},
	}.By(almaz)})

	p = newPlayed()
	p.who.Role, p.who.Phone, p.who.Email = "dispatcher", nil, new("abebe@abay.et")
	if err := p.people().AnonymisePerson(t.Context(), almaz, abebe); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(p.did, "call them Former staff member") || !slices.Contains(p.did, "delete the email to abebe@abay.et") ||
		slices.ContainsFunc(p.did, func(d string) bool { return strings.HasPrefix(d, "delete the texts") }) {
		t.Errorf("someone of the office with no phone: %v", p.did)
	}
}

func TestAnonymisePersonRefused(t *testing.T) {
	for name, c := range map[string]struct {
		by   identity.Actor
		id   uuid.UUID
		who  func(u *identity.User)
		kind apperror.Kind
		says string
	}{
		"by a dispatcher":            {by: clerk, id: abebe, kind: apperror.KindForbidden},
		"by the operator":            {by: kebede, id: abebe, kind: apperror.KindForbidden},
		"oneself":                    {by: almaz, id: almaz.UserID, kind: apperror.KindInvalid, says: "your own"},
		"someone of another company": {by: almaz, id: uuid.New(), kind: apperror.KindNotFound, says: "Person not found"},
		"someone still active": {
			by: almaz, id: abebe, who: func(u *identity.User) { u.IsActive = true },
			kind: apperror.KindConflict, says: "Deactivate Abebe first",
		},
		"someone removed before": {
			by: almaz, id: abebe, who: func(u *identity.User) { u.AnonymisedAt = &now },
			kind: apperror.KindConflict, says: "already removed",
		},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPlayed()
			if c.who != nil {
				c.who(&p.who)
			}
			refused(t, name, p.people().AnonymisePerson(t.Context(), c.by, c.id), c.kind, c.says)
			if len(p.did) != 0 || p.Committed {
				t.Errorf("did %v all the same", p.did)
			}
		})
	}
}

// failsWhole breaks each step of something in turn, which must then not be kept at all.
func failsWhole(t *testing.T, make func() *played, do func(p *played) error) {
	t.Helper()
	whole := make()
	if err := do(whole); err != nil {
		t.Fatal(err)
	}
	for _, step := range whole.did {
		if strings.HasPrefix(step, "remove ") {
			continue
		}
		t.Run(step, func(t *testing.T) {
			p := make()
			p.breaks = step
			if err := do(p); !errors.Is(err, errDown) {
				t.Errorf("told %v", err)
			}
			if p.Committed || len(p.wrote) != 0 {
				t.Errorf("kept %v, wrote %v", p.Committed, p.wrote)
			}
		})
	}
	t.Run("allowing it", func(t *testing.T) {
		p := make()
		p.Fails["AllowForgetting"] = errDown
		if err := do(p); !errors.Is(err, errDown) || p.Committed {
			t.Errorf("told %v, kept %v", err, p.Committed)
		}
	})
}

func TestAnonymisePersonFails(t *testing.T) {
	withEmail := func() *played {
		p := newPlayed()
		p.who.Email = new("abebe@abay.et")
		return p
	}
	failsWhole(t, withEmail, func(p *played) error { return p.people().AnonymisePerson(t.Context(), almaz, abebe) })
}

func TestForgetCustomers(t *testing.T) {
	p := newPlayed()
	p.left = atOnce + 3
	n, err := p.keeping().ForgetCustomers(t.Context(), now)
	if err != nil || n != atOnce+3 {
		t.Fatalf("cleared %d, %v", n, err)
	}
	turn := []string{
		"choose loads", "clear the deliveries", "clear the loads", "delete the texts about them", "remove photo.jpg",
		"remove gone.pdf",
	}
	same(t, "two turns", p.did, slices.Concat(turn, turn))

	p = newPlayed()
	p.left = atOnce * (mostTurns + 5)
	if n, err := p.keeping().ForgetCustomers(t.Context(), now); err != nil || n != atOnce*mostTurns {
		t.Errorf("of years of loads: %d, %v", n, err)
	}
	p = newPlayed()
	if n, err := p.keeping().ForgetCustomers(t.Context(), now); err != nil || n != 0 || len(p.did) != 1 {
		t.Errorf("with nothing to do: %d, %v, did %v", n, err, p.did)
	}
}

func TestForgetCustomersFails(t *testing.T) {
	some := func() *played {
		p := newPlayed()
		p.left = 3
		return p
	}
	failsWhole(t, some, func(p *played) error {
		_, err := p.keeping().ForgetCustomers(t.Context(), now)
		return err
	})
	// A file that storage keeps is only logged: the records that named it have gone.
	p := some()
	p.breaks = "remove photo.jpg"
	if n, err := p.keeping().ForgetCustomers(t.Context(), now); n != 3 || err != nil || !p.Committed {
		t.Errorf("cleared %d, %v, kept %v", n, err, p.Committed)
	}
}

func TestDeleteCompany(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newPlayed()
		if err := p.companies().Delete(t.Context(), kebede, company, " Abay Freight "); err != nil || !p.Committed {
			t.Fatalf("%v, kept %v", err, p.Committed)
		}
		synctest.Wait()
		same(t, "what it did", p.did, []string{
			"list the pictures", "list the documents", "list the uploads", "cancel the invoices", "delete the audit log",
			"delete the company", "remove signature.png", "remove waybill.pdf", "remove upload.jpg",
		})
		same(t, "the audit log", p.wrote, []audit.Entry{audit.Entry{
			Action: "tenant_deleted", EntityType: "tenant", EntityID: company, NewValue: map[string]any{
				"name": "Abay Freight", "shipments": int64(40), "people": int64(6), "vehicles": int64(3),
				"invoices_kept": int64(2), "invoices_cancelled": "KF-0007, KF-0009",
			},
		}.By(kebede)})
	})
}

func TestDeleteCompanyRefused(t *testing.T) {
	p := newPlayed()
	c := p.companies()
	refused(t, "by its administrator", c.Delete(t.Context(), almaz, company, "Abay Freight"), apperror.KindForbidden, "")
	refused(t, "the platform's own", c.Delete(t.Context(), kebede, kebede.TenantID, "Kiflet"), apperror.KindInvalid, "own account")
	refused(t, "with another name", c.Delete(t.Context(), kebede, company, "Abay"), apperror.KindInvalid, "exactly as shown")
	p.Finds["HoldCompany"] = nil
	refused(t, "one that isn't there", c.Delete(t.Context(), kebede, company, "Abay Freight"), apperror.KindNotFound, "")
	p.Fails["HoldCompany"] = errDown
	if err := c.Delete(t.Context(), kebede, company, "Abay Freight"); !errors.Is(err, errDown) {
		t.Errorf("without a database: %v", err)
	}
	if len(p.did) != 0 || len(p.wrote) != 0 {
		t.Errorf("did %v, wrote %v", p.did, p.wrote)
	}
}

func TestDeleteCompanyFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		whole := newPlayed()
		if err := whole.companies().Delete(t.Context(), kebede, company, "Abay Freight"); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		for _, step := range whole.did {
			p := newPlayed()
			p.breaks = step
			err := p.companies().Delete(t.Context(), kebede, company, "Abay Freight")
			synctest.Wait()
			// Once the company has gone, a file that stays is only logged.
			after := strings.HasPrefix(step, "remove ")
			if after != (err == nil) || after != p.Committed {
				t.Errorf("%s: %v, kept %v", step, err, p.Committed)
			}
		}
	})
}

func TestExport(t *testing.T) {
	p := newPlayed()
	p.Finds["ExportShipments"] = []any{store.ExportShipmentsRow{TrackingNumber: "KF-1"}, store.ExportShipmentsRow{TrackingNumber: "KF-2"}}
	p.Finds["ExportPeople"] = []any{store.ExportPeopleRow{FullName: "Abebe"}}
	got, err := p.exports().Export(t.Context(), almaz)
	if err != nil {
		t.Fatal(err)
	}
	same(t, "the export", got, Export{
		Company: "Abay Freight", At: now,
		Shipments: []store.ExportShipmentsRow{{TrackingNumber: "KF-1"}, {TrackingNumber: "KF-2"}},
		People:    []store.ExportPeopleRow{{FullName: "Abebe"}},
	})
	same(t, "the audit log", p.wrote, []audit.Entry{audit.Entry{
		Action: "data_exported", EntityType: "tenant", EntityID: company,
		NewValue: map[string]int{"shipments": 2, "deliveries": 0, "people": 1},
	}.By(almaz)})
	for _, query := range p.Ran {
		if asked := databasetest.Last[uuid.UUID](t, p.Postgres, query); asked != company {
			t.Errorf("%s was asked for %v", query, asked)
		}
	}
	for name, by := range map[string]identity.Actor{"a dispatcher": clerk, "the operator": kebede} {
		_, err := p.exports().Export(t.Context(), by)
		refused(t, name, err, apperror.KindForbidden, "")
	}
}

func TestExportFails(t *testing.T) {
	for _, query := range []string{
		"ExportShipments", "ExportEvents", "ExportDeliveries", "ExportPeople", "ExportVehicles", "ExportDocuments",
		"ExportCharges", "find the company",
	} {
		p := newPlayed()
		p.Fails[query], p.breaks = errDown, query
		if _, err := p.exports().Export(t.Context(), almaz); !errors.Is(err, errDown) || len(p.wrote) != 0 {
			t.Errorf("%s: %v, wrote %v", query, err, p.wrote)
		}
	}
}

func TestOpen(t *testing.T) {
	p := newPlayed()
	file, err := p.exports().Open(t.Context(), "photo.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := io.ReadAll(file); err != nil || string(b) != "the bytes of photo.jpg" {
		t.Errorf("read %q, %v", b, err)
	}
	p.breaks = "open"
	if _, err := p.exports().Open(t.Context(), "photo.jpg"); !errors.Is(err, errDown) {
		t.Errorf("without storage: %v", err)
	}
}
