// Package text holds the words people read, in English and Amharic: the
// texts customers are sent, what the API tells them, and the words for every
// code (a status, a reason, a role…) for the office, the customer and the
// driver (Label). Each language is one file, so a reviewer
// who reads Amharic needs only am.go beside en.go.
//
// The mail to the office is still English only, and the PWA keeps its own
// copy of the driver's words in static/driver/text.js; the API's clients
// take theirs from here.
package text

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The languages a customer can be addressed in.
const (
	English = "en"
	Amharic = "am"
)

// Languages lists them with the name each goes by in its own script, for a
// language switch or a settings form.
var Languages = []Language{
	{Code: English, Name: "English"},
	{Code: Amharic, Name: "አማርኛ"},
}

// Language is one entry of Languages.
type Language struct {
	Code string
	Name string
}

var catalogues = map[string]map[string]string{English: en, Amharic: am}

// Valid reports whether lang is one of Languages.
func Valid(lang string) bool {
	_, ok := catalogues[lang]
	return ok
}

// Or returns lang if it is valid, else English.
func Or(lang string) string {
	if Valid(lang) {
		return lang
	}
	return English
}

// T is the text for key in lang, with args filled in as fmt.Sprintf does.
// A sentence whose words come in another order in Amharic names its
// arguments by position (%[2]s). A key missing from lang falls back to
// English, and one missing from both comes back as it is, which a test
// keeps from happening.
func T(lang, key string, args ...any) string {
	f, ok := catalogues[Or(lang)][key]
	if !ok {
		if f, ok = en[key]; !ok {
			return key
		}
	}
	if len(args) == 0 {
		return f
	}
	return fmt.Sprintf(f, args...)
}

// Status is a shipment's state as a customer is told it. It softens the
// office's words: a problem on the road is a delay to the customer while
// the company deals with it.
func Status(lang, status string) string {
	return Label(lang, Customer, KindStatus, status)
}

// Reason is why a shipment is late. A reason that isn't one of the listed
// codes is prose from an older client or a text message, and passes through.
func Reason(lang, code string) string {
	return Label(lang, Customer, KindReason, code)
}

// Accept picks a language from an Accept-Language header: the first of
// ours it names, or "" if it names neither.
func Accept(header string) string {
	for part := range strings.SplitSeq(header, ",") {
		tag, _, _ := strings.Cut(strings.TrimSpace(part), ";")
		tag, _, _ = strings.Cut(strings.ToLower(tag), "-")
		if Valid(tag) {
			return tag
		}
	}
	return ""
}

// Dates stay in the Gregorian calendar in both languages, with the months
// spelled out in Amharic so that nobody reads 16/11 as a day of Hamle.

var amDays = [...]string{"እሑድ", "ሰኞ", "ማክሰኞ", "ረቡዕ", "ሐሙስ", "ዓርብ", "ቅዳሜ"}

var amMonths = [...]string{
	"ጃንዩወሪ", "ፌብሩወሪ", "ማርች", "ኤፕሪል", "ሜይ", "ጁን",
	"ጁላይ", "ኦገስት", "ሴፕቴምበር", "ኦክቶበር", "ኖቬምበር", "ዲሴምበር",
}

// ShortWhen writes a moment for a text message, where every character
// counts: no year.
func ShortWhen(lang string, t time.Time) string {
	if lang != Amharic {
		return t.Format("Mon 2 Jan 15:04")
	}
	return fmt.Sprintf("%s %s %d %s", amDays[t.Weekday()], amMonths[t.Month()-1], t.Day(), t.Format("15:04"))
}

// Cut is no more than the first so many characters of s.
func Cut(s string, most int) string {
	if len(s) <= most { // no more bytes than that, so no more characters
		return s
	}
	if r := []rune(s); len(r) > most {
		return string(r[:most])
	}
	return s
}

// Number writes a whole number with its thousands apart: 1,234,567.
func Number(n int64) string {
	digits := strconv.FormatInt(n, 10)
	sign := digits[:len(digits)-len(strings.TrimPrefix(digits, "-"))]
	digits = digits[len(sign):]
	var b strings.Builder
	b.WriteString(sign)
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return b.String()
}
