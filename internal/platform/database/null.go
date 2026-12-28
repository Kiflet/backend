package database

// OrNull is v for a column that may be missing: nil, which is stored as
// NULL, when v is the zero value (no ID, no time).
func OrNull[T comparable](v T) *T {
	var zero T
	if t, ok := any(v).(interface{ IsZero() bool }); v == zero || ok && t.IsZero() {
		return nil
	}
	return &v
}

// OrZero is the value of a column that may be missing: the zero value when
// it is.
func OrZero[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
