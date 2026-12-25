package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/kiflet/backend/internal/platform/text"
	"github.com/kiflet/backend/internal/service"
)

// renderer holds the parsed templates: one set per page, each combining the
// page with the layouts and partials. Pages under app/ use the dashboard
// layout and pages under public/ the public one.
type renderer struct {
	fsys  fs.FS
	funcs template.FuncMap
	dev   bool
	mu    sync.RWMutex
	pages map[string]*template.Template
}

func newRenderer(fsys fs.FS, funcs template.FuncMap, dev bool) (*renderer, error) {
	r := &renderer{fsys: fsys, funcs: funcs, dev: dev}
	if err := r.load(); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *renderer) load() error {
	base := template.New("").Funcs(r.funcs)
	for _, pattern := range []string{"layouts/*.html", "partials/*.html"} {
		if _, err := base.ParseFS(r.fsys, pattern); err != nil {
			return fmt.Errorf("parse %s: %w", pattern, err)
		}
	}
	pages := map[string]*template.Template{}
	for _, dir := range []string{"app", "public"} {
		files, err := fs.Glob(r.fsys, dir+"/*.html")
		if err != nil {
			return err
		}
		for _, f := range files {
			t, err := base.Clone()
			if err != nil {
				return err
			}
			if _, err := t.ParseFS(r.fsys, f); err != nil {
				return fmt.Errorf("parse %s: %w", f, err)
			}
			pages[strings.TrimSuffix(f, ".html")] = t
		}
	}
	r.mu.Lock()
	r.pages = pages
	r.mu.Unlock()
	return nil
}

func (r *renderer) render(w *bytes.Buffer, page string, v *View) error {
	if r.dev {
		if err := r.load(); err != nil {
			return err
		}
	}
	r.mu.RLock()
	t, ok := r.pages[page]
	r.mu.RUnlock()
	if !ok {
		return fmt.Errorf("no template %q", page)
	}
	layout := path.Dir(page) // "app" or "public"
	return t.ExecuteTemplate(w, layout, v)
}

// View is the data every page template receives.
type View struct {
	Title  string
	Nav    string
	Me     *service.Principal
	App    AppInfo
	Flash  *Flash
	Unread int64
	// Waiting counts support tickets waiting for an answer, for the
	// platform admin.
	Waiting int64
	// Form holds submitted values to redisplay after a validation error.
	Form   url.Values
	Errors map[string]string
	// Error is a message about the form as a whole.
	Error string
	Data  any
	Path  string
	Query url.Values
	Now   time.Time
	// Lang is the page's language. Only the pages customers see are in
	// more than English (lang.go), and they set Switch to offer the other.
	Lang   string
	Switch bool
	loc    *time.Location
	// Standing is the company's billing state, for the banner; zero for the
	// platform operator.
	Standing service.Standing
}

// AppInfo is deployment information templates use.
type AppInfo struct {
	Name       string
	Version    string
	TileURL    string
	TileCredit string
	// SatelliteURL is empty when the maps offer no satellite view.
	SatelliteURL    string
	SatelliteCredit string
	MockSMS         bool
	MockMail        bool
	MockPay         bool
	SMSNumber       string
	PublicURL       string
	SupportEmail    string
	SupportPhone    string
	SupportTelegram string
	SupportHours    string
	BankDetails     string
}

// Flash is a one-time message shown after a redirect.
type Flash struct {
	Kind    string `json:"k"`
	Message string `json:"m"`
}

const flashCookie = "flash"

func (s *Server) setFlash(w http.ResponseWriter, kind, msg string) {
	b, _ := json.Marshal(Flash{Kind: kind, Message: msg})
	http.SetCookie(w, &http.Cookie{
		Name: flashCookie, Value: base64.RawURLEncoding.EncodeToString(b), Path: "/",
		HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode, MaxAge: 60,
	})
}

func (s *Server) takeFlash(w http.ResponseWriter, r *http.Request) *Flash {
	c, err := r.Cookie(flashCookie)
	if err != nil {
		return nil
	}
	http.SetCookie(w, &http.Cookie{Name: flashCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cfg.SecureCookies(), SameSite: http.SameSiteLaxMode})
	b, err := base64.RawURLEncoding.DecodeString(c.Value)
	if err != nil {
		return nil
	}
	var f Flash
	if json.Unmarshal(b, &f) != nil || f.Message == "" {
		return nil
	}
	return &f
}

// satelliteURL is the satellite imagery the maps offer, or "" for none.
func (s *Server) satelliteURL() string {
	if strings.EqualFold(s.cfg.MapSatelliteURL, "off") {
		return ""
	}
	return s.cfg.MapSatelliteURL
}

// view starts a View for the request.
func (s *Server) view(w http.ResponseWriter, r *http.Request, title, nav string, data any) *View {
	v := &View{
		Title: title, Nav: nav, Me: principal(r), Data: data, Path: r.URL.Path, Query: r.URL.Query(),
		Now:  time.Now(),
		Lang: text.English, loc: s.cfg.Timezone,
		Form: url.Values{}, Errors: map[string]string{},
		App: AppInfo{
			Name: s.cfg.AppName, Version: s.version, TileURL: s.cfg.MapTileURL, TileCredit: s.cfg.MapTileAttribution,
			SatelliteURL: s.satelliteURL(), SatelliteCredit: s.cfg.MapSatelliteAttribution,
			MockSMS: s.mockSMS, MockMail: s.mockMail, MockPay: s.mockPay, SMSNumber: s.cfg.SMSNumber, PublicURL: s.cfg.PublicURL,
			SupportEmail: s.cfg.SupportEmail, BankDetails: s.cfg.BankDetails,
			SupportPhone: s.cfg.SupportPhone, SupportTelegram: s.cfg.SupportTelegram, SupportHours: s.cfg.SupportHours,
		},
		Flash: s.takeFlash(w, r),
	}
	if v.Me != nil {
		if n, err := s.svc.Alerts.Unread(r.Context(), v.Me); err == nil {
			v.Unread = n
		}
		if !v.Me.IsPlatformAdmin() {
			v.Standing = service.StandingOf(v.Me, v.Now)
		} else if n, err := s.svc.Support.Waiting(r.Context()); err == nil {
			v.Waiting = n
		}
	}
	return v
}

// render writes a page. Rendering into a buffer first means a template error
// produces a clean error page rather than half a page.
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, v *View) {
	var buf bytes.Buffer
	if err := s.views.render(&buf, page, v); err != nil {
		s.log.Error().Err(err).Str("page", page).Msg("render")
		http.Error(w, "Something went wrong on our side.", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// formError redisplays a form with a validation failure, or returns false if
// err is not one.
func (s *Server) formError(w http.ResponseWriter, r *http.Request, page string, v *View, err error) bool {
	de, ok := service.AsError(err)
	if !ok {
		return false
	}
	_ = r.ParseForm()
	v.Form = r.PostForm
	msg := message(v.Lang, de)
	if de.Field != "" {
		v.Errors[de.Field] = msg
	}
	v.Error = msg
	s.render(w, r, de.Kind.HTTPStatus(), page, v)
	return true
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, status int, title, detail string) {
	layout := "public/error"
	if principal(r) != nil && strings.HasPrefix(r.URL.Path, "/app") {
		layout = "app/error"
	}
	v := s.view(w, r, title, "", map[string]any{"Status": status, "Title": title, "Detail": detail})
	if customerPage(r) {
		v.Lang, v.Switch = s.lang(w, r, ""), true
	}
	s.render(w, r, status, layout, v)
}

// errorLang is the language an error page for this request is in.
func (s *Server) errorLang(r *http.Request) string {
	if !customerPage(r) {
		return text.English
	}
	if l := chosenLang(r); l != "" {
		return l
	}
	if l := text.Accept(r.Header.Get("Accept-Language")); l != "" {
		return l
	}
	return text.English
}

// fail reports an error from a page handler: a domain error is shown to the
// user; anything else is logged and shown as a generic failure. What an
// operation of the API shares with a page answers as the API does.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		s.apiError(w, r, err)
		return
	}
	lang := s.errorLang(r)
	if de, ok := service.AsError(err); ok {
		title := text.T(lang, "error.failed")
		if de.Kind == service.KindNotFound {
			title = text.T(lang, "error.not_found")
		}
		s.renderError(w, r, de.Kind.HTTPStatus(), title, message(lang, de))
		return
	}
	if errors.Is(err, errBadID) {
		s.notFound(w, r)
		return
	}
	s.log.Error().Err(err).Str("path", logPath(r)).Msg("request failed")
	detail := text.T(lang, "error.internal_detail")
	if p := principal(r); p != nil && !p.IsPlatformAdmin() && strings.HasPrefix(r.URL.Path, "/app") {
		detail += " If it keeps happening, tell us on the Help page."
	}
	s.renderError(w, r, http.StatusInternalServerError, text.T(lang, "error.internal"), detail)
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeJSONError(w, r, http.StatusNotFound, "not_found", "Not found.")
		return
	}
	lang := s.errorLang(r)
	s.renderError(w, r, http.StatusNotFound, text.T(lang, "error.page_missing"), text.T(lang, "error.page_missing_detail"))
}

// back redirects after a POST with a flash message: to the form's "back"
// value if it is a local path, else to fallback.
func (s *Server) back(w http.ResponseWriter, r *http.Request, fallback, kind, msg string) {
	if msg != "" {
		s.setFlash(w, kind, msg)
	}
	to := fallback
	if b := r.PostFormValue("back"); localPath(b) {
		to = b
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

// actionResult finishes a POST from a detail page: success flashes msg,
// a domain error flashes its message, anything else fails the request.
func (s *Server) actionResult(w http.ResponseWriter, r *http.Request, fallback string, err error, msg string) {
	if err == nil {
		s.back(w, r, fallback, "success", msg)
		return
	}
	if de, ok := service.AsError(err); ok {
		s.back(w, r, fallback, "error", de.Message)
		return
	}
	s.fail(w, r, err)
}

func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, "/\\")
}

// JSON API helpers.

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// apiFailure is the API's error (docs/architecture.md, section 11,
// "Conventions"): a code in lowercase snake case, the message, every
// invalid field with its message, and the request's ID, as in its
// X-Request-Id, to quote when asking for help.
type apiFailure struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	Fields    map[string]string `json:"fields,omitempty"`
	RequestID string            `json:"request_id,omitempty"`
}

func writeJSONError(w http.ResponseWriter, r *http.Request, status int, code, msg string) {
	writeJSON(w, status, map[string]apiFailure{"error": {Code: code, Message: msg, RequestID: chimw.GetReqID(r.Context())}})
}

func (s *Server) apiError(w http.ResponseWriter, r *http.Request, err error) {
	s.apiErrorIn(w, r, text.English, err)
}

// apiErrorIn is apiError in the reader's language, for the errors that have
// words in it.
func (s *Server) apiErrorIn(w http.ResponseWriter, r *http.Request, lang string, err error) {
	if de, ok := service.AsError(err); ok {
		msg, fields := message(lang, de), de.FieldMessages()
		if msg != de.Message && de.Field != "" {
			fields = map[string]string{de.Field: msg}
		}
		writeJSON(w, de.Kind.HTTPStatus(), map[string]apiFailure{"error": {
			Code: de.APICode(), Message: msg, Fields: fields, RequestID: chimw.GetReqID(r.Context()),
		}})
		return
	}
	s.log.Error().Err(err).Str("path", logPath(r)).Msg("api request failed")
	msg := "Something went wrong on our side. Please try again."
	if lang != text.English {
		msg = text.T(lang, "error.internal_detail")
	}
	writeJSONError(w, r, http.StatusInternalServerError, "internal", msg)
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		if tooLarge(err) {
			return errTooLarge
		}
		return &service.Error{Kind: service.KindInvalid, Message: "The request body is not valid JSON."}
	}
	return nil
}

// errTooLarge is a body past the limit: 413, so the driver app halves its
// batches (docs/architecture.md, section 11, "The driver sync").
var errTooLarge = &service.Error{Kind: service.KindTooLarge, Message: "The request is larger than the server takes. Send less at a time."}

func tooLarge(err error) bool {
	var e *http.MaxBytesError
	return errors.As(err, &e)
}
