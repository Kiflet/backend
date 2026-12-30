package http

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/proof/app"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
)

var (
	now     = time.Date(2026, 12, 30, 12, 0, 0, 0, time.FixedZone("EAT", 3*60*60))
	company = uuid.New()
	almaz   = uuid.New()
	load    = shipments.Shipment{ID: uuid.New(), TenantID: company, TrackingNumber: "ET-20261230-AAAAAAAAAA", Status: shipments.StatusDelivered, Version: 7}
)

// played plays the use cases: it answers with what it is given, and remembers what
// it was asked.
type played struct {
	picture proof.Picture
	tickets []app.Ticket
	fails   error

	asked []string
	by    identity.Actor
	pod   uuid.UUID
	files []domain.File
	sent  app.Sent
	body  string
}

func (p *played) Find(_ context.Context, tenantID uuid.UUID, ref string) (shipments.Shipment, error) {
	if tenantID != company || ref != load.TrackingNumber {
		return shipments.Shipment{}, shipments.ErrNoShipment
	}
	return load, nil
}

func (p *played) review(what string, by identity.Actor, of, id uuid.UUID) error {
	if of != load.ID {
		return errors.New("another load's")
	}
	p.asked, p.by, p.pod = append(p.asked, what), by, id
	return p.fails
}

func (p *played) Accept(_ context.Context, by identity.Actor, of, id uuid.UUID) (shipments.Shipment, error) {
	return load, p.review("accept", by, of, id)
}

func (p *played) Dismiss(_ context.Context, by identity.Actor, of, id uuid.UUID) error {
	return p.review("dismiss", by, of, id)
}

func (p *played) Picture(_ context.Context, tenantID, of, id uuid.UUID, n int) (proof.Picture, error) {
	if n != 2 {
		return proof.Picture{}, errors.New("another picture")
	}
	return p.picture, p.review("picture", identity.Actor{TenantID: tenantID}, of, id)
}

func (p *played) Prepare(_ context.Context, by identity.Actor, files []domain.File) ([]app.Ticket, error) {
	p.by, p.files = by, files
	return p.tickets, p.fails
}

func (p *played) Receive(_ context.Context, sent app.Sent) error {
	body, err := io.ReadAll(sent.Body)
	p.sent, p.body = sent, string(body)
	return errors.Join(err, p.fails)
}

// call sends the operations a request, as Almaz of the company's office, and reads
// the answer into out.
func (p *played) call(t *testing.T, method, path, body string, out any) *http.Response {
	t.Helper()
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(Deps{Loads: p, Proofs: p, Uploads: p, Site: "https://kiflet.example"})}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Post("/shipments/{ref}/pods/{pod}/accept", ops.AcceptHeldDelivery)
	r.Post("/shipments/{ref}/pods/{pod}/dismiss", ops.DismissHeldDelivery)
	r.Get("/shipments/{ref}/pods/{pod}/media/{n}", ops.GetDeliveryPicture)
	r.Post("/driver/uploads", ops.DriverPrepareUploads)
	r.Put("/driver/uploads/{id}", ops.DriverUploadFile)

	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.Header.Set("Content-Type", "application/json")
	if method == http.MethodPut {
		q.Header.Set("Content-Type", "image/jpeg")
	}
	q = q.WithContext(identity.WithActor(q.Context(), identity.Actor{TenantID: company, UserID: almaz, Name: "Almaz"}))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v in %q", method, path, err, w.Body)
		}
	}
	return w.Result()
}

// refused is what an answer says is wrong, after its status.
type refused struct {
	Error struct{ Code, Message string }
}

func podPath(rest string) string {
	return "/shipments/" + load.TrackingNumber + "/pods/" + rest
}

func TestReview(t *testing.T) {
	p, id := &played{}, uuid.New()
	var sh api.Shipment
	res := p.call(t, "POST", podPath(id.String()+"/accept"), "", &sh)
	if res.StatusCode != http.StatusOK || res.Header.Get("ETag") != `"7"` || res.Header.Get("Cache-Control") != "no-store" ||
		sh.Id != load.ID || sh.Status.Code != "delivered" || !strings.HasPrefix(sh.TrackingUrl, "https://kiflet.example/") {
		t.Errorf("accepted: %s, %v, %+v", res.Status, res.Header, sh)
	}
	var ok api.OK
	if res := p.call(t, "POST", podPath(id.String()+"/dismiss"), "", &ok); res.StatusCode != http.StatusOK || !ok.Ok {
		t.Errorf("dismissed: %s, %+v", res.Status, ok)
	}
	if !slices.Equal(p.asked, []string{"accept", "dismiss"}) || p.pod != id || p.by.UserID != almaz {
		t.Errorf("asked to %v %v, by %+v", p.asked, p.pod, p.by)
	}
}

func TestPicture(t *testing.T) {
	p := &played{picture: proof.Picture{ContentType: "image/jpeg", Content: io.NopCloser(strings.NewReader("a photo"))}}
	res := p.call(t, "GET", podPath(uuid.NewString()+"/media/2"), "", nil)
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != http.StatusOK || string(body) != "a photo" || res.Header.Get("Content-Type") != "image/jpeg" ||
		res.Header.Get("Cache-Control") != "private, max-age=86400" || !strings.HasSuffix(res.Header.Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("%s, %v, %q, %v", res.Status, res.Header, body, err)
	}

	// Cut off half-way, so that the browser doesn't keep half of it.
	p.picture.Content = io.NopCloser(io.MultiReader(strings.NewReader("a ph"), iotest.ErrReader(io.ErrUnexpectedEOF)))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint // what was panicked with, as net/http compares it
			t.Errorf("it went on as if it had all of it: %v", v)
		}
	}()
	p.call(t, "GET", podPath(uuid.NewString()+"/media/2"), "", nil)
}

// What isn't there is not found, the load first, and then whatever comes of it.
func TestNotFound(t *testing.T) {
	id := uuid.NewString()
	for _, c := range []struct{ method, path, want string }{
		{"POST", "/shipments/ET-1/pods/wrong/accept", shipments.ErrNoShipment.Error()},
		{"POST", "/shipments/ET-1/pods/" + id + "/dismiss", shipments.ErrNoShipment.Error()},
		{"GET", "/shipments/ET-1/pods/" + id + "/media/wrong", shipments.ErrNoShipment.Error()},
		{"POST", podPath("wrong/accept"), "Delivery record not found."},
		{"POST", podPath("wrong/dismiss"), "Delivery record not found."},
		{"GET", podPath("wrong/media/wrong"), "Delivery record not found."},
		{"GET", podPath(id + "/media/wrong"), "File not found."},
		{"PUT", "/driver/uploads/wrong?token=a", "No such upload."},
	} {
		p, said := &played{}, refused{}
		if res := p.call(t, c.method, c.path, "", &said); res.StatusCode != http.StatusNotFound || said.Error.Message != c.want || p.asked != nil {
			t.Errorf("%s %s: %s, %+v, want %q", c.method, c.path, res.Status, said, c.want)
		}
	}
}

func TestRefused(t *testing.T) {
	id := uuid.NewString()
	for path, method := range map[string]string{
		podPath(id + "/accept"): "POST", podPath(id + "/dismiss"): "POST", podPath(id + "/media/2"): "GET",
		"/driver/uploads": "POST", "/driver/uploads/" + id: "PUT",
	} {
		p, said := &played{fails: apperror.Conflict("Not now.")}, refused{}
		if res := p.call(t, method, path, `{"files": []}`, &said); res.StatusCode != http.StatusConflict || said.Error.Message != "Not now." {
			t.Errorf("%s: %s, %+v", path, res.Status, said)
		}
	}
}

func TestPrepareUploads(t *testing.T) {
	ticket := app.Ticket{
		ID: uuid.New(), Key: "a/b.jpg", Kind: "photo", URL: "https://files.example/a/b.jpg",
		Headers: map[string]string{"Content-Type": "image/jpeg"}, ExpiresAt: now, Stored: true,
	}
	p := &played{tickets: []app.Ticket{ticket}}
	var out api.UploadTickets
	res := p.call(t, "POST", "/driver/uploads", `{"files": [{"kind": "photo", "size": 7, "md5": "ab"}]}`, &out)
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" || len(out.Uploads) != 1 {
		t.Fatalf("%s, %v, %+v", res.Status, res.Header, out)
	}
	if got := out.Uploads[0]; got.Id != ticket.ID || got.Key != ticket.Key || got.Kind != "photo" || got.Method != "PUT" || got.Url != ticket.URL ||
		got.Headers["Content-Type"] != "image/jpeg" || got.ExpiresAt != now.UTC() || !got.Stored {
		t.Errorf("answered %+v", got)
	}
	if !slices.Equal(p.files, []domain.File{{Kind: "photo", Size: 7, MD5: "ab"}}) || p.by.UserID != almaz {
		t.Errorf("asked for %+v by %+v", p.files, p.by)
	}
}

func TestUploadFile(t *testing.T) {
	p, id := &played{}, uuid.New()
	res := p.call(t, "PUT", "/driver/uploads/"+id.String()+"?token=a.b.c", "a photo", nil)
	if _, said := res.Header["Cache-Control"]; said || res.StatusCode != http.StatusNoContent || p.sent.ID != id || p.sent.Token != "a.b.c" || p.sent.ContentType != "image/jpeg" || p.body != "a photo" {
		t.Errorf("%s, sent %+v, %q", res.Status, p.sent, p.body)
	}
	// Without its token, it is refused as with a wrong one, by the use case.
	if res := p.call(t, "PUT", "/driver/uploads/"+id.String(), "a photo", nil); res.StatusCode != http.StatusNoContent || p.sent.Token != "" {
		t.Errorf("without a token: %s, sent %+v", res.Status, p.sent)
	}
}
