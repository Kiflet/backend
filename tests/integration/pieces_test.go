//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
)

// TestCargoPieces (FR-006): a load can say how many pieces it is (1,200
// bags). The count is kept as a number and a unit, and shown, exported and
// sent to the driver.
func TestCargoPieces(t *testing.T) {
	e := newEnv(t)
	office := e.company("Counted Freight")
	driverID, driverPhone, pin := office.addDriver("Hana Girma")

	load := booking()
	load["driver_id"] = driverID
	for what, cargo := range map[string]fields{
		"a unit and no count": {"unit": "bags"},
		"no pieces":           {"pieces": 0, "unit": "bags"},
		"too many pieces":     {"pieces": 99_999_999, "unit": "bags"},
		"too long a unit":     {"pieces": 12, "unit": strings.Repeat("x", 31)},
	} {
		load["cargo"] = cargo
		office.invalid(what, "cargo_pieces", "POST", shipmentsPath, load)
	}

	load["cargo"] = fields{"description": "Cement", "pieces": 1200, "unit": "bags"}
	id, _ := office.bookLoad(load)
	if c := office.overview(id).Shipment.Cargo; c.Pieces == nil || *c.Pieces != 1200 || orEmpty(c.Unit) != "bags" {
		t.Errorf("the shipment's cargo: %+v", c)
	}
	if _, list := office.fetch(shipmentsPath + ".csv"); !strings.Contains(string(list), ",Pieces,") || !strings.Contains(string(list), ",1200 bags,") {
		t.Errorf("the export should carry the pieces:\n%s", list)
	}
	d := e.signIn(driverPhone, pin)
	if resp, _ := d.sync(api.SyncRequest{}); len(resp.Shipments) != 1 || resp.Shipments[0].Pieces != "1200 bags" {
		t.Errorf("the driver app's shipment: %+v", resp.Shipments)
	}

	// Cargo without a count removes it.
	office.call(http.StatusOK, "PATCH", shipmentsPath+"/"+id, fields{"cargo": fields{"description": "Cement"}}, nil)
	if n := scalar[int](t, `SELECT count(*) FROM shipments WHERE id = $1 AND cargo_pieces IS NULL AND cargo_unit IS NULL`, id); n != 1 {
		t.Error("cargo without a count should have none")
	}
}
