package http

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	apihttp "github.com/kiflet/backend/internal/http"
	"github.com/kiflet/backend/internal/modules/notify"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// SMS providers differ in what they call each thing, so the common names are
// all read. A name is in lower case here, whatever its case in the call.

// idOf is the provider's name for a text, by which one sent again is known.
func idOf(said fields) string { return said.first("message_id", "messageid", "messagesid", "id") }

// Received takes a text sent to Kiflet's number. Any answer to it goes out as
// a text of its own.
func (c *Callbacks) Received(w http.ResponseWriter, r *http.Request) {
	said, ok := c.read(w, r)
	if !ok {
		return
	}
	in := notify.ReceivedText{
		From: said.first("from", "phone", "msisdn", "sender"), Body: said.first("body", "message", "text", "content"),
		MessageID: idOf(said),
	}
	if in.From == "" || in.Body == "" {
		c.fail(w, r, apperror.Invalid("", "from and body are required."))
		return
	}
	did, err := c.inbox.Receive(r.Context(), in)
	if err != nil {
		c.fail(w, r, err)
		return
	}
	if strings.Contains(r.Header.Get("Accept"), "xml") || r.PostForm.Get("AccountSid") != "" {
		w.Header().Set("Content-Type", "text/xml")
		//nolint:errcheck // the provider has gone: no one is left to tell
		io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?><Response></Response>`)
		return
	}
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{
		"ok": true, "outcome": did.Outcome, "detail": did.Detail, "reply": did.Reply,
	})
}

// Reported takes what became of a text: message_id, as the provider named it
// when it took the text; status; and, if it says, error and done_at in RFC
// 3339.
func (c *Callbacks) Reported(w http.ResponseWriter, r *http.Request) {
	said, ok := c.read(w, r)
	if !ok {
		return
	}
	report := notify.TextReport{
		MessageID: idOf(said),
		Status:    said.first("status", "messagestatus"),
		Detail:    said.first("error", "error_message", "reason"),
	}
	if report.MessageID == "" || report.Status == "" {
		c.fail(w, r, apperror.Invalid("", "message_id and status are required."))
		return
	}
	if at, err := time.Parse(time.RFC3339, said.first("done_at", "delivered_at", "timestamp")); err == nil {
		report.At = at
	}
	updated, err := c.reports.Report(r.Context(), report)
	if err != nil {
		c.fail(w, r, err)
		return
	}
	// A report on a text that Kiflet didn't send is taken too, or the provider
	// would keep sending it.
	apihttp.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated})
}

func (c *Callbacks) fail(w http.ResponseWriter, r *http.Request, err error) {
	c.errs.Write(w, r, text.English, err)
}

// fields are what a call says, by name.
type fields map[string]string

// first is the first of the named fields that is set.
func (f fields) first(names ...string) string {
	for _, n := range names {
		if v := f[n]; v != "" {
			return v
		}
	}
	return ""
}

// read checks that a call is the provider's and reads its fields. When it
// can't, it answers and says false.
func (c *Callbacks) read(w http.ResponseWriter, r *http.Request) (fields, bool) {
	if c.secret == "" && !c.standIn {
		http.NotFound(w, r)
		return nil, false
	}
	if c.secret != "" && !c.knows(r) {
		apihttp.WriteFailure(w, r, http.StatusUnauthorized,
			apihttp.Failure{Code: "unauthorized", Message: "Bad webhook secret."})
		return nil, false
	}
	said, err := fieldsOf(r)
	if err != nil {
		c.fail(w, r, err)
		return nil, false
	}
	return said, true
}

// knows says whether a call gives the secret, in a header or, from a provider
// that can't set one, in the address.
func (c *Callbacks) knows(r *http.Request) bool {
	given := r.Header.Get("X-Webhook-Secret")
	if given == "" {
		given = r.URL.Query().Get("secret")
	}
	return subtle.ConstantTimeCompare([]byte(given), []byte(c.secret)) == 1
}

// fieldsOf reads a call's JSON or form.
func fieldsOf(r *http.Request) (fields, error) {
	said := fields{}
	//nolint:errcheck // a type that can't be read isn't JSON
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if kind != "application/json" {
		if err := r.ParseForm(); err != nil {
			return nil, apperror.Invalid("", "Bad form body.")
		}
		for name := range r.PostForm {
			said[strings.ToLower(name)] = r.PostForm.Get(name)
		}
		return said, nil
	}
	var body map[string]any
	d := json.NewDecoder(r.Body)
	d.UseNumber() // a message's name may be a number too long for a float
	if err := d.Decode(&body); err != nil {
		return nil, apperror.Invalid("", "Bad JSON.")
	}
	for name, v := range body {
		switch v := v.(type) {
		case string:
			said[strings.ToLower(name)] = v
		case json.Number:
			said[strings.ToLower(name)] = v.String()
		}
	}
	return said, nil
}
