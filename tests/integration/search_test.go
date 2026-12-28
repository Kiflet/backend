//go:build integration

package integration

import (
	"net/url"
	"strings"
	"testing"
)

// TestShipmentSearch (FR-009): a search finds a load by any of its numbers
// and names, in any case and in Amharic, and only the company's own.
func TestShipmentSearch(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Finding Freight"), e.company("Elsewhere Freight")
	driverID, _, _ := office.addDriver("Almaz Bekele")
	id, tracking := office.book("Addis Ababa", "Adama", driverID)
	exec(t, `UPDATE shipments SET customer_name = 'ሐበሻ Traders', customer_phone = '+251911555777', consignee_name = 'Zewditu Stores', consignee_phone = '+251922444666' WHERE id = $1`, id)
	_, theirs := other.book("Addis Ababa", "Adama", "")

	found := func(b *browser, q string) bool { return b.lists("q="+url.QueryEscape(q), id) }
	for _, q := range []string{tracking, strings.ToLower(tracking), tracking[len(tracking)-4:], "ሐበሻ", "habesha", "TRADERS", "555777", "zewditu", "2444", "almaz", "BEKELE"} {
		if got := found(office, q); got != (q != "habesha") {
			t.Errorf("searching %q: found %v", q, got)
		}
	}
	for what, q := range map[string]string{"two fields run together": "traders+251", "another company's load": theirs} {
		if found(office, q) {
			t.Errorf("%s (%q) found a load", what, q)
		}
	}
	if found(other, "almaz") {
		t.Error("another company found the load")
	}
}
