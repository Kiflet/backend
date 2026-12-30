package app

import (
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// warehouse is a key as it is stored, and stock what it opens.
const stock = "kf_abcdefghijklmnopqrstuvwxyz"

var warehouse = store.ApiKey{
	ID: uuid.New(), TenantID: company, Name: "Warehouse", Prefix: "kf_abcdef", KeyHash: domain.HashOf(stock),
	CreatedAt: now, LastUsedAt: &now,
}

func TestListKeys(t *testing.T) {
	p := newPlayed()
	revoked := warehouse
	revoked.RevokedAt = &now
	p.finds["ListKeys"] = []any{warehouse, revoked}
	got, err := p.keys().List(t.Context(), company)
	want := domain.Key{ID: warehouse.ID, Name: "Warehouse", Prefix: "kf_abcdef", CreatedAt: now, LastUsedAt: &now}
	gone := want
	gone.RevokedAt = &now
	if err != nil || !reflect.DeepEqual(got, []domain.Key{want, gone}) {
		t.Errorf("%+v, %v", got, err)
	}
	p.fails["ListKeys"] = errDown
	if _, err := p.keys().List(t.Context(), company); !errors.Is(err, errDown) {
		t.Errorf("when they can't be read: %v", err)
	}
}

func TestCreateKey(t *testing.T) {
	p := newPlayed()
	p.finds["CountWorkingKeys"], p.finds["CreateKey"] = []any{int64(9)}, []any{warehouse}
	secret, made, err := p.keys().Create(t.Context(), almaz, " Warehouse ")
	if err != nil || made.ID != warehouse.ID || !p.committed {
		t.Fatalf("%+v, %v", made, err)
	}
	if got := p.gave["CreateKey"]; !reflect.DeepEqual(got, [][]any{{
		company, "Warehouse", domain.PrefixOf(secret), domain.HashOf(secret), &almaz.UserID,
	}}) {
		t.Errorf("of the key %s is kept %v", secret, got)
	}
	if want := (audit.Entry{
		Action: "api_key_created", EntityType: "api_key", EntityID: warehouse.ID,
		NewValue: map[string]string{"name": "Warehouse", "prefix": "kf_abcdef"},
	}).By(almaz); !reflect.DeepEqual(p.recorded, []audit.Entry{want}) {
		t.Errorf("recorded %+v", p.recorded)
	}
	if p.ran[0] != "the company" {
		t.Errorf("the company isn't held first: %v", p.ran)
	}
}

func TestCreateKeyRefused(t *testing.T) {
	for name, c := range map[string]struct {
		by    identity.Actor
		name  string
		has   int64
		fails string
		want  error
	}{
		"to a dispatcher":            {by: hana, name: "Warehouse", want: identity.ErrNotAllowed},
		"without a name":             {by: almaz, want: apperror.Invalid("name", "Name the key after what will use it, in up to 60 characters.")},
		"the eleventh":               {by: almaz, name: "Warehouse", has: 10, want: domain.ErrTooManyKeys},
		"the company can't be held":  {by: almaz, name: "Warehouse", fails: "the company", want: errDown},
		"they can't be counted":      {by: almaz, name: "Warehouse", fails: "CountWorkingKeys", want: errDown},
		"it can't be stored":         {by: almaz, name: "Warehouse", fails: "CreateKey", want: errDown},
		"it isn't stored in the end": {by: almaz, name: "Warehouse", fails: "the end", want: errDown},
	} {
		p := newPlayed()
		p.finds["CountWorkingKeys"], p.finds["CreateKey"] = []any{c.has}, []any{warehouse}
		p.fails[c.fails] = errDown
		secret, made, err := p.keys().Create(t.Context(), c.by, c.name)
		if !errors.Is(err, c.want) && !reflect.DeepEqual(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if secret != "" || made.ID != uuid.Nil || p.committed {
			t.Errorf("%s: a key all the same: %q, %+v", name, secret, made)
		}
	}
}

func TestRevokeKey(t *testing.T) {
	p := newPlayed()
	p.finds["RevokeKey"] = []any{warehouse}
	if err := p.keys().Revoke(t.Context(), almaz, warehouse.ID); err != nil || !p.committed {
		t.Fatal(err)
	}
	if got := p.gave["RevokeKey"]; !reflect.DeepEqual(got, [][]any{{warehouse.ID, company}}) {
		t.Errorf("revoked %v", got)
	}
	if want := (audit.Entry{
		Action: "api_key_revoked", EntityType: "api_key", EntityID: warehouse.ID,
		OldValue: map[string]string{"name": "Warehouse", "prefix": "kf_abcdef"},
	}).By(almaz); !reflect.DeepEqual(p.recorded, []audit.Entry{want}) {
		t.Errorf("recorded %+v", p.recorded)
	}
	if err := p.keys().Revoke(t.Context(), hana, warehouse.ID); !errors.Is(err, identity.ErrNotAllowed) {
		t.Errorf("by a dispatcher: %v", err)
	}
	p = newPlayed()
	if err := p.keys().Revoke(t.Context(), almaz, warehouse.ID); !errors.Is(err, domain.ErrNoKey) || len(p.recorded) > 0 {
		t.Errorf("one that there isn't: %v", err)
	}
}

func TestAuthenticate(t *testing.T) {
	from := identity.ClientInfo{IP: "196.188.0.1", UserAgent: "stock/2"}
	row := store.FindKeyRow{ID: warehouse.ID, TenantID: company, Name: "Warehouse", TenantActive: true}
	p := newPlayed()
	p.finds["FindKey"] = []any{row}
	// That its use can't be recorded keeps no one out.
	p.fails["TouchKey"] = errDown
	got, err := p.keys().Authenticate(t.Context(), stock, from)
	if want := (identity.Actor{
		TenantID: company, KeyID: warehouse.ID, Name: "API: Warehouse", Source: identity.SourceAPI,
		IP: "196.188.0.1", UserAgent: "stock/2",
	}); err != nil || got != want {
		t.Errorf("acts as %+v, %v", got, err)
	}
	if !reflect.DeepEqual(p.gave["FindKey"], [][]any{{domain.HashOf(stock)}}) ||
		!reflect.DeepEqual(p.gave["TouchKey"], [][]any{{warehouse.ID}}) {
		t.Errorf("asked %v", p.gave)
	}

	row.TenantActive = false
	for name, c := range map[string]struct {
		key   string
		finds []any
		fails error
		want  error
	}{
		"no key at all":         {"", []any{row}, nil, domain.ErrBadKey},
		"one nobody has":        {stock, nil, nil, domain.ErrBadKey},
		"a suspended company's": {stock, []any{row}, nil, identity.Suspended("help@kiflet.example")},
		"when it can't be read": {stock, []any{row}, errDown, errDown},
	} {
		p := newPlayed()
		p.finds["FindKey"], p.fails["FindKey"] = c.finds, c.fails
		who, err := p.keys().Authenticate(t.Context(), c.key, from)
		if who != (identity.Actor{}) || (!errors.Is(err, c.want) && !reflect.DeepEqual(err, c.want)) {
			t.Errorf("%s: %+v, %v; want %v", name, who, err, c.want)
		}
		if len(p.gave["TouchKey"]) > 0 {
			t.Errorf("%s: noted as used", name)
		}
	}
}
