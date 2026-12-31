package payments

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
)

// maxMessage is the most of a provider's message that is read.
const maxMessage = 64 << 10

// compactTime is how both providers write a time.
const compactTime = "20060102150405"

// readJSON reads a provider's message.
func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxMessage)).Decode(v); err != nil {
		return fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	return nil
}

// writeJSON answers one.
func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v) //nolint:errcheck // the provider has gone; it sends the message again
}

// readFields reads a provider's message, JSON or a form, as text fields.
func readFields(r *http.Request) (map[string]string, error) {
	out := map[string]string{}
	kind, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")) //nolint:errcheck // what isn't a form is JSON
	if kind == "application/x-www-form-urlencoded" {
		if err := r.ParseForm(); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrMalformed, err)
		}
		for k := range r.PostForm {
			out[k] = r.PostForm.Get(k)
		}
		return out, nil
	}
	var m map[string]text
	if err := readJSON(r, &m); err != nil {
		return nil, err
	}
	for k, v := range m {
		out[k] = string(v)
	}
	return out, nil
}

// text reads a JSON string, or a number, as text: telebirr's examples
// quote their numbers, but its guide doesn't promise that they always will.
type text string

// UnmarshalJSON is json.Unmarshaler's.
func (t *text) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*t = text(s)
		return nil
	}
	if string(b) == "null" {
		*t = ""
		return nil
	}
	*t = text(b)
	return nil
}
