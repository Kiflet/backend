//go:build integration

package integration

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	alertsapp "github.com/kiflet/backend/internal/modules/alerts/app"
	alertsdomain "github.com/kiflet/backend/internal/modules/alerts/domain"
	auditapp "github.com/kiflet/backend/internal/modules/audit/app"
	"github.com/kiflet/backend/internal/modules/fleet"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/events"
	"github.com/kiflet/backend/internal/platform/versions"
)

// heldCompanies hold no company, for a test of what comes after.
type heldCompanies struct{}

func (heldCompanies) Hold(_ context.Context, _ *database.Tx, id uuid.UUID) (tenancy.Company, error) {
	return tenancy.Company{ID: id}, nil
}

// TestAlertsOfAnotherCompany (FR-033 AC-033.5): a company's alerts, its rules and who gets
// a copy, asked for or changed as if they were another company's, are never seen or
// touched, on a connection that sees every company's rows; and what is past keeping goes,
// whoever's it is.
func TestAlertsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Alerts"), e.company("Asked Alerts")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, _, _ := theirs.addDriver("Kenenisa Bekele")
	id, _ := theirs.book("Addis Ababa", "Adama", driverID)
	owner := scalar[uuid.UUID](t, `SELECT id FROM users WHERE phone = $1`, theirs.phone)
	exec(t, `INSERT INTO alerts (tenant_id, shipment_id, alert_type, severity, message) VALUES ($1, $2, 'issue_reported', 'critical', 'Flat tyre')`, them, id)
	exec(t, `INSERT INTO alerts (tenant_id, driver_id, alert_type, severity, message, episode) VALUES ($1, $2, 'licence_due', 'warning', 'It runs out', 'due/2027-01-01')`, them, driverID)
	exec(t, `UPDATE users SET alert_emails = '{long_stop}' WHERE id = $1`, owner)

	db := everyRow{pool}
	inbox := alertsapp.NewInbox(db, time.UTC, time.Now)
	settings := alertsapp.NewSettings(db, heldCompanies{}, auditapp.NewLog(slog.New(slog.DiscardHandler)))
	alerts := alertsapp.New(alertsapp.Deps{DB: db, Zone: time.UTC, Now: time.Now})
	admin := func(company, person uuid.UUID) identity.Actor {
		return identity.Actor{TenantID: company, UserID: person, Role: "admin"}
	}
	open := func(company uuid.UUID) (listed, counted, unread int) {
		t.Helper()
		page, err := inbox.Page(everyone, company, alertsapp.Asked{Tab: alertsdomain.TabOpen, Number: 1, Length: 10})
		if err != nil {
			t.Fatal(err)
		}
		if unread, err = inbox.Unread(everyone, company, owner); err != nil {
			t.Fatal(err)
		}
		return len(page.Alerts), page.Counts[alertsdomain.TabOpen], unread
	}
	if listed, counted, unread := open(them); listed != 2 || counted != 2 || unread != 2 {
		t.Fatalf("their own: %d listed of %d, %d unread", listed, counted, unread)
	}
	if listed, counted, unread := open(us); listed+counted+unread != 0 {
		t.Errorf("as ours: %d listed of %d, %d unread", listed, counted, unread)
	}

	// Closed as ours: by hand, by what happens to the load, and by the new papers.
	alertID := scalar[uuid.UUID](t, `SELECT id FROM alerts WHERE tenant_id = $1 AND alert_type = 'issue_reported'`, them)
	if e, ok := errors.AsType[*apperror.Error](inbox.Resolve(everyone, admin(us, owner), alertID, "")); !ok || e.Kind != apperror.KindNotFound {
		t.Errorf("resolved as ours: %v", e)
	}
	back := shipments.Changed{
		Shipment: shipments.Shipment{ID: uuid.MustParse(id), TenantID: us},
		Change:   shipments.Change{Type: "status_changed", To: "in_transit"},
	}
	follow := func(ctx context.Context, tx *database.Tx) error {
		return alerts.Follow(ctx, tx, events.Event{Type: "shipment.status_changed", Payload: back})
	}
	if err := db.InTx(everyone, follow); err != nil {
		t.Fatal(err)
	}
	if err := alerts.PaperRenewed(everyone, db, us, fleet.Licence, uuid.MustParse(driverID)); err != nil {
		t.Fatal(err)
	}
	if err := inbox.MarkSeen(everyone, admin(us, owner)); err != nil {
		t.Fatal(err)
	}
	if listed, _, unread := open(them); listed != 2 || unread != 2 {
		t.Errorf("after ours was closed and seen, theirs has %d open and %d unread", listed, unread)
	}

	// Their rules and their people, as ours.
	loud := alertsdomain.DefaultRules
	loud.LateMinutes = 90
	if err := settings.SetRules(everyone, admin(them, owner), versions.Parse(""), loud); err != nil {
		t.Fatal(err)
	}
	if rules, version, err := settings.Rules(everyone, us); err != nil || version != 0 || rules != alertsdomain.DefaultRules {
		t.Errorf("our rules became theirs: %+v at %d, %v", rules, version, err)
	}
	people, err := settings.Recipients(everyone, us)
	if err != nil || slices.ContainsFunc(people, func(p alertsdomain.Recipient) bool { return p.ID == owner }) {
		t.Errorf("our office: %+v, %v", people, err)
	}
	if _, err := settings.Emailed(everyone, admin(us, owner)); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("what theirs is emailed, as ours: %v", err)
	}
	if _, err := settings.SetEmailed(everyone, admin(us, owner), []string{"delivered"}); err != nil {
		t.Fatal(err)
	}
	change := []alertsdomain.RecipientChange{{ID: owner, Email: "none", Texts: "none"}}
	if e, ok := errors.AsType[*apperror.Error](settings.SetRecipients(everyone, admin(us, owner), change)); !ok || e.Kind != apperror.KindNotFound {
		t.Errorf("theirs changed as ours: %v", e)
	}
	if got, err := settings.Emailed(everyone, admin(them, owner)); err != nil || !slices.Equal(got, []string{"long_stop"}) {
		t.Errorf("theirs is emailed %v, %v", got, err)
	}

	// Theirs closes with their own, and goes once it is past keeping.
	back.Shipment.TenantID = them
	if err := db.InTx(everyone, follow); err != nil {
		t.Fatal(err)
	}
	if err := alerts.PaperRenewed(everyone, db, them, fleet.Licence, uuid.MustParse(driverID)); err != nil {
		t.Fatal(err)
	}
	if listed, _, _ := open(them); listed != 0 {
		t.Errorf("%d of theirs still open", listed)
	}
	exec(t, `UPDATE alerts SET created_at = now() - INTERVAL '91 days' WHERE id = $1`, alertID)
	if err := alerts.DeleteOld(everyone); err != nil {
		t.Fatal(err)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM alerts WHERE tenant_id = $1`, them); n != 1 {
		t.Errorf("%d alerts kept after 90 days, want the newer one", n)
	}
}

// TestCopiesOfAnAlert (FR-033 AC-033.4): a copy goes to those of the company's office who
// asked for that kind of alert, at an address or a number they can be reached at, and to
// nobody else's.
func TestCopiesOfAnAlert(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Copied Alerts"), e.company("Other Copies")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	exec(t, `UPDATE users SET alert_emails = '{long_stop}', alert_sms = '{long_stop}', email_verified_at = now(),
		email = 'owner-' || id || '@example.com' WHERE phone IN ($1, $2)`, ours.phone, theirs.phone)
	raise := func(kind string) {
		t.Helper()
		err := everyRow{pool}.InTx(everyone, func(ctx context.Context, tx *database.Tx) error {
			return e.app.Alerts.Raise(ctx, tx, alertsdomain.Alert{TenantID: us, Type: kind, Severity: "warning", Message: "It stands"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	copies := func() (texts, emails int64) {
		return scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE purpose = 'alert' AND phone IN ($1, $2)`, ours.phone, theirs.phone),
			scalar[int64](t, `SELECT count(*) FROM emails WHERE purpose = 'alert' AND tenant_id IN ($1, $2)`, us, them)
	}
	raise("route_deviation")
	if texts, emails := copies(); texts+emails != 0 {
		t.Errorf("%d texts and %d emails of an alert that nobody asked for", texts, emails)
	}
	raise("long_stop")
	raise("long_stop") // it is open already
	if texts, emails := copies(); texts != 1 || emails != 1 {
		t.Errorf("%d texts and %d emails, want one each", texts, emails)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM sms_messages WHERE purpose = 'alert' AND phone = $1`, theirs.phone); n != 0 {
		t.Errorf("%d texts to another company's office", n)
	}
}
