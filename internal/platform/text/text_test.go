package text

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var verb = regexp.MustCompile(`%(\[\d+\])?[sd]`)

// verbs lists what a format string fills in, in a form that doesn't depend
// on the order: Amharic often says things the other way round.
func verbs(t *testing.T, key, f string) []string {
	t.Helper()
	found := verb.FindAllString(f, -1)
	if strings.Count(f, "%") != len(found) {
		t.Errorf("%s: %q has a %% that isn't %%s, %%d or a numbered one", key, f)
	}
	if len(found) > 1 {
		for _, v := range found {
			if !strings.Contains(v, "[") {
				t.Errorf("%s: %q fills in more than one value, so number each (%%[1]s)", key, f)
				break
			}
		}
	}
	for i, v := range found {
		if !strings.Contains(v, "[") {
			found[i] = "%[1]" + v[1:]
		}
	}
	slices.Sort(found)
	return found
}

// Every sentence exists in both languages and fills in the same values.
func TestCataloguesMatch(t *testing.T) {
	for key, e := range en {
		a, ok := am[key]
		if !ok {
			t.Errorf("%s has no Amharic", key)
			continue
		}
		if ev, av := verbs(t, key, e), verbs(t, key, a); !slices.Equal(ev, av) {
			t.Errorf("%s fills in %v in English and %v in Amharic", key, ev, av)
		}
		if strings.Contains(e, "<") || strings.Contains(a, "<") {
			t.Errorf("%s holds markup: it is words", key)
		}
	}
	for key := range am {
		if _, ok := en[key]; !ok && !strings.HasPrefix(key, "reason.") {
			t.Errorf("%s has no English", key)
		}
	}
}

func TestT(t *testing.T) {
	if got := T(English, "place.km_from", 45, "Adama"); got != "45 km from Adama" {
		t.Errorf("got %q", got)
	}
	if got := T(Amharic, "place.km_from", 45, "Adama"); got != "ከAdama 45 ኪ.ሜ ርቀት ላይ" {
		t.Errorf("got %q", got)
	}
	if got := T("fr", "step.booked"); got != "Booked" {
		t.Errorf("an unknown language should read English, got %q", got)
	}
	if got := T(Amharic, "no.such.key"); got != "no.such.key" {
		t.Errorf("got %q", got)
	}
}

func TestAccept(t *testing.T) {
	for header, want := range map[string]string{
		"am-ET,am;q=0.9,en;q=0.8": Amharic,
		"en-US,en;q=0.9":          English,
		"fr-FR, am;q=0.5":         Amharic,
		"fr":                      "",
		"":                        "",
	} {
		if got := Accept(header); got != want {
			t.Errorf("Accept(%q) = %q, want %q", header, got, want)
		}
	}
}

func TestShortWhen(t *testing.T) {
	at := time.Date(2026, 11, 16, 15, 4, 0, 0, time.UTC) // a Monday
	for lang, want := range map[string]string{English: "Mon 16 Nov 15:04", Amharic: "ሰኞ ኖቬምበር 16 15:04"} {
		if got := ShortWhen(lang, at); got != want {
			t.Errorf("ShortWhen(%s) = %q, want %q", lang, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	for _, c := range []struct {
		from string
		most int
		want string
	}{
		{"", 3, ""}, {"abc", 3, "abc"}, {"abcd", 3, "abc"}, {"ሀሁሂ", 3, "ሀሁሂ"}, {"ሀሁሂሃ", 3, "ሀሁሂ"},
	} {
		if got := Cut(c.from, c.most); got != c.want {
			t.Errorf("Cut(%q, %d) = %q, want %q", c.from, c.most, got, c.want)
		}
	}
}

func TestNumber(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0", 7: "7", 999: "999", 1000: "1,000", 12_500: "12,500", 1_234_567: "1,234,567",
		-5: "-5", -999: "-999", -1_234_567: "-1,234,567",
	} {
		if got := Number(n); got != want {
			t.Errorf("Number(%d) = %q, want %q", n, got, want)
		}
	}
}
