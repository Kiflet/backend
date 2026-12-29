//go:build integration

package integration

import (
	"net/http"
	"testing"
)

// TestDepartureVersion (FR-046): the answer to a move carries the version that the
// load has after all of it, so that the next change can be made from it. Leaving
// also works out when the load arrives, which is a change of its own.
func TestDepartureVersion(t *testing.T) {
	e := newEnv(t)
	office := e.company("Departing Cargo")
	driver, _, _ := office.addDriver("Abebe Bikila")
	id, _ := office.book("Addis Ababa", "Adama", driver)
	path := "/api/v1/shipments/" + id
	// Booked yesterday, so that it is expected at another time once it leaves.
	exec(t, `UPDATE shipments SET estimated_delivery = estimated_delivery - interval '1 day' WHERE id = $1`, id)
	for _, status := range []string{"in_transit", "delayed", "arrived"} {
		body := map[string]any{"status": status}
		if status == "delayed" {
			body["reason"] = "weather"
		}
		code, h := office.api("POST", path+"/status", nil, body, nil)
		_, now := office.api("GET", path, nil, nil, nil)
		if code != http.StatusOK || h.Get("ETag") == "" || h.Get("ETag") != now.Get("ETag") {
			t.Errorf("%s: answered version %s, and the load is at %s", status, h.Get("ETag"), now.Get("ETag"))
		}
	}
}
