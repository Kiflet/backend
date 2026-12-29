package domain

import (
	"strings"
	"unicode"
)

// slugLength is how long an address may be, before the digits added to one
// that is taken.
const slugLength = 40

// Slug is a company's name as an address: lower-case ASCII letters and digits,
// with dashes between words. A name with none of them is "company".
func Slug(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		default:
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > slugLength {
		out = strings.Trim(out[:slugLength], "-")
	}
	if out == "" {
		return "company"
	}
	return out
}
