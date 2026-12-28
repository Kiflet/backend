//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
)

const importPath = shipmentsPath + "/import"

// TestImportShipments (FR-013 AC-013.1): a CSV file as people save it is
// checked whole, with every mistake named, and each row is booked as the
// booking form would book it.
func TestImportShipments(t *testing.T) {
	e := newEnv(t)
	office := e.company("Spreadsheet Freight")
	check := func(file string) (out api.ImportCheck) {
		t.Helper()
		office.call(http.StatusOK, "POST", importPath, csvFile(file), &out)
		return out
	}

	const head = "Origin,Destination,Customer,Customer phone"
	for why, c := range map[string]struct{ file, want string }{
		"no file":               {"", "Choose a CSV file."},
		"headings only":         {head + "\n", "no shipments under them"},
		"a column missing":      {"Origin,Destination,Customer\nAddis Ababa,Adama,Abyssinia Traders\n", "these are missing: Customer phone."},
		"more than the maximum": {head + "\n" + strings.Repeat("Addis Ababa,Adama,Abyssinia Traders,0911223344\n", 201), "at most 200 shipments"},
	} {
		f := office.refused(why, http.StatusBadRequest, "validation_error", "POST", importPath, nil, csvFile(c.file))
		if said := f.Error.Message + fmt.Sprint(f.Error.Fields); !strings.Contains(said, c.want) {
			t.Errorf("%s: should say %q, says %q", why, c.want, said)
		}
	}

	// Rows with mistakes: each says what is wrong with it.
	customer, receiver := phoneNumber(), phoneNumber()
	row := func(to, phone, weight, value, pieces, pickup string) string {
		return strings.Join([]string{"Addis Ababa", to, "Abyssinia Traders", phone, weight, value, pieces, pickup}, ",") + "\n"
	}
	got := check(head + ",Weight (kg),Value (ETB),Pieces,Pickup\n" +
		row("Adama", customer, "1000", "", "", "") +
		row("Atlantis", customer, "", "", "", "") +
		row("Adama", "12", "", "", "", "") +
		row("Adama", customer, "heavy", "", "", "") +
		row("Adama", customer, "", "12.345", "", "") +
		row("Adama", customer, "", "", "bags", "") +
		row("Adama", customer, "", "", "", "next Tuesday"))
	if got.Bad != 6 || len(got.Rows) != 7 || len(got.Rows[0].Problems) != 0 {
		t.Fatalf("%d of %d rows are bad, want 6 of 7: %+v", got.Bad, len(got.Rows), got.Rows)
	}
	for i, want := range []string{"Atlantis", "Enter an Ethiopian mobile number", `The weight "heavy" is not a number`, "at most two decimals", "Start with how many", "is not a date and time"} {
		if p := got.Rows[i+1].Problems; len(p) != 1 || !strings.Contains(p[0].Message, want) {
			t.Errorf("row %d should say %q, says %+v", i+2, want, p)
		}
	}

	// A good file, as a spreadsheet here saves it: a byte-order mark,
	// semicolons, headings spelled its own way, a column of its own, a
	// blank line, a quoted field with a semicolon in it.
	addis, _ := time.LoadLocation("Africa/Addis_Ababa")
	pickupAt := time.Now().In(addis).AddDate(0, 0, 3).Format("2006-01-02") + " 08:30"
	good := "\xEF\xBB\xBFfrom;TO;customer name;Customer Phone;consignee;receiver_phone;cargo;weight;value;qty;priority;Pickup;Our ref\r\n" +
		"Addis Ababa;Hawassa;Abyssinia Traders;" + customer + ";Lakeside Hardware;" + receiver + ";\"Cement; 200 bags\";10,000;1,250,000.50;1,200 bags;urgent;" + pickupAt + ";A-17\r\n" +
		";;;;;;;;;;;;\r\n" +
		"Adama;Addis Ababa;Sidama Coffee;" + phoneNumber() + ";;;Coffee;;;;;;A-18\r\n"
	if got := check(good); got.Bad != 0 || len(got.Rows) != 2 || fmt.Sprint(got.IgnoredColumns) != "[Our ref]" {
		t.Fatalf("the good file's check: %+v", got)
	}
	var booked api.ImportBooked
	office.call(http.StatusCreated, "POST", importPath+"/confirm", csvFile(good), &booked)
	if booked.Booked != 2 {
		t.Fatalf("%d shipments booked, want 2", booked.Booked)
	}
	var cargo, unit, priority, consignee, pickup string
	var weight float64
	var value, pieces int64
	if err := pool.QueryRow(t.Context(), `SELECT cargo_description, cargo_pieces, cargo_unit, priority, consignee_name, cargo_weight::float8, cargo_value_santim,
			to_char(planned_pickup_at AT TIME ZONE 'Africa/Addis_Ababa', 'YYYY-MM-DD HH24:MI')
		FROM shipments WHERE customer_phone = $1`, customer).Scan(&cargo, &pieces, &unit, &priority, &consignee, &weight, &value, &pickup); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(cargo, "|", pieces, " ", unit, "|", priority, "|", consignee, "|", weight, "|", value, "|", pickup); got != "Cement; 200 bags|1200 bags|urgent|Lakeside Hardware|10000|125000050|"+pickupAt {
		t.Errorf("the booked shipment: %s", got)
	}
	e.received("sms", customer, "is booked")
	e.received("sms", receiver, "is booked")
	if n := scalar[int64](t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'shipments_imported' AND new_value->>'shipments' = '2'`, office.tenant()); n != 1 {
		t.Errorf("%d audit entries for the import, want 1", n)
	}

	// The list's own export can be sent back.
	_, export := office.fetch(shipmentsPath + ".csv")
	if got := check(string(export)); got.Bad != 0 || len(got.Rows) != 2 || !strings.Contains(fmt.Sprint(got.IgnoredColumns), "Tracking number") {
		t.Errorf("the export should pass the check, with its other columns ignored: %+v", got)
	}
}
