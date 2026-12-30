package http

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/data/app"
	"github.com/kiflet/backend/internal/modules/data/store"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/pkg/storage"
)

var (
	addis   = time.FixedZone("Africa/Addis_Ababa", 3*60*60)
	now     = time.Date(2026, 12, 30, 22, 30, 0, 0, time.UTC)
	errDown = errors.New("the connection was lost")
	almaz   = identity.Actor{TenantID: uuid.New(), UserID: uuid.New(), Name: "Almaz", Role: "admin"}
	company = uuid.New()
)

// played plays the use cases.
type played struct {
	all   app.Export
	files map[string]string
	fails error

	by      identity.Actor
	deleted uuid.UUID
	typed   string
}

func (p *played) Export(_ context.Context, by identity.Actor) (app.Export, error) {
	p.by = by
	return p.all, p.fails
}

func (p *played) Open(_ context.Context, key string) (io.ReadCloser, error) {
	file, ok := p.files[key]
	switch {
	case !ok:
		return nil, storage.ErrFileNotFound
	case file == "":
		return io.NopCloser(broken{}), nil
	}
	return io.NopCloser(strings.NewReader(file)), nil
}

// broken is a file that can't be read to its end.
type broken struct{}

func (broken) Read([]byte) (int, error) { return 0, errDown }

func (p *played) Delete(_ context.Context, by identity.Actor, id uuid.UUID, typed string) error {
	p.by, p.deleted, p.typed = by, id, typed
	return p.fails
}

func (p *played) handler() *Handler {
	return New(Deps{
		Exports: p, Companies: p, Product: "Kiflet", Zone: addis, KeptDays: 365, Log: slog.New(slog.DiscardHandler),
	})
}

func (p *played) operations() http.Handler {
	h := struct {
		apihttp.NotMoved
		*Handler
	}{Handler: p.handler()}
	ops := apihttp.Operations(h, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := http.NewServeMux()
	r.HandleFunc("POST /export", ops.ExportData)
	r.HandleFunc("POST /companies/{id}/delete", ops.DeleteCompany)
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.ServeHTTP(w, req.WithContext(identity.WithActor(req.Context(), almaz)))
	})
}

func (p *played) call(t *testing.T, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	p.operations().ServeHTTP(w, r)
	return w
}

// newPlayed has a load delivered twice, the second time with the receiver's name a formula.
func newPlayed() *played {
	day := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	return &played{
		files: map[string]string{
			"a/signature.png": "PNG", "a/one.jpg": "JPG 1", "a/two.jpg": "JPG 2", "a/x.pdf": "PDF 1", "a/y.pdf": "PDF 2",
		},
		all: app.Export{
			Company: "Abay & Sons Freight", At: now,
			Shipments: []store.ExportShipmentsRow{{
				TrackingNumber: "KF-1", Status: "delivered", Priority: "normal", CreatedAt: now, ActualDelivery: &now,
				OriginCity: "Addis Ababa", DestinationCity: "Adama", CustomerName: "=Abyssinia", CargoPieces: new(int32(3)),
				CargoUnit: new("sacks"), CargoWeightKg: 1250.5,
			}},
			Events: []store.ExportEventsRow{{
				TrackingNumber: "KF-1", OccurredAt: now, EventType: "status_changed", FromStatus: "pending",
				ToStatus: "in_transit", ActorName: "Abebe", Source: "app", Latitude: new(9.0123456), Longitude: new(38.7),
			}},
			Deliveries: []store.ExportDeliveriesRow{
				{
					TrackingNumber: "KF-1", Status: "rejected", RecordedAt: now, RecipientName: "Sara",
					SignatureKey: "a/signature.png", PhotoKeys: []string{"a/one.jpg"},
				},
				{
					TrackingNumber: "KF-1", Status: "accepted", RecordedAt: now, SyncedAt: &now, RecipientName: "=Sara",
					Latitude: 8.54, Longitude: 39.27, LocationVerified: new(false), MismatchMeters: 420,
					PhotoKeys: []string{"a/lost.jpg", "a/two.jpg"},
				},
			},
			People: []store.ExportPeopleRow{{
				FullName: "Abebe", Role: "driver", Phone: "+251911000001", IsActive: true, CreatedAt: now, LicenceExpiresOn: &day,
			}},
			Vehicles: []store.ExportVehiclesRow{{PlateNumber: "3-A1", CapacityKg: 5000, CreatedAt: now, InspectionDueOn: &day}},
			Documents: []store.ExportDocumentsRow{
				{TrackingNumber: "KF-1", Kind: "waybill", Name: "Way bill.pdf", StorageKey: "a/x.pdf", SizeBytes: 5, CreatedAt: now},
				{TrackingNumber: "KF-1", Kind: "waybill", Name: "ደረሰኝ.pdf", StorageKey: "a/y.pdf", SizeBytes: 5, CreatedAt: now},
			},
			Charges: []store.ExportChargesRow{{TrackingNumber: "KF-1", Description: "Transport", AmountSantim: 1250000, CreatedAt: now}},
		},
	}
}

func TestExportData(t *testing.T) {
	p := newPlayed()
	w := p.call(t, "/export", "")
	if w.Code != http.StatusOK || p.by != almaz {
		t.Fatalf("%d %s, for %+v", w.Code, w.Body, p.by)
	}
	for name, want := range map[string]string{
		"Content-Type": "application/zip", "Cache-Control": "no-store",
		// It is the last day of the year where the company is.
		"Content-Disposition": `attachment; filename="abay-sons-freight-data-2026-12-31.zip"`,
	} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("%s is %q, want %q", name, got, want)
		}
	}
	z, err := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	files := map[string]string{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		names, files[f.Name] = append(names, f.Name), string(b)
	}
	// The second delivery's first photo is lost, and only left out.
	if want := []string{
		"README.txt", "shipments.csv", "events.csv", "deliveries.csv", "people.csv", "vehicles.csv", "documents.csv",
		"charges.csv", "deliveries/KF-1/signature.png", "deliveries/KF-1/photo-1.jpg", "deliveries/KF-1/2-photo-2.jpg",
		"documents/KF-1/1-Way-bill.pdf", "documents/KF-1/2-company.pdf",
	}; !slices.Equal(names, want) {
		t.Errorf("the files:\n%v, want\n%v", names, want)
	}
	if files["deliveries/KF-1/2-photo-2.jpg"] != "JPG 2" || files["documents/KF-1/2-company.pdf"] != "PDF 2" {
		t.Error("a file holds another's bytes")
	}
	for _, want := range []string{
		"Abay & Sons Freight: everything Kiflet holds\nDownloaded 31 December 2026 at 01:30 by Almaz.\n",
		"proofs of delivery (2)", "Times are in Africa/Addis_Ababa.", "more than 365 days ago",
	} {
		if !strings.Contains(files["README.txt"], want) {
			t.Errorf("the README doesn't say %q:\n%s", want, files["README.txt"])
		}
	}
	checkRows(t, files)
}

// checkRows looks at the spreadsheets' rows after their headings.
func checkRows(t *testing.T, files map[string]string) {
	t.Helper()
	const at = "2026-12-31 01:30"
	for name, want := range map[string][][]string{
		"shipments.csv": {{
			"KF-1", "Delivered", "", "normal", at, "", "", "", at, "Addis Ababa", "", "Adama", "", "'=Abyssinia", "", "", "",
			"", "3 sacks", "1250.5", "", "", "", "", "", "", "",
		}},
		"events.csv": {{
			"KF-1", at, "status changed", "Pending", "In transit", "", "", "Abebe", "app", "9.012346", "38.700000",
		}},
		"deliveries.csv": {
			{
				"KF-1", "rejected", at, "", "Sara", "", "", "", "", "", "", "", "",
				"deliveries/KF-1/signature.png deliveries/KF-1/photo-1.jpg",
			},
			{
				"KF-1", "accepted", at, at, "'=Sara", "", "", "8.540000", "39.270000", "no", "420", "", "",
				"deliveries/KF-1/2-photo-1.jpg deliveries/KF-1/2-photo-2.jpg",
			},
		},
		"people.csv":   {{"Abebe", "Driver", "+251911000001", "", "yes", "", "2027-03-01", at, "", ""}},
		"vehicles.csv": {{"3-A1", "", "5000", "no", "", "2027-03-01", at}},
		"documents.csv": {
			{"KF-1", "Waybill", "Way bill.pdf", "5", "", at, "documents/KF-1/1-Way-bill.pdf"},
			{"KF-1", "Waybill", "ደረሰኝ.pdf", "5", "", at, "documents/KF-1/2-company.pdf"},
		},
		"charges.csv": {{"KF-1", "Transport", "12500.00", at}},
	} {
		rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(files[name], "\ufeff"))).ReadAll()
		if err != nil || len(rows) == 0 {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if !reflect.DeepEqual(rows[1:], want) {
			t.Errorf("%s:\n%q, want\n%q", name, rows[1:], want)
		}
	}
}

func TestExportDataRefused(t *testing.T) {
	p := newPlayed()
	p.fails = identity.ErrNotAllowed
	if w := p.call(t, "/export", ""); w.Code != http.StatusForbidden || w.Header().Get("Content-Disposition") != "" {
		t.Errorf("%d %v", w.Code, w.Header())
	}
}

// TestExportDataCutOff: a download that fails once it has begun is cut off, so that a browser
// doesn't keep a part of it as if it were all.
func TestExportDataCutOff(t *testing.T) {
	p := newPlayed()
	p.files["a/one.jpg"] = ""
	defer func() {
		if got := recover(); got != http.ErrAbortHandler { //nolint:errorlint // what a server compares it with
			t.Errorf("stopped with %v", got)
		}
	}()
	w := p.call(t, "/export", "")
	t.Errorf("answered %d", w.Code)
}

// full is a connection that takes so many bytes, and then no more.
type full struct{ room int }

func (f *full) Write(b []byte) (int, error) {
	if f.room -= len(b); f.room < 0 {
		return 0, errDown
	}
	return len(b), nil
}

// TestWriteToALostConnection: wherever it is cut, it says so.
func TestWriteToALostConnection(t *testing.T) {
	p := newPlayed()
	c := contentsOf(p.all, addis)
	var whole bytes.Buffer
	if err := p.handler().write(t.Context(), &whole, c); err != nil {
		t.Fatal(err)
	}
	for room := 0; room < whole.Len(); room += 50 {
		if err := p.handler().write(t.Context(), &full{room: room}, c); !errors.Is(err, errDown) {
			t.Errorf("with room for %d of %d bytes: %v", room, whole.Len(), err)
		}
	}
}

func TestDeleteCompany(t *testing.T) {
	p := newPlayed()
	path := "/companies/" + company.String() + "/delete"
	if w := p.call(t, path, `{"confirm":"Abay Freight"}`); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if p.by != almaz || p.deleted != company || p.typed != "Abay Freight" {
		t.Errorf("deleted %v for %+v, who typed %q", p.deleted, p.by, p.typed)
	}
	p.fails = apperror.Invalid("confirm", "Type the company's name.")
	if w := p.call(t, path, `{"confirm":""}`); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), `"confirm"`) {
		t.Errorf("refused: %d %s", w.Code, w.Body)
	}
}

func TestSlug(t *testing.T) {
	for in, want := range map[string]string{
		"abay freight": "abay-freight", "--a & b!": "a-b", "3-B21456 AA": "3-B21456-AA", "አባይ": "company", "": "company",
	} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
}
