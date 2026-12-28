//go:build integration

package integration

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/kiflet/backend/internal/platform/api"
)

// How a test calls the API as a person's browser does: with its cookies.
// Every answer is checked against the specification by newEnv (contract).

type browser struct {
	e *env
	c *http.Client
	// email and phone are the signed-up admin's, for a company's browser.
	email, phone string
}

func (e *env) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{e: e, c: &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// fields is a request's JSON body.
type fields = map[string]any

// csvFile is a request's body sent as it is, as text/csv.
type csvFile string

// api calls the API as the browser: with its cookies, keeping those it is
// given.
func (b *browser) api(method, path string, headers map[string]string, body, out any) (int, http.Header) {
	b.e.t.Helper()
	var r io.Reader
	kind := "application/json"
	switch f := body.(type) {
	case nil:
	case csvFile:
		kind, r = "text/csv", strings.NewReader(string(f))
	case []byte:
		kind, r = http.DetectContentType(f), bytes.NewReader(f)
	default:
		buf, _ := json.Marshal(body)
		r = bytes.NewReader(buf)
	}
	req, _ := http.NewRequest(method, b.e.srv.URL+path, r)
	req.Header.Set("Content-Type", kind)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	raw, _ := io.ReadAll(res.Body)
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			b.e.t.Fatalf("%s %s: decode %q: %v", method, path, raw, err)
		}
	}
	return res.StatusCode, res.Header
}

// call is a call that must be answered with status.
func (b *browser) call(status int, method, path string, body, out any) {
	b.e.t.Helper()
	if got, _ := b.api(method, path, nil, body, out); got != status {
		b.e.t.Fatalf("%s %s: status %d, want %d", method, path, got, status)
	}
}

// callFrom is call as Kiflet/web's server makes it for one of its pages,
// passing on the cookies the browser keeps for that page alone.
func (b *browser) callFrom(page string, status int, method, path string, body, out any) {
	b.e.t.Helper()
	u, err := url.Parse(b.e.srv.URL + page)
	if err != nil {
		b.e.t.Fatal(err)
	}
	var cookies []string
	for _, c := range b.c.Jar.Cookies(u) {
		cookies = append(cookies, c.Name+"="+c.Value)
	}
	if got, _ := b.api(method, path, map[string]string{"Cookie": strings.Join(cookies, "; ")}, body, out); got != status {
		b.e.t.Fatalf("%s %s: status %d, want %d", method, path, got, status)
	}
}

// read is what a GET that must succeed answers.
func read[T any](b *browser, path string) T {
	b.e.t.Helper()
	var out T
	b.call(http.StatusOK, "GET", path, nil, &out)
	return out
}

// me is GET /me, which must answer.
func (b *browser) me() api.Me {
	b.e.t.Helper()
	var me api.Me
	if status, _ := b.api("GET", "/api/v1/me", nil, nil, &me); status != http.StatusOK {
		b.e.t.Fatalf("GET /me: status %d", status)
	}
	return me
}

// apiFault is the API's error answer.
type apiFault struct {
	Error struct {
		Code      string            `json:"code"`
		Message   string            `json:"message"`
		Fields    map[string]string `json:"fields"`
		RequestID string            `json:"request_id"`
	} `json:"error"`
}

// field is the one invalid field the error names, or "" when it names
// none or several.
func (f apiFault) field() string {
	if len(f.Error.Fields) != 1 {
		return ""
	}
	for k := range f.Error.Fields {
		return k
	}
	return ""
}

// refused checks that a call is refused with this status and code.
func (b *browser) refused(what string, status int, code, method, path string, headers map[string]string, body any) apiFault {
	b.e.t.Helper()
	var fault apiFault
	if got, _ := b.api(method, path, headers, body, &fault); got != status || fault.Error.Code != code {
		b.e.t.Errorf("%s: status %d %+v, want %d %s", what, got, fault.Error, status, code)
	}
	return fault
}

// invalid checks that a call is refused because of this field, and returns
// what it says about it.
func (b *browser) invalid(what, field, method, path string, body any) string {
	b.e.t.Helper()
	f := b.refused(what, http.StatusBadRequest, "validation_error", method, path, nil, body)
	if f.Error.Fields[field] == "" {
		b.e.t.Errorf("%s: %s isn't named: %q %v", what, field, f.Error.Message, f.Error.Fields)
	}
	return f.Error.Fields[field]
}

// fetch GETs a path and returns the response with its body read.
func (b *browser) fetch(path string) (*http.Response, []byte) {
	b.e.t.Helper()
	res, err := b.c.Get(b.e.srv.URL + path)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return res, body
}

// newKey is an Idempotency-Key no other call uses.
func newKey() map[string]string {
	return map[string]string{"Idempotency-Key": "key-" + clientID()}
}

// orEmpty is what p points to, or an empty string.
func orEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// live opens a dashboard's live updates on the browser's own instance and
// returns the update types it receives, with the shipment each is about.
func (b *browser) live() <-chan string {
	b.e.t.Helper()
	raw, out := b.liveRaw(), make(chan string, 64)
	go func() {
		defer close(out)
		for msg := range raw {
			var m struct {
				Type string `json:"type"`
				Data struct {
					ID string `json:"id"`
				} `json:"data"`
			}
			if json.Unmarshal(msg, &m) == nil {
				out <- m.Type + " " + m.Data.ID
			}
		}
	}()
	return out
}

// liveRaw is live with each update as it was sent.
func (b *browser) liveRaw() <-chan []byte {
	b.e.t.Helper()
	return b.liveAt("/ws")
}

// liveAt is liveRaw on either address of the live socket.
func (b *browser) liveAt(path string) <-chan []byte {
	b.e.t.Helper()
	dialer := websocket.Dialer{Jar: b.c.Jar, HandshakeTimeout: 5 * time.Second}
	conn, res, err := dialer.Dial("ws"+strings.TrimPrefix(b.e.srv.URL, "http")+path, http.Header{"Origin": {b.e.srv.URL}})
	if err != nil {
		status := 0
		if res != nil {
			status = res.StatusCode
		}
		b.e.t.Fatalf("live updates: %v (status %d)", err, status)
	}
	b.e.t.Cleanup(func() { conn.Close() })
	out := make(chan []byte, 64)
	go func() {
		defer close(out)
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			out <- raw
		}
	}()
	return out
}

// on is the same signed-in browser, sending its requests to another
// instance of the app.
func (b *browser) on(e *env) *browser {
	return &browser{e: e, c: b.c, email: b.email, phone: b.phone}
}

// ---------------------------------------------------------------------------
// The Go pages, until the tests have left them (docs/rewrite.md, step 2)
// ---------------------------------------------------------------------------

// page is a page as it was served.
type page struct {
	Status   int
	Location string
	Body     string
}

func (b *browser) do(req *http.Request) page {
	b.e.t.Helper()
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(res.Body)
	return page{Status: res.StatusCode, Location: res.Header.Get("Location"), Body: string(body)}
}

func (b *browser) get(path string) page {
	req, _ := http.NewRequest(http.MethodGet, b.e.srv.URL+path, nil)
	return b.do(req)
}

func (b *browser) post(path string, form url.Values) page {
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return b.do(req)
}

// mustPost posts a form and fails unless the app redirects (its success
// response for every action).
func (b *browser) mustPost(path string, form url.Values) page {
	b.e.t.Helper()
	p := b.post(path, form)
	if p.Status != http.StatusSeeOther {
		b.e.t.Fatalf("POST %s: status %d, want 303\n%s", path, p.Status, errorText(p.Body))
	}
	return p
}

var flashRe = regexp.MustCompile(`(?s)class="(?:flash flash-error|field-error)"[^>]*>(.*?)<`)

// errorText pulls the error messages out of a page, for failure output.
func errorText(body string) string {
	var out []string
	for _, m := range flashRe.FindAllStringSubmatch(body, -1) {
		out = append(out, strings.TrimSpace(m[1]))
	}
	if len(out) == 0 && len(body) > 400 {
		return body[:400]
	}
	return strings.Join(out, "; ")
}

// secretRe finds a PIN or password shown once on a page.
var secretRe = regexp.MustCompile(`data-secret>([^<]+)<`)
