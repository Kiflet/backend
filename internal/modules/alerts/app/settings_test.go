package app

import (
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/alerts/domain"
	"github.com/kiflet/backend/internal/modules/alerts/store"
	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

func dispatcher() identity.Actor {
	by := almaz
	by.Role = "dispatcher"
	return by
}

func TestSettingsRules(t *testing.T) {
	p := newPlayed()
	if got, version, err := p.settings().Rules(t.Context(), company); err != nil || version != 0 || got != domain.DefaultRules {
		t.Errorf("of a company that never changed them: %+v at %d, %v", got, version, err)
	}
	kept := domain.Rules{LateMinutes: 45, OfflineOn: true, OfflineMinutes: 90, StopMinutes: 60, RouteOn: true, RouteKm: 12}
	p.ruledBy(kept)
	if got, version, err := p.settings().Rules(t.Context(), company); err != nil || version != 4 || got != kept {
		t.Errorf("%+v at %d, %v", got, version, err)
	}
	p.fails["GetAlertRules"] = errDown
	if _, _, err := p.settings().Rules(t.Context(), company); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestSetRules(t *testing.T) {
	was := domain.DefaultRules
	to := domain.Rules{
		ProblemsOn: true, LateOn: true, LateMinutes: 45, OfflineOn: true, OfflineMinutes: 90, StopOn: true, StopMinutes: 75, RouteKm: 12,
	}
	p := newPlayed()
	p.ruledBy(was)
	if err := p.settings().SetRules(t.Context(), almaz, versions.Parse(versions.Tag(4)), to); err != nil || !p.committed {
		t.Fatal(err)
	}
	if got := p.gave["UpsertAlertRules"]; !reflect.DeepEqual(got, [][]any{{
		company, true, true, int32(45), true, int32(90), true, int32(75), false, int32(12), &almaz.UserID,
	}}) {
		t.Errorf("kept %v", got)
	}
	if want := (audit.Entry{
		Action: "alert_rules_changed", EntityType: audit.OnCompany, EntityID: company, OldValue: was, NewValue: to,
	}).By(almaz); !reflect.DeepEqual(p.recorded, []audit.Entry{want}) {
		t.Errorf("recorded %+v", p.recorded)
	}
	if p.ran[0] != "the company" {
		t.Errorf("the company isn't held first: %v", p.ran)
	}

	wrong := to
	wrong.RouteKm = 0
	for name, c := range map[string]struct {
		by   identity.Actor
		tag  string
		to   domain.Rules
		says func(error) bool
	}{
		"a dispatcher": {dispatcher(), "", to, func(err error) bool { return errors.Is(err, identity.ErrNotAllowed) }},
		"over someone else's change": {almaz, versions.Tag(3), to, func(err error) bool {
			return errors.Is(err, versions.ErrMismatch)
		}},
		"out of the limits": {almaz, "", wrong, func(err error) bool {
			e, ok := errors.AsType[*apperror.Error](err)
			return ok && e.Field == "route_km"
		}},
	} {
		p := newPlayed()
		p.ruledBy(was)
		if err := p.settings().SetRules(t.Context(), c.by, versions.Parse(c.tag), c.to); !c.says(err) || p.gave["UpsertAlertRules"] != nil || p.recorded != nil {
			t.Errorf("%s: %v, after %v", name, err, p.ran)
		}
	}
	for _, step := range []string{"the company", "GetAlertRules", "UpsertAlertRules", "the end"} {
		p := newPlayed()
		p.fails[step] = errDown
		if err := p.settings().SetRules(t.Context(), almaz, versions.Parse(""), to); !errors.Is(err, errDown) {
			t.Errorf("when %s fails: %v", step, err)
		}
	}
}

func TestRecipients(t *testing.T) {
	p := newPlayed()
	p.finds["ListRecipients"] = []any{
		store.ListRecipientsRow{ID: almaz.UserID, FullName: "Almaz", Role: "admin", AlertEmails: domain.Types, EmailConfirmed: true},
		store.ListRecipientsRow{ID: kebede, FullName: "Dawit", Role: "dispatcher", AlertSms: []string{"long_stop"}, HasPhone: true},
	}
	got, err := p.settings().Recipients(t.Context(), company)
	if want := []domain.Recipient{
		{ID: almaz.UserID, Name: "Almaz", Role: "admin", Email: "all", Texts: "none", EmailConfirmed: true},
		{ID: kebede, Name: "Dawit", Role: "dispatcher", Email: "none", Texts: "own", HasPhone: true},
	}; err != nil || !slices.Equal(got, want) {
		t.Errorf("%+v, %v", got, err)
	}
	p.fails["ListRecipients"] = errDown
	if _, err := p.settings().Recipients(t.Context(), company); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestSetRecipients(t *testing.T) {
	who := store.GetRecipientRow{
		ID: kebede, FullName: "Dawit", Role: "dispatcher", AlertEmails: []string{"long_stop"}, AlertSms: []string{}, HasPhone: true,
	}
	set := func(p *played, by identity.Actor, email, texts string) error {
		return p.settings().SetRecipients(t.Context(), by, []domain.RecipientChange{{ID: kebede, Email: email, Texts: texts}})
	}
	p := newPlayed()
	p.finds["GetRecipient"] = []any{who}
	if err := set(p, almaz, "", "all"); err != nil || !p.committed {
		t.Fatal(err)
	}
	if got := p.gave["SetCopies"]; !reflect.DeepEqual(got, [][]any{{[]string{"long_stop"}, domain.Types, kebede, company}}) {
		t.Errorf("kept %v", got)
	}
	if got := p.gave["GetRecipient"]; !reflect.DeepEqual(got, [][]any{{kebede, company}}) {
		t.Errorf("found %v", got)
	}
	if want := (audit.Entry{
		Action: "alert_recipients_changed", EntityType: audit.OnCompany, EntityID: company,
		NewValue: map[string]any{"Dawit": map[string]string{"email": "own", "sms": "all"}},
	}).By(almaz); !reflect.DeepEqual(p.recorded, []audit.Entry{want}) {
		t.Errorf("recorded %+v", p.recorded)
	}

	noPhone := who
	noPhone.HasPhone = false
	refusal := func(kind apperror.Kind, field string) func(error) bool {
		return func(err error) bool {
			e, ok := errors.AsType[*apperror.Error](err)
			return ok && e.Kind == kind && e.Field == field
		}
	}
	for name, c := range map[string]struct {
		by           identity.Actor
		who          []any
		email, texts string
		says         func(error) bool
	}{
		"a dispatcher": {dispatcher(), []any{who}, "all", "none", func(err error) bool {
			return errors.Is(err, identity.ErrNotAllowed)
		}},
		"nobody of theirs":      {almaz, nil, "all", "none", refusal(apperror.KindNotFound, "")},
		"no such choice":        {almaz, []any{who}, "some", "none", refusal(apperror.KindInvalid, "channel")},
		"no such choice, texts": {almaz, []any{who}, "all", "some", refusal(apperror.KindInvalid, "channel")},
		"texts to no number":    {almaz, []any{noPhone}, "all", "problems", refusal(apperror.KindInvalid, "texts")},
	} {
		p := newPlayed()
		p.finds["GetRecipient"] = c.who
		if err := set(p, c.by, c.email, c.texts); !c.says(err) || p.gave["SetCopies"] != nil || p.recorded != nil || p.committed {
			t.Errorf("%s: %v, after %v", name, err, p.ran)
		}
	}
	p = newPlayed()
	p.finds["GetRecipient"] = []any{noPhone}
	if err := set(p, almaz, "all", "none"); err != nil {
		t.Errorf("no texts to no number: %v", err)
	}
	for _, step := range []string{"GetRecipient", "SetCopies", "the end"} {
		p := newPlayed()
		p.finds["GetRecipient"], p.fails[step] = []any{who}, errDown
		if err := set(p, almaz, "all", "none"); !errors.Is(err, errDown) {
			t.Errorf("when %s fails: %v", step, err)
		}
	}
}

func TestEmailed(t *testing.T) {
	p := newPlayed()
	if _, err := p.settings().Emailed(t.Context(), almaz); !errors.Is(err, identity.ErrNoUser) {
		t.Errorf("of nobody: %v", err)
	}
	p.finds["GetRecipient"] = []any{store.GetRecipientRow{ID: almaz.UserID, AlertEmails: []string{"long_stop"}}}
	if got, err := p.settings().Emailed(t.Context(), almaz); err != nil || !slices.Equal(got, []string{"long_stop"}) {
		t.Errorf("%v, %v", got, err)
	}
	p.fails["GetRecipient"] = errDown
	if _, err := p.settings().Emailed(t.Context(), almaz); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestSetEmailed(t *testing.T) {
	p := newPlayed()
	got, err := p.settings().SetEmailed(t.Context(), dispatcher(), []string{"long_stop", "gone", "issue_reported"})
	if want := []string{"issue_reported", "long_stop"}; err != nil || !slices.Equal(got, want) ||
		!reflect.DeepEqual(p.gave["SetEmailCopies"], [][]any{{want, almaz.UserID, company}}) {
		t.Errorf("%v, %v, kept %v", got, err, p.gave)
	}
	p.fails["SetEmailCopies"] = errDown
	if _, err := p.settings().SetEmailed(t.Context(), almaz, nil); !errors.Is(err, errDown) {
		t.Errorf("when they can't be kept: %v", err)
	}
	driver := almaz
	driver.Role = "driver"
	for name, by := range map[string]identity.Actor{"a driver": driver, "an operator": {UserID: uuid.New(), Role: "platform_admin"}} {
		p := newPlayed()
		if _, err := p.settings().SetEmailed(t.Context(), by, nil); !errors.Is(err, identity.ErrNotAllowed) || len(p.ran) != 0 {
			t.Errorf("%s: %v, after %v", name, err, p.ran)
		}
	}
}
