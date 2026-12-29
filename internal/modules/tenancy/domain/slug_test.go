package domain

import (
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	for name, want := range map[string]string{
		"Abay Logistics PLC":   "abay-logistics-plc",
		"  Selam  & Sons  ":    "selam-sons",
		"ሰላም ትራንስፖርት":          "company",
		"Tana Freight (Bahir)": "tana-freight-bahir",
		"":                     "company",
		"3 Brothers":           "3-brothers",
		// Cut short, it doesn't end in a dash.
		strings.Repeat("a", 39) + " and sons": strings.Repeat("a", 39),
		strings.Repeat("b", 60):               strings.Repeat("b", 40),
	} {
		if got := Slug(name); got != want {
			t.Errorf("the address of %q: %q, want %q", name, got, want)
		}
	}
}
