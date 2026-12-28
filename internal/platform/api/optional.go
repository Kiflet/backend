package api

import (
	"bytes"
	"encoding/json"
)

// Optional is a field of a partial update, which tells one left out from null
// and from a value: left out, the record keeps what it has; null clears it.
type Optional[T any] struct {
	// Set is whether the field was sent, null included.
	Set bool
	// Value is what was sent, nil for null.
	Value *T
}

// UnmarshalJSON is json.Unmarshaler's. It is called for null too, and not for
// a field left out.
func (o *Optional[T]) UnmarshalJSON(b []byte) error {
	o.Set, o.Value = true, nil
	if bytes.Equal(b, []byte("null")) {
		return nil
	}
	o.Value = new(T)
	return json.Unmarshal(b, o.Value)
}

// MarshalJSON is json.Marshaler's: what was sent, or null.
func (o Optional[T]) MarshalJSON() ([]byte, error) { return json.Marshal(o.Value) }

// Apply is what a record's field holds after the change: what was sent, the
// zero value for null, and what it held if nothing was.
func (o Optional[T]) Apply(to *T) {
	switch {
	case !o.Set:
	case o.Value == nil:
		*to = *new(T)
	default:
		*to = *o.Value
	}
}
