package http

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/versions"
)

// vehicles is a small fleet, answering as a module does.
type vehicles struct {
	api.StrictServerInterface
	changed api.VehicleChange
	paged   [2]int
	fails   error
}

func (v *vehicles) ListVehicles(
	_ context.Context, r api.ListVehiclesRequestObject,
) (api.ListVehiclesResponseObject, error) {
	number, length := Page(r.Params.Page, r.Params.PerPage)
	v.paged = [2]int{number, length}
	return api.ListVehicles200JSONResponse{Page: number, PerPage: length}, v.fails
}

func (v *vehicles) UpdateVehicle(
	ctx context.Context, r api.UpdateVehicleRequestObject,
) (api.UpdateVehicleResponseObject, error) {
	if v.fails != nil {
		return nil, v.fails
	}
	v.changed = *r.Body
	tag, want := versions.Tag(3), versions.Expected(nil)
	if r.Params.IfMatch != nil {
		want = versions.Parse(*r.Params.IfMatch)
	}
	if errors.Is(want.Check(3), versions.ErrMismatch) {
		out := api.UpdateVehicle412JSONResponse{}
		out.Body.Error, out.Headers.ETag = Mismatch(ctx).Error, &tag
		return out, nil
	}
	return api.UpdateVehicle200JSONResponse{
		Body: api.VehicleDetail{Id: r.Id}, Headers: api.UpdateVehicle200ResponseHeaders{ETag: &tag},
	}, nil
}

func (v *vehicles) routes() http.Handler {
	ops := Operations(v, NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Use(ReadablePages, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = http.MaxBytesReader(w, r.Body, 200)
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/vehicles", ops.ListVehicles)
	r.Patch("/vehicles/{id}", ops.UpdateVehicle)
	return r
}

// TestOperations: the generated server reads the requests, and every answer,
// a refusal included, has the API's shape.
func TestOperations(t *testing.T) {
	path := "/vehicles/" + uuid.NewString()
	for _, tc := range []struct {
		name, path, body, ifMatch string
		fails                     error
		status                    int
		holds                     string
	}{
		{"a change", path, `{"plate":"3-A54321 AA"}`, "", nil, 200, `"id":`},
		{"a change to the copy held", path, `{}`, `"3"`, nil, 200, `"id":`},
		{"a change to an older copy", path, `{}`, `"2"`, nil, 412, `"code":"version_mismatch"`},
		{"an ID there can't be", "/vehicles/12", `{}`, "", nil, 404, `"message":"Not found."`},
		{"not JSON", path, `{"plate"`, "", nil, 400, `"message":"The request body is not valid JSON."`},
		{"another type", path, `{"capacity_kg":"heavy"}`, "", nil, 400, `"message":"The request body is not valid JSON."`},
		{"no body", path, ``, "", nil, 400, `"message":"The request body is not valid JSON."`},
		{"too large", path, `{"plate":"` + strings.Repeat("A", 200) + `"}`, "", nil, 413, `Send less at a time.`},
		{
			"refused", path, `{}`, "", apperror.Invalid("plate", "A plate is needed."), 400,
			`"fields":{"plate":"A plate is needed."}`,
		},
		{"a fault of ours", path, `{}`, "", errors.New("the database is down"), 500, `"code":"internal"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPatch, tc.path, strings.NewReader(tc.body))
			if tc.ifMatch != "" {
				r.Header.Set("If-Match", tc.ifMatch)
			}
			w := httptest.NewRecorder()
			(&vehicles{fails: tc.fails}).routes().ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.holds) {
				t.Errorf("answered %d %s; want %d with %s", w.Code, w.Body, tc.status, tc.holds)
			}
			if strings.Contains(w.Body.String(), "database") {
				t.Error("the caller was told what went wrong inside")
			}
			if got := w.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("may be kept: Cache-Control %q", got)
			}
			if got := w.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type %q", got)
			}
		})
	}
}

// TestPartialUpdates: an operation is told a field left out from null.
func TestPartialUpdates(t *testing.T) {
	v := &vehicles{}
	r := httptest.NewRequest(http.MethodPatch, "/vehicles/"+uuid.NewString(),
		strings.NewReader(`{"capacity_kg":null,"insurance_expires_on":"tomorrow"}`))
	v.routes().ServeHTTP(httptest.NewRecorder(), r)
	in := v.changed
	if !in.CapacityKg.Set || in.CapacityKg.Value != nil || in.InspectionDueOn.Set ||
		in.InsuranceExpiresOn.Value == nil || *in.InsuranceExpiresOn.Value != "tomorrow" {
		t.Errorf("read as %+v", in)
	}
}

// TestPages: a page that can't be read is the first.
func TestPages(t *testing.T) {
	for query, want := range map[string][2]int{
		"":                         {1, 50},
		"?page=3&per_page=20":      {3, 20},
		"?page=0&per_page=0":       {1, 50},
		"?page=-1&per_page=101":    {1, 50},
		"?per_page=100":            {1, 100},
		"?page=abc&per_page=ten":   {1, 50},
		"?page=&per_page=":         {1, 50},
		"?page=2&per_page=ten&q=a": {2, 50},
	} {
		v, w := &vehicles{}, httptest.NewRecorder()
		v.routes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/vehicles"+query, http.NoBody))
		if w.Code != http.StatusOK || v.paged != want {
			t.Errorf("%q: %d, page and length %v; want %v (%s)", query, w.Code, v.paged, want, w.Body)
		}
	}
}

func TestParamError(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	for _, tc := range []struct {
		err   error
		field string
	}{
		{&api.InvalidParamFormatError{ParamName: "from", Err: io.EOF}, "from"},
		{&api.RequiredParamError{ParamName: "to"}, "to"},
		{&api.TooManyValuesForParamError{ParamName: "If-Match", Count: 2}, "If-Match"},
		{io.EOF, ""},
	} {
		got, ok := apperror.As(paramError(r, tc.err))
		if !ok || got.Kind != apperror.KindInvalid || got.Field != tc.field || got.Message == "" {
			t.Errorf("%v: told %+v", tc.err, got)
		}
	}
}

// TestLanguage: an operation is told which language the request asks for.
func TestLanguage(t *testing.T) {
	for asked, want := range map[string]string{"": "en", "am": "am", "am-ET,am;q=0.9": "am", "fr": "en"} {
		var got string
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.Header.Set("Accept-Language", asked)
		inLanguage(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			got = Language(r.Context())
		})).ServeHTTP(httptest.NewRecorder(), r)
		if got != want {
			t.Errorf("%q is answered in %q, want %q", asked, got, want)
		}
	}
}

// TestRefusing: an operation's own words are said of its own parameters, and of no others.
func TestRefusing(t *testing.T) {
	own := apperror.Invalid("driver", "Choose one of your drivers.")
	var got error
	Refusing(map[string]error{"driver": own}, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		for _, about := range []error{&api.InvalidParamFormatError{ParamName: "driver"}, &api.RequiredParamError{ParamName: "driver"}} {
			if got = paramError(r, about); !errors.Is(got, own) {
				t.Errorf("%v: told %v", about, got)
			}
		}
		if other, _ := apperror.As(paramError(r, &api.InvalidParamFormatError{ParamName: "from"})); other.Field != "from" {
			t.Errorf("of another: %+v", other)
		}
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/reports", http.NoBody))
	if got == nil {
		t.Error("the operation wasn't called")
	}
}

func TestWithoutEmpty(t *testing.T) {
	var got string
	h := WithoutEmpty("driver", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.RawQuery }))
	for query, want := range map[string]string{
		"": "", "driver=": "", "driver=&from=2026-12-01": "from=2026-12-01", "driver=abebe": "driver=abebe", "from=": "from=",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/reports?"+query, http.NoBody))
		if got != want {
			t.Errorf("%q becomes %q, want %q", query, got, want)
		}
	}
}

// TestReadableFlag: what is neither true nor false isn't refused, but passed over.
func TestReadableFlag(t *testing.T) {
	var got string
	h := ReadableFlag("active", http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = r.URL.RawQuery }))
	for query, want := range map[string]string{
		"": "", "active=true": "active=true", "q=abe&active=false": "q=abe&active=false",
		"q=abe&active=yes": "q=abe", "active=": "", "active=0": "",
	} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/drivers?"+query, http.NoBody))
		if got != want {
			t.Errorf("%q becomes %q, want %q", query, got, want)
		}
	}
}
