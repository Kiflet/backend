package service

import (
	"os"
	"regexp"
	"slices"
	"testing"
)

// TestShipmentSorts: every order the list's query knows can be asked for.
// A key missing from ShipmentSorts falls back to the newest first, without
// a word.
func TestShipmentSorts(t *testing.T) {
	sql, err := os.ReadFile("../../sqlc/queries/shipments.sql")
	if err != nil {
		t.Fatal(err)
	}
	known := []string{"created_desc"} // the order without one
	for _, m := range regexp.MustCompile(`sqlc\.arg\(sort\)::text = '(\w+)'`).FindAllStringSubmatch(string(sql), -1) {
		if !slices.Contains(known, m[1]) {
			known = append(known, m[1])
		}
	}
	slices.Sort(known)
	got := slices.Clone(ShipmentSorts)
	slices.Sort(got)
	if !slices.Equal(got, known) {
		t.Errorf("ShipmentSorts are %v, the query's %v", got, known)
	}
}
