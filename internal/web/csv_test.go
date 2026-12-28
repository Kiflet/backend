package web

import "testing"

func TestCSVSafeDefusesFormulas(t *testing.T) {
	for in, want := range map[string]string{
		"=HYPERLINK(\"x\")": "'=HYPERLINK(\"x\")",
		"+251911":           "'+251911",
		"@SUM(A1)":          "'@SUM(A1)",
		"Abebe Kebede":      "Abebe Kebede",
		"":                  "",
	} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q, want %q", in, got, want)
		}
	}
}
