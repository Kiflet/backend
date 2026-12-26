package shipments

import (
	"strings"
	"unicode"
)

// ShortRef is the part of a tracking number a driver goes by, and texts:
// its last four characters, unique among one driver's active shipments in
// practice.
func ShortRef(tracking string) string {
	n := NormaliseRef(tracking)
	return n[max(0, len(n)-4):]
}

// NormaliseRef is a tracking number, or part of one, as it is compared: its
// letters, in capitals, and digits.
func NormaliseRef(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToUpper(r)
		}
		return -1
	}, s)
}
