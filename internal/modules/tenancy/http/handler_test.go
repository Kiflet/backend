package http

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/tenancy"
	"github.com/kiflet/backend/internal/modules/tenancy/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// played plays the use cases, on one company.
type played struct{ company tenancy.Company }

func (p *played) Settings(_ context.Context, by identity.Actor) (tenancy.Company, error) {
	if by.TenantID != p.company.ID {
		return tenancy.Company{}, tenancy.ErrNoCompany
	}
	return p.company, nil
}

func (p *played) ChangeSettings(ctx context.Context, by identity.Actor, c app.SettingsChange) (tenancy.Company, error) {
	company, err := p.Settings(ctx, by)
	if err != nil {
		return company, err
	}
	if err := c.Expected.Check(company.Version); err != nil {
		return company, err
	}
	c.Apply(&company.Settings)
	if company.Name == "" {
		return company, apperror.Invalid("name", "Enter the company name.")
	}
	company.Version++
	p.company = company
	return company, nil
}

func (p *played) call(t *testing.T, method, body, ifMatch string, out any) *http.Response {
	t.Helper()
	h := New(Deps{
		Companies: p,
		Previews: func(c tenancy.Company) []Preview {
			return []Preview{{Text: "created", Language: "en", Body: "From " + c.Name, Characters: 17, Parts: 1}}
		},
		PlanName:  func(code string) string { return "The " + code + " plan" },
		DriverApp: "https://kiflet.example/driver", KeptDays: 365,
	})
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: h}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	mux := http.NewServeMux()
	mux.HandleFunc("GET /settings", ops.GetSettings)
	mux.HandleFunc("PATCH /settings", ops.UpdateSettings)

	ctx := identity.WithActor(t.Context(), identity.Actor{Role: "admin", TenantID: p.company.ID})
	r := httptest.NewRequestWithContext(ctx, method, "/settings", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if ifMatch != "" {
		r.Header.Set("If-Match", ifMatch)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
		t.Fatalf("%s /settings: %d %s", method, w.Code, w.Body)
	}
	return w.Result()
}

func abay() *played {
	return &played{tenancy.Company{ID: uuid.New(), Version: 4, Plan: "fleet", Settings: tenancy.Settings{
		Name: "Abay Freight", ContactPhone: "0911234567", RegionCity: "Adama", MaxActivePerDriver: 3, CustomerLanguage: "am",
	}}}
}

func TestGetSettings(t *testing.T) {
	var got api.CompanySettings
	res := abay().call(t, http.MethodGet, "", "", &got)
	if res.StatusCode != http.StatusOK || res.Header.Get("ETag") != `"4"` {
		t.Errorf("%d, ETag %s", res.StatusCode, res.Header.Get("ETag"))
	}
	if got.Name != "Abay Freight" || got.ContactPhone == nil || *got.ContactPhone != "0911234567" || got.Tin != nil || got.ContactEmail != nil {
		t.Errorf("the profile: %+v", got)
	}
	if got.Plan != (api.CodeLabel{Code: "fleet", Label: "The fleet plan"}) || got.KeptDays != 365 || got.DriverAppUrl != "https://kiflet.example/driver" {
		t.Errorf("around it: %+v", got)
	}
	if len(got.Languages) != len(text.Languages) || len(got.Towns) == 0 {
		t.Errorf("%d languages and %d towns to choose from", len(got.Languages), len(got.Towns))
	}
	if len(got.Previews) != 1 || got.Previews[0].Text.Code != "created" || got.Previews[0].Text.Label == "" ||
		got.Previews[0].Body != "From Abay Freight" || got.Previews[0].Characters != 17 || got.Previews[0].Parts != 1 {
		t.Errorf("what the texts say: %+v", got.Previews)
	}
}

func TestUpdateSettings(t *testing.T) {
	p := abay()
	var got api.CompanySettings
	res := p.call(t, http.MethodPatch, `{"tin":"0012345678","sms_on_delayed":true,"contact_phone":""}`, `"4"`, &got)
	if res.StatusCode != http.StatusOK || res.Header.Get("ETag") != `"5"` {
		t.Errorf("%d, ETag %s", res.StatusCode, res.Header.Get("ETag"))
	}
	if got.Tin == nil || *got.Tin != "0012345678" || !got.SmsOnDelayed || got.ContactPhone != nil {
		t.Errorf("changed to %+v", got)
	}
	if got.Name != "Abay Freight" || got.MaxActivePerDriver != 3 {
		t.Errorf("what was left out changed: %+v", got)
	}
}

func TestUpdateSettingsRefused(t *testing.T) {
	p := abay()
	var stale api.UpdateSettings412JSONResponse
	res := p.call(t, http.MethodPatch, `{"name":"Tana Freight"}`, `"3"`, &stale.Body)
	if res.StatusCode != http.StatusPreconditionFailed || res.Header.Get("ETag") != `"4"` || stale.Body.Current.Name != "Abay Freight" ||
		stale.Body.Error.Message == "" {
		t.Errorf("made from an old copy: %d, ETag %s, %+v", res.StatusCode, res.Header.Get("ETag"), stale.Body)
	}
	var refused api.Error
	res = p.call(t, http.MethodPatch, `{"name":""}`, "", &refused)
	if res.StatusCode != http.StatusBadRequest || refused.Error.Fields == nil || (*refused.Error.Fields)["name"] == "" {
		t.Errorf("no name: %d %+v", res.StatusCode, refused.Error)
	}
	if p.company.Version != 4 {
		t.Errorf("a refused change was made: %+v", p.company)
	}
}

// TestApplyKnowsEveryField: a setting that the API takes and apply forgets
// would be answered 200 and never kept.
func TestApplyKnowsEveryField(t *testing.T) {
	change := reflect.TypeFor[api.CompanySettingsChange]()
	for i := range change.NumField() {
		field := change.Field(i)
		var c api.CompanySettingsChange
		value := reflect.New(field.Type.Elem())
		switch value.Elem().Kind() {
		case reflect.Bool:
			value.Elem().SetBool(true)
		case reflect.Int:
			value.Elem().SetInt(7)
		case reflect.String:
			value.Elem().SetString("new")
		default:
			t.Fatalf("%s is a %s", field.Name, value.Elem().Kind())
		}
		reflect.ValueOf(&c).Elem().Field(i).Set(value)
		var got tenancy.Settings
		if apply(c, &got); got == (tenancy.Settings{}) {
			t.Errorf("%s is not applied", field.Name)
		}
	}
}
