package http

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/customer/app"
	"github.com/kiflet/backend/internal/modules/customer/domain"
	"github.com/kiflet/backend/internal/modules/proof"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/text"
)

// now is not in UTC, which every time in an answer is.
var now = time.Date(2026, 12, 25, 12, 0, 0, 0, time.FixedZone("EAT", 3*60*60))

// played plays the use cases: it answers with what it is given, and remembers what it
// was asked.
type played struct {
	tracking domain.Tracking
	delivery domain.Delivery
	picture  proof.Picture
	loads    []shipments.PhoneShipment
	// fails are the errors of the use cases, by their names.
	fails map[string]error

	asked  []string
	answer *domain.Answer
}

func (p *played) use(name string, with ...string) error {
	p.asked = append(p.asked, name+" "+strings.Join(with, " "))
	return p.fails[name]
}

func (p *played) Track(_ context.Context, number, lang string) (*domain.Tracking, error) {
	return &p.tracking, p.use("Track", number, lang)
}

func (p *played) AskCode(_ context.Context, written, lang string) (string, error) {
	return "0911234567", p.use("AskCode", written, lang)
}

func (p *played) Verify(_ context.Context, written, code string) (app.Pass, error) {
	return app.Pass{Token: "a.b.c", Until: now, Lasts: 30 * time.Minute}, p.use("Verify", written, code)
}

func (p *played) Loads(_ context.Context, token string) (string, []shipments.PhoneShipment, error) {
	return "0911234567", p.loads, p.use("Loads", token)
}

func (p *played) Delivery(_ context.Context, token string) (*domain.Delivery, error) {
	name := "Delivery"
	if p.answer != nil {
		name = "Delivery, once answered"
	}
	return &p.delivery, p.use(name, token)
}

func (p *played) Answer(_ context.Context, token string, answer domain.Answer) error {
	p.answer = &answer
	return p.use("Answer", token)
}

func (p *played) Picture(_ context.Context, token string, n int) (proof.Picture, error) {
	if n != 2 {
		return proof.Picture{}, domain.ErrNoPicture
	}
	return p.picture, p.use("Picture", token)
}

// call sends a request to the operations, with the headers given, and reads the answer
// into out.
func (p *played) call(t *testing.T, method, path, body string, header map[string]string, out any) *http.Response {
	t.Helper()
	ops := apihttp.Operations(struct {
		apihttp.NotMoved
		*Handler
	}{Handler: New(Deps{Tracking: p, Lookups: p, Confirmations: p, SecureCookies: true})}, apihttp.NewErrors(slog.New(slog.DiscardHandler)))
	r := chi.NewRouter()
	r.Get("/track/{number}", ops.TrackShipment)
	r.Post("/track/phone", ops.RequestTrackingCode)
	r.Post("/track/phone/verify", ops.VerifyTrackingCode)
	r.With(ReadPass).Get("/track/mine", ops.ListMyShipments)
	r.Get("/confirm/{token}", ops.GetDeliveryConfirmation)
	r.Post("/confirm/{token}", ops.AnswerDeliveryConfirmation)
	r.Get("/confirm/{token}/media/{n}", ops.GetDeliveryConfirmationMedia)

	q := httptest.NewRequest(method, path, strings.NewReader(body))
	q.Header.Set("Content-Type", "application/json")
	for name, value := range header {
		q.Header.Set(name, value)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, q)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v in %q", method, path, err, w.Body)
		}
	}
	return w.Result()
}

func TestTrack(t *testing.T) {
	p := &played{tracking: domain.Tracking{
		TrackingNumber: "ET-1", Language: text.Amharic, Status: "in_transit", CompanyName: "Abay Freight", CompanyPhone: "0911223344",
		Origin: domain.Town{Name: "Kality"}, Destination: domain.Town{Name: "Adama", Lat: new(8.54), Lng: new(39.27)},
		ETA: &now, Late: true, Seen: &domain.Position{Near: "near Mojo", Lat: 8.6, Lng: 39.1, At: now}, KmLeft: 20,
		Steps: []domain.Step{
			{Code: "booked", Label: "Booked", Done: true, At: &now}, {Code: "on_the_way", Done: true, Current: true}, {Code: "arrived"},
		},
		Updates:       []domain.Update{{At: now, Code: "booked", Label: "Booked", Detail: "near Mojo"}},
		ConfirmByText: true,
	}}
	utc := now.UTC()
	want := api.TrackedShipment{
		TrackingNumber: "ET-1", Language: text.Amharic, Carrier: api.Carrier{Name: "Abay Freight", Phone: "0911223344"},
		Status: api.CodeLabel{Code: "in_transit", Label: text.Status(text.Amharic, "in_transit")}, Late: true,
		Origin: api.TrackedPlace{Town: "Kality"}, Destination: api.TrackedPlace{Town: "Adama", Lat: new(8.54), Lng: new(39.27)},
		ExpectedAt: &utc, ConfirmByText: true, KmLeft: new(20),
		LastSeen: &api.RoughPosition{Place: "near Mojo", Lat: 8.6, Lng: 39.1, At: utc},
		Steps: []api.TrackingStep{
			{Code: "booked", Label: "Booked", State: api.Done, At: &utc}, {Code: "on_the_way", State: api.Now}, {Code: "arrived", State: api.Next},
		},
		Updates: []api.TrackingUpdate{{At: utc, Event: api.CodeLabel{Code: "booked", Label: "Booked"}, Detail: "near Mojo"}},
	}
	var got api.TrackedShipment
	res := p.call(t, "GET", "/track/et-1?lang=am", "", nil, &got)
	if res.StatusCode != http.StatusOK || res.Header.Get("Cache-Control") != "no-store" || !reflect.DeepEqual(got, want) {
		t.Errorf("%s, %+v\nwant %+v", res.Status, got, want)
	}

	// Without what isn't known, and in the company's language when the reader chose
	// none that we have.
	p.tracking.Seen, p.tracking.KmLeft, got = nil, 0, api.TrackedShipment{}
	p.call(t, "GET", "/track/et-1?lang=fr", "", map[string]string{"Accept-Language": "am"}, &got)
	if got.LastSeen != nil || got.KmLeft != nil {
		t.Errorf("never seen: %+v, %v", got.LastSeen, got.KmLeft)
	}
	if want := []string{"Track et-1 am", "Track et-1 "}; !reflect.DeepEqual(p.asked, want) {
		t.Errorf("asked to %q", p.asked)
	}
}

func TestPhone(t *testing.T) {
	p := &played{loads: []shipments.PhoneShipment{{
		TrackingNumber: "ET-1", CompanyName: "Abay Freight", Status: "delivered", OriginCity: new("Mojo"),
		CreatedAt: now, ActualDelivery: &now,
	}}}
	var asked struct{ Phone string }
	if res := p.call(t, "POST", "/track/phone?lang=am", `{"phone": "911 23 45 67"}`, nil, &asked); res.StatusCode != http.StatusOK || asked.Phone != "0911234567" {
		t.Errorf("%s, %+v", res.Status, asked)
	}

	var passed struct {
		OK        bool      `json:"ok"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	res := p.call(t, "POST", "/track/phone/verify", `{"phone": "0911234567", "code": "123456"}`, nil, &passed)
	if res.StatusCode != http.StatusOK || !passed.OK || !passed.ExpiresAt.Equal(now) || passed.ExpiresAt.Location() != time.UTC {
		t.Errorf("%s, %+v", res.Status, passed)
	}
	if set := res.Header.Get("Set-Cookie"); set != "lookup=a.b.c; Path=/track; Max-Age=1800; HttpOnly; Secure; SameSite=Lax" {
		t.Errorf("the cookie is %q", set)
	}

	var mine api.ListMyShipments200JSONResponse
	res = p.call(t, "GET", "/track/mine", "", map[string]string{"Cookie": "lookup=a.b.c", "Accept-Language": "am-ET"}, &mine)
	utc := now.UTC()
	want := api.ListMyShipments200JSONResponse{Language: text.Amharic, Phone: mine.Phone, Shipments: []api.TrackedShipmentSummary{{
		TrackingNumber: "ET-1", Carrier: "Abay Freight", Status: api.CodeLabel{Code: "delivered", Label: text.Status(text.Amharic, "delivered")},
		Origin: "Mojo", BookedAt: utc, DeliveredAt: &utc,
	}}}
	if res.StatusCode != http.StatusOK || !reflect.DeepEqual(mine, want) || strings.Contains(mine.Phone, "0911234567") {
		t.Errorf("%s, %+v\nwant %+v", res.Status, mine, want)
	}
	p.call(t, "GET", "/track/mine", "", nil, nil)
	if want := []string{"AskCode 911 23 45 67 am", "Verify 0911234567 123456", "Loads a.b.c", "Loads "}; !reflect.DeepEqual(p.asked, want) {
		t.Errorf("asked to %q", p.asked)
	}
}

func TestConfirmation(t *testing.T) {
	p := &played{delivery: domain.Delivery{
		TrackingNumber: "ET-1", Language: text.Amharic, Status: "delivered", CompanyName: "Abay Freight", CompanyPhone: "0911223344",
		Origin: "Mojo", Destination: "Adama", Cargo: "Coffee", DeliveredAt: &now, Problem: "Two bags torn",
		Proof: &proof.Delivery{ReceivedBy: "Hana", Signed: true, Photos: []int{1, 3}},
	}}
	utc := now.UTC()
	want := api.DeliveryConfirmation{
		TrackingNumber: "ET-1", Language: text.Amharic, Carrier: api.Carrier{Name: "Abay Freight", Phone: "0911223344"},
		Status: api.CodeLabel{Code: "delivered", Label: text.Status(text.Amharic, "delivered")},
		Origin: "Mojo", Destination: "Adama", Cargo: "Coffee", DeliveredAt: &utc, Problem: "Two bags torn", ReceivedBy: "Hana",
		Media:   []api.DeliveryMedia{{N: 0, Kind: api.Signature}, {N: 1, Kind: api.Photo}, {N: 3, Kind: api.Photo}},
		Actions: []api.DeliveryConfirmationActions{"confirm", "report_problem"},
	}
	var got api.DeliveryConfirmation
	if res := p.call(t, "GET", "/confirm/a-link", "", nil, &got); res.StatusCode != http.StatusOK || !reflect.DeepEqual(got, want) {
		t.Errorf("%s, %+v\nwant %+v", res.Status, got, want)
	}
	got = api.DeliveryConfirmation{}
	if p.call(t, "GET", "/confirm/a-link?lang=en", "", nil, &got); got.Language != text.English || got.Status.Label != "Delivered" {
		t.Errorf("in English: %+v", got)
	}

	for body, want := range map[string]domain.Answer{
		`{"answer": "received"}`:                         {Received: true},
		`{"answer": "problem", "note": "Two bags torn"}`: {Note: "Two bags torn"},
	} {
		got = api.DeliveryConfirmation{}
		if res := p.call(t, "POST", "/confirm/a-link", body, nil, &got); res.StatusCode != http.StatusOK || *p.answer != want || got.Language != text.Amharic {
			t.Errorf("%s: %s, answered %+v, %+v", body, res.Status, *p.answer, got)
		}
	}

	// Without a proof, or before the delivery, there are lists all the same.
	p.delivery.Proof, p.delivery.Status = nil, "in_transit"
	var raw map[string]any
	if p.call(t, "GET", "/confirm/a-link", "", nil, &raw); !reflect.DeepEqual(raw["media"], []any{}) || !reflect.DeepEqual(raw["actions"], []any{}) {
		t.Errorf("without a proof: %v", raw)
	}
}

func TestPicture(t *testing.T) {
	p := &played{picture: proof.Picture{ContentType: "image/jpeg", Content: io.NopCloser(strings.NewReader("a photo"))}}
	res := p.call(t, "GET", "/confirm/a-link/media/2", "", nil, nil)
	if body, err := io.ReadAll(res.Body); err != nil || res.StatusCode != http.StatusOK || string(body) != "a photo" || res.Header.Get("Content-Type") != "image/jpeg" {
		t.Errorf("%s, %q, %v", res.Status, body, err)
	}
}

// What went wrong is said in the reader's language: the one chosen, or the browser's;
// and once the link is known, the one of its page.
func TestRefused(t *testing.T) {
	am := map[string]string{"Accept-Language": "am-ET,am;q=0.9"}
	number, link, note, picture := "error.number_unknown", "error.link_gone", "error.feedback_required", "error.not_found"
	for _, c := range []struct {
		method, path, body string
		header             map[string]string
		fails              string
		with               error
		status             int
		lang, says         string
	}{
		{"GET", "/track/ET-1", "", nil, "Track", domain.ErrNumberUnknown, 404, text.English, number},
		{"GET", "/track/ET-1", "", am, "Track", domain.ErrNumberUnknown, 404, text.Amharic, number},
		{"GET", "/track/ET-1?lang=en", "", am, "Track", domain.ErrNumberUnknown, 404, text.English, number},
		{"GET", "/track/ET-1?lang=am", "", nil, "Track", io.ErrUnexpectedEOF, 500, text.Amharic, "error.internal_detail"},
		{"POST", "/track/phone?lang=am", `{"phone": "12"}`, nil, "AskCode", domain.ErrPhone, 400, text.Amharic, "error.phone"},
		{"POST", "/track/phone/verify", `{"phone": "12", "code": "1"}`, am, "Verify", domain.ErrPhone, 400, text.Amharic, "error.phone"},
		{"GET", "/track/mine", "", am, "Loads", domain.ErrPassExpired, 401, text.Amharic, "error.lookup_expired"},
		{"GET", "/confirm/a-link", "", am, "Delivery", domain.ErrLinkGone, 404, text.Amharic, link},
		{"POST", "/confirm/a-link", `{"answer": "received"}`, nil, "Delivery", domain.ErrLinkGone, 404, text.English, link},
		{"POST", "/confirm/a-link", `{"answer": "problem"}`, nil, "Answer", domain.ErrNoteRequired, 400, text.Amharic, note},
		{"POST", "/confirm/a-link?lang=en", `{"answer": "problem"}`, nil, "Answer", domain.ErrNoteRequired, 400, text.English, note},
		{"POST", "/confirm/a-link", `{"answer": "received"}`, nil, "Delivery, once answered", domain.ErrLinkGone, 404, text.Amharic, link},
		{"GET", "/confirm/a-link/media/x", "", am, "", nil, 404, text.Amharic, picture},
		{"GET", "/confirm/a-link/media/2", "", nil, "Picture", domain.ErrNoPicture, 404, text.English, picture},
	} {
		p := &played{fails: map[string]error{c.fails: c.with}, delivery: domain.Delivery{Language: text.Amharic, Status: "delivered"}}
		var said struct {
			Error struct {
				Message string
				Fields  map[string]string
			}
		}
		res := p.call(t, c.method, c.path, c.body, c.header, &said)
		if want := text.T(c.lang, c.says); res.StatusCode != c.status || said.Error.Message != want {
			t.Errorf("%s %s with %v: %s, %q, want %d, %q", c.method, c.path, c.header, res.Status, said.Error.Message, c.status, want)
		}
	}

	var said struct {
		Error struct{ Fields map[string]string }
	}
	p := &played{delivery: domain.Delivery{Language: text.Amharic}}
	if res := p.call(t, "POST", "/confirm/a-link", `{"answer": "maybe"}`, nil, &said); res.StatusCode != 400 || said.Error.Fields["answer"] == "" || p.answer != nil {
		t.Errorf("an answer that isn't one: %s, %+v", res.Status, said)
	}
}
