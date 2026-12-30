package http

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/app"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// drawer is a load's papers, played: one document and one charge.
type drawer struct {
	*office
	document app.Document
	charge   app.Charge
	fails    error

	added   app.Upload
	charged app.Charge
	gone    uuid.UUID
}

func filed() *drawer {
	return &drawer{
		office: booked(),
		document: app.Document{
			ID: uuid.New(), Kind: "customs", Name: "Customs ፩.pdf", ContentType: "application/pdf", SizeBytes: 4,
			AddedBy: "Almaz", AddedAt: morning.In(addis),
		},
		charge: app.Charge{ID: uuid.New(), Description: "Freight", Santim: 900_000, AddedAt: morning.In(addis)},
	}
}

// of says whether what is asked is about the load.
func (d *drawer) of(tenantID, load uuid.UUID) error {
	if tenantID != company || load != d.load.ID {
		return errors.New("another load's")
	}
	return d.fails
}

func (d *drawer) Documents(_ context.Context, tenantID, load uuid.UUID) ([]app.Document, error) {
	return []app.Document{d.document}, d.of(tenantID, load)
}

func (d *drawer) AddDocument(_ context.Context, by identity.Actor, u app.Upload) (app.Document, error) {
	d.added = u
	return d.document, d.of(by.TenantID, u.Load)
}

func (d *drawer) OpenDocument(
	_ context.Context, tenantID, load, id uuid.UUID,
) (app.Document, io.ReadCloser, error) {
	if id != d.document.ID {
		return app.Document{}, nil, apperror.NotFound("Document not found.")
	}
	return d.document, io.NopCloser(strings.NewReader("%PDF")), d.of(tenantID, load)
}

func (d *drawer) RemoveDocument(_ context.Context, by identity.Actor, load, id uuid.UUID) error {
	d.gone = id
	return d.of(by.TenantID, load)
}

func (d *drawer) Charges(_ context.Context, tenantID, load uuid.UUID) ([]app.Charge, int64, error) {
	return []app.Charge{d.charge}, d.charge.Santim, d.of(tenantID, load)
}

func (d *drawer) AddCharge(_ context.Context, by identity.Actor, load uuid.UUID, what string, santim int64) error {
	d.charged = app.Charge{Description: what, Santim: santim}
	return d.of(by.TenantID, load)
}

func (d *drawer) RemoveCharge(_ context.Context, by identity.Actor, load, id uuid.UUID) error {
	d.gone = id
	return d.of(by.TenantID, load)
}

func (d *drawer) call(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := http.Header{}
	if strings.Contains(path, "/documents?") {
		h.Set("Content-Type", "application/pdf")
	}
	return call(t, New(Deps{Bookings: d, Papers: d}), method, d.path(path), body, h)
}

func (d *drawer) url() string { return "/documents/" + d.document.ID.String() }

func TestShipmentDocuments(t *testing.T) {
	d := filed()
	want := api.ShipmentDocument{
		Id: d.document.ID, Name: "Customs ፩.pdf", Kind: api.CodeLabel{Code: "customs", Label: "Customs papers"},
		ContentType: "application/pdf", SizeBytes: 4, AddedAt: morning, AddedBy: "Almaz",
		Url: "/api/v1/shipments/" + d.load.ID.String() + d.url(),
	}
	var got api.ShipmentDocuments
	read(t, d.call(t, http.MethodGet, "/documents", ""), http.StatusOK, &got)
	if !slices.Equal(got.Documents, []api.ShipmentDocument{want}) || len(got.Kinds) != 6 || got.MaxBytes != 10<<20 || got.Most != 30 {
		t.Errorf("listed %+v", got)
	}
	var added api.ShipmentDocument
	read(t, d.call(t, http.MethodPost, "/documents?kind=customs&name=Customs.pdf", "%PDF"), http.StatusCreated, &added)
	if u := d.added; added != want || u.Load != d.load.ID || u.Kind != "customs" || u.Name != "Customs.pdf" || string(u.Content) != "%PDF" {
		t.Errorf("kept %+v, and answered %+v", u, added)
	}
	if w := d.call(t, http.MethodPost, "/documents", ""); w.Code != http.StatusCreated || d.added.Kind != "" || len(d.added.Content) != 0 {
		t.Errorf("with nothing, asked for %+v: %d", d.added, w.Code) // which the use case refuses
	}
	if w := d.call(t, http.MethodPost, "/documents?kind=other", strings.Repeat("a", apihttp.MaxBody+1)); w.Code != http.StatusRequestEntityTooLarge ||
		!strings.Contains(w.Body.String(), "The file is larger than 10 MB.") {
		t.Errorf("too large: %d %s", w.Code, w.Body)
	}
	if w := d.call(t, http.MethodDelete, d.url(), ""); w.Code != http.StatusOK || d.gone != d.document.ID {
		t.Errorf("removed %v: %d %s", d.gone, w.Code, w.Body)
	}
}

func TestShipmentDocumentFile(t *testing.T) {
	d := filed()
	for query, shown := range map[string]string{
		"": "inline", "?download=": "inline", "?download=false": "inline", "?download=true": "attachment",
	} {
		w := d.call(t, http.MethodGet, d.url()+query, "")
		h := w.Header()
		if w.Code != http.StatusOK || w.Body.String() != "%PDF" || h.Get("Content-Type") != "application/pdf" || h.Get("Content-Length") != "4" ||
			h.Get("Cache-Control") != "private, max-age=3600" || h.Get("X-Content-Type-Options") != "nosniff" ||
			!strings.HasSuffix(h.Get("Content-Security-Policy"), "; sandbox") {
			t.Errorf("%q: %d %s, %v", query, w.Code, w.Body, h)
		}
		if got, want := h.Get("Content-Disposition"), shown+"; filename*=utf-8''Customs%20%E1%8D%A9.pdf"; got != want {
			t.Errorf("%q: %s, want %s", query, got, want)
		}
	}
	if w := d.call(t, http.MethodGet, d.url()+"?download=yes", ""); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), `"fields":{"download":"Send true or false."}`) {
		t.Errorf("neither: %d %s", w.Code, w.Body)
	}
	file := documentFile{document: d.document, content: io.NopCloser(strings.NewReader("%PDF"))}
	if err := file.VisitGetShipmentDocumentResponse(&gone{ResponseWriter: httptest.NewRecorder()}); err == nil {
		t.Error("no error when the browser has gone")
	}
}

func TestShipmentCharges(t *testing.T) {
	d := filed()
	want := api.ShipmentCharge{Id: d.charge.ID, Description: "Freight", AmountSantim: 900_000, AddedAt: morning}
	for method, status := range map[string]int{http.MethodGet: http.StatusOK, http.MethodPost: http.StatusCreated} {
		var got api.ShipmentCharges
		read(t, d.call(t, method, "/charges", `{"description":"Freight","amount_santim":900000}`), status, &got)
		if !slices.Equal(got.Charges, []api.ShipmentCharge{want}) || got.TotalSantim != 900_000 {
			t.Errorf("%s: %+v", method, got)
		}
	}
	if want := (app.Charge{Description: "Freight", Santim: 900_000}); d.charged != want {
		t.Errorf("charged %+v", d.charged)
	}
	if w := d.call(t, http.MethodDelete, "/charges/"+d.charge.ID.String(), ""); w.Code != http.StatusOK || d.gone != d.charge.ID {
		t.Errorf("removed %v: %d %s", d.gone, w.Code, w.Body)
	}
}

// TestPapersRefused: what isn't there is said by name, another company's load
// before its papers, and what fails inside isn't told.
func TestPapersRefused(t *testing.T) {
	requests := []string{
		"GET /documents", "POST /documents?kind=other", "GET /documents/{id}", "DELETE /documents/{id}",
		"GET /charges", "POST /charges", "DELETE /charges/{id}",
	}
	for _, request := range requests {
		method, path, _ := strings.Cut(request, " ")
		unread := strings.Replace(path, "{id}", "12", 1)
		body := ""
		if strings.HasSuffix(path, "/charges") {
			body = "{}"
		}

		other := filed()
		other.load.TrackingNumber = "ET-20261229-BBBBBBBBBB"
		asked := call(t, New(Deps{Bookings: filed(), Papers: other}), method, other.path(unread), body, nil)
		if asked.Code != http.StatusNotFound || !strings.Contains(asked.Body.String(), "Shipment not found.") {
			t.Errorf("%s of another's: %d %s", request, asked.Code, asked.Body)
		}
		if path != unread {
			missing := map[bool]string{true: "Document not found.", false: "Charge not found."}[strings.HasPrefix(path, "/documents")]
			if w := filed().call(t, method, unread, body); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), missing) {
				t.Errorf("%s of no ID: %d %s", request, w.Code, w.Body)
			}
		}
		d := filed()
		d.fails = errors.New("the database is down")
		if w := d.call(t, method, strings.Replace(path, "{id}", d.document.ID.String(), 1), body); w.Code != 500 || strings.Contains(w.Body.String(), "database") {
			t.Errorf("%s, when it fails: %d %s", request, w.Code, w.Body)
		}
	}
}
