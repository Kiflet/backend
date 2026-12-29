//go:build integration

package integration

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/api"
)

// The shipments page, the booking form and the import through the API
// (Kiflet/web's wave 5). What the public API's own tests cover of booking
// and editing isn't repeated here, only that a signed-in person may.

// bookingFrom is a booking with what one must have.
func bookingFrom(from, to string) map[string]any {
	return map[string]any{
		"origin": map[string]any{"city": from}, "destination": map[string]any{"city": to, "address": "Customer warehouse"},
		"customer": map[string]any{"name": "Abyssinia Traders", "phone": phoneNumber()},
	}
}

// TestShipmentBoardAPI (FR-029, FR-009): the shipments page: its tabs and
// their counts, what each row shows, every filter with its choices and every
// order, and the same list as a spreadsheet.
func TestShipmentBoardAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Board API")
	driver, phone, pin := office.addDriver("Zerihun Alemu")
	other, _, _ := office.addDriver("Abel Mekonnen")
	road, roadNumber := office.book("Adama", "Addis Ababa", driver)
	waiting, _ := office.book("Hawassa", "Mojo", "")
	given, _ := office.book("Mojo", "Dire Dawa", other)
	app := e.signIn(phone, pin)
	app.status(clientID(), road, "in_transit")
	e.position(road, 8.78, 39.0, time.Minute)
	exec(t, `UPDATE shipments SET estimated_delivery = now() - INTERVAL '1 hour', priority = 'urgent', consignee_name = 'Lakeside Hardware', consignee_phone = '0913220011',
		cargo_pieces = 200, cargo_unit = 'bags' WHERE id = $1`, road)
	exec(t, `UPDATE shipments SET status = 'cancelled', status_reason = 'customer_request' WHERE id = $1`, given)

	board := func(b *browser, query string) (out api.ShipmentBoard) {
		t.Helper()
		b.call(http.StatusOK, "GET", shipmentsPath+"/board?"+query, nil, &out)
		return out
	}
	all := board(office, "")
	if all.Total != 3 || len(all.Shipments) != 3 || countOf(all.Tabs, "all") != 3 || countOf(all.Tabs, "pending") != 1 || countOf(all.Tabs, "active") != 1 ||
		countOf(all.Tabs, "attention") != 0 || countOf(all.Tabs, "cancelled") != 1 || !slices.Equal(all.Actions, []string{"book", "import", "assign"}) {
		t.Fatalf("everything: %d of %d, tabs %+v, actions %v", len(all.Shipments), all.Total, all.Tabs, all.Actions)
	}
	row := all.Shipments[2] // the newest first
	if row.Id.String() != road || row.TrackingNumber != roadNumber || row.Status.Label != "In transit" || row.Priority.Code != "urgent" || !row.Late || row.Due == nil ||
		row.Driver == nil || row.Driver.Name != "Zerihun Alemu" || row.Driver.Connection.Code != "live" || row.Progress == nil || *row.Progress < 20 || *row.Progress > 80 ||
		row.Receiver == nil || row.Receiver.Phone != "0913220011" || row.Cargo.Pieces != 200 || row.Cargo.Unit != "bags" || orEmpty(row.Origin.Town) != "Adama" ||
		!strings.HasSuffix(row.TrackingUrl, "/track/"+roadNumber) || !slices.Contains(row.Actions, "cancel") {
		t.Errorf("the load on the road: %+v, driver %+v", row, row.Driver)
	}
	if gone := all.Shipments[0]; gone.StatusReason == nil || gone.StatusReason.Label == "customer_request" || gone.Late || gone.Driver.Connection.Code != "never" {
		t.Errorf("the cancelled one: %+v", gone)
	}
	if w := all.Shipments[1]; w.Driver != nil || w.Vehicle != nil || w.Receiver != nil || w.Progress != nil || !slices.Contains(w.Actions, "assign") {
		t.Errorf("the one waiting: %+v", w)
	}

	today := time.Now().In(time.FixedZone("EAT", 3*3600)).Format("2006-01-02")
	for query, want := range map[string][]string{
		"tab=pending":                         {waiting},
		"tab=active":                          {road},
		"status=pending&status=cancelled":     {given, waiting},
		"tab=pending&status=in_transit":       {road},
		"q=" + roadNumber[len(roadNumber)-4:]: {road},
		"q=zerihun":                           {road},
		"q=%2B251913220011":                   {road},
		"driver=" + other:                     {given},
		"priority=urgent":                     {road},
		"origin=Mojo":                         {given},
		"destination=Mojo&tab=pending":        {waiting},
		"from=" + today + "&to=" + today:      {given, waiting, road},
		"to=2026-01-01":                       {},
		"sort=created_asc":                    {road, waiting, given},
		"sort=route":                          {road, waiting, given},
		"sort=route_desc":                     {given, waiting, road},
		"sort=driver":                         {given, road, waiting},
		"sort=driver_desc":                    {road, given, waiting},
		"sort=status_desc":                    {given, road, waiting},
		"per_page=2&page=2":                   {road},
		"vehicle=" + "00000000-0000-4000-8000-000000000000": {},
	} {
		got := []string{}
		for _, s := range board(office, query).Shipments {
			got = append(got, s.Id.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	for _, query := range []string{"tab=lost", "status=lost", "driver=me", "vehicle=3-A", "priority=low", "from=yesterday", "to=2026-02-31", "sort=weight"} {
		name, _, _ := strings.Cut(query, "=")
		f := office.refused(query, http.StatusBadRequest, "validation_error", "GET", shipmentsPath+"/board?"+query, nil, nil)
		if f.Error.Fields[name] == "" {
			t.Errorf("%s: the field isn't named: %v", query, f.Error.Fields)
		}
	}
	if res, list := office.fetch(shipmentsPath + ".csv?tab=active"); res.StatusCode != http.StatusOK || !strings.Contains(string(list), roadNumber) || strings.Count(string(list), "\n") != 2 {
		t.Errorf("the spreadsheet: status %d %s", res.StatusCode, list)
	}
	office.refused("a spreadsheet of an unknown driver", http.StatusBadRequest, "validation_error", "GET", "/api/v1/shipments.csv?driver=me", nil, nil)

	// Someone who has left, and a truck out of service, are still filters.
	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", map[string]any{"plate": "3-A 66778"}, &truck)
	office.call(http.StatusOK, "PATCH", "/api/v1/vehicles/"+truck.Id.String(), map[string]any{"in_service": false}, nil)
	office.call(http.StatusOK, "POST", "/api/v1/drivers/"+other+"/active", map[string]any{"active": false}, nil)
	var filters api.ShipmentFilters
	office.dispatcher().call(http.StatusOK, "GET", shipmentsPath+"/filters", nil, &filters)
	active := map[string]bool{}
	for _, d := range filters.Drivers {
		active[d.Name] = d.Active
	}
	if !maps.Equal(active, map[string]bool{"Zerihun Alemu": true, "Abel Mekonnen": false}) || len(filters.Vehicles) != 1 || filters.Vehicles[0].Id != truck.Id ||
		len(filters.Statuses) != 8 || filters.Statuses[0].Label != "Pending" || len(filters.Priorities) != 3 || len(filters.Towns) == 0 {
		t.Errorf("the filters: %+v", filters)
	}

	stranger := e.company("Other Board API")
	if none := board(stranger, ""); none.Total != 0 || countOf(none.Tabs, "all") != 0 {
		t.Errorf("another company sees %+v", none)
	}
	stranger.call(http.StatusOK, "GET", shipmentsPath+"/filters", nil, &filters)
	if len(filters.Drivers) != 0 || len(filters.Vehicles) != 0 {
		t.Errorf("another company filters by %+v and %+v", filters.Drivers, filters.Vehicles)
	}
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "GET", shipmentsPath+"/board", nil, nil)
}

// TestBookingAPI (FR-006, FR-011): what the booking form chooses from, its
// estimate, and a dispatcher booking and editing a shipment through the
// operations companies' systems use.
func TestBookingAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Booking API")
	exec(t, `UPDATE tenants SET max_active_per_driver = 1 WHERE id = $1`, office.tenant())
	var truck api.VehicleDetail
	office.call(http.StatusCreated, "POST", "/api/v1/vehicles", map[string]any{"plate": "3-A 55667", "type": "trailer", "capacity_kg": 20000}, &truck)
	free, _, _ := office.addDriver("Free Driver")
	busy, _, _ := office.addDriver("Busy Driver")
	lapsed, _, _ := office.addDriver("Lapsed Driver")
	office.call(http.StatusOK, "PATCH", "/api/v1/drivers/"+free, map[string]any{"vehicle_id": truck.Id}, nil)
	exec(t, `UPDATE users SET licence_expires_on = CURRENT_DATE - 1 WHERE id = $1`, lapsed)
	office.book("Adama", "Mojo", busy)

	dispatcher := office.dispatcher()
	var options api.ShipmentOptions
	dispatcher.call(http.StatusOK, "GET", shipmentsPath+"/options", nil, &options)
	reasons := map[string]string{}
	for _, d := range options.Drivers {
		reasons[d.Id.String()] = ""
		if d.DisabledReason != nil {
			reasons[d.Id.String()] = d.DisabledReason.Code
		}
		if d.Id.String() == free && (d.VehicleId == nil || *d.VehicleId != truck.Id) {
			t.Errorf("the free driver's usual vehicle: %v", d.VehicleId)
		}
	}
	if len(reasons) != 3 || reasons[free] != "" || reasons[busy] != "load_limit" || reasons[lapsed] != "licence_lapsed" {
		t.Errorf("who can take a load: %v", reasons)
	}
	if len(options.Vehicles) != 1 || *options.Vehicles[0].CapacityKg != 20000 || len(options.Priorities) != 3 || options.MostLoads == nil || *options.MostLoads != 1 ||
		options.OfficeTown != "Addis Ababa" || !options.TextsCustomer {
		t.Errorf("the form's choices: %+v", options)
	}
	i := slices.IndexFunc(options.Towns, func(p api.TownOption) bool { return p.Name == "Adama" })
	if i < 0 || !slices.Equal(options.Towns[i].OtherNames, []string{"Nazareth", "Nazret"}) {
		t.Errorf("Adama: %+v", options.Towns)
	}

	pickup := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Minute)
	var est api.Estimate
	dispatcher.call(http.StatusOK, "GET", "/api/v1/estimate?from=Nazret&to=Hawassa&pickup="+pickup.Format(time.RFC3339), nil, &est)
	if est.RoadKm < 100 || est.Hours <= 0 || !est.LeavesAt.Equal(pickup) || !est.ArrivesAt.After(pickup) || est.FromHistory {
		t.Errorf("the estimate: %+v", est)
	}
	f := dispatcher.refused("towns nobody knows", http.StatusBadRequest, "validation_error", "GET", "/api/v1/estimate?from=Atlantis&pickup=soon", nil, nil)
	if f.Error.Fields["from"] == "" || f.Error.Fields["to"] == "" || f.Error.Fields["pickup"] == "" {
		t.Errorf("not every field is named: %v", f.Error.Fields)
	}

	// Booked once, however often it is sent, as the dispatcher.
	in, key := bookingFrom("Addis Ababa", "Adama"), newKey()
	in["driver_id"], in["planned_pickup"] = free, pickup
	var sh, again shipments.JSON
	status, h := dispatcher.api("POST", shipmentsPath, key, in, &sh)
	if status != http.StatusCreated || sh.Status.Code != "assigned" || sh.DriverID == nil || sh.DriverID.String() != free || *sh.VehicleID != truck.Id || h.Get("ETag") == "" {
		t.Fatalf("book: status %d %+v", status, sh)
	}
	if _, h := dispatcher.api("POST", shipmentsPath, key, in, &again); again.ID != sh.ID || h.Get("Idempotent-Replayed") != "true" {
		t.Errorf("a replay: %+v", again)
	}
	if who := scalar[string](t, `SELECT source || ' ' || actor_name FROM shipment_events WHERE shipment_id = $1 AND event_type = 'created'`, sh.ID); who != "dashboard Dawit Bekele" {
		t.Errorf("booked by %q", who)
	}

	// Editing: what is left out stays, and a copy from before is refused.
	path, first := shipmentsPath+"/"+sh.TrackingNumber, map[string]string{"If-Match": h.Get("ETag")}
	if status, _ := dispatcher.api("PATCH", path, first, map[string]any{"instructions": "Gate 2"}, &sh); status != http.StatusOK || sh.Instructions != "Gate 2" || sh.Customer.Name != "Abyssinia Traders" ||
		sh.PlannedPickup == nil || !sh.PlannedPickup.Equal(pickup) {
		t.Errorf("an edit: status %d %+v", status, sh)
	}
	dispatcher.refused("an edit from an old copy", http.StatusPreconditionFailed, "version_mismatch", "PATCH", path, first, map[string]any{"instructions": "Gate 3"})

	// A load long past the due time the office gave can still be edited,
	// though not given another in the past.
	dispatcher.call(http.StatusOK, "PATCH", path, map[string]any{"planned_pickup": nil, "estimated_delivery": time.Now().Add(time.Hour)}, nil)
	exec(t, `UPDATE shipments SET estimated_delivery = now() - INTERVAL '3 days' WHERE id = $1`, sh.ID)
	dispatcher.call(http.StatusOK, "PATCH", path, map[string]any{"instructions": "Call the office"}, &sh)
	if sh.Instructions != "Call the office" || time.Since(*sh.EstimatedDelivery) < 71*time.Hour {
		t.Errorf("a late load edited: %+v", sh)
	}
	dispatcher.refused("a due time in the past", http.StatusBadRequest, "validation_error", "PATCH", path, nil, map[string]any{"estimated_delivery": time.Now().Add(-48 * time.Hour)})

	// Who may: nobody signed out, nor someone else's company, nor a page on
	// another site.
	outsider := e.company("Other Booking API")
	outsider.refused("another company's shipment", http.StatusNotFound, "not_found", "GET", path, nil, nil)
	outsider.refused("editing another company's shipment", http.StatusNotFound, "not_found", "PATCH", path, nil, map[string]any{"instructions": "Mine"})
	outsider.refused("another company's driver", http.StatusBadRequest, "validation_error", "POST", shipmentsPath, nil, in)
	e.browser().refused("signed out", http.StatusUnauthorized, "unauthorized", "POST", shipmentsPath, nil, in)
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "POST", shipmentsPath, nil, in)
	dispatcher.refused("another site", http.StatusForbidden, "cross_site", "POST", shipmentsPath, map[string]string{"Origin": "https://elsewhere.example", "Sec-Fetch-Site": "cross-site"}, in)
}

// TestAssignManyAPI (FR-007): several shipments given to one driver, each
// on its own, with why any of them wasn't.
func TestAssignManyAPI(t *testing.T) {
	e := newEnv(t)
	office, other := e.company("Assigning API"), e.company("Other Assigning API")
	exec(t, `UPDATE tenants SET max_active_per_driver = 2 WHERE id = $1`, office.tenant())
	driver, _, _ := office.addDriver("Many Loads")
	theirs, _ := other.book("Adama", "Mojo", "")
	ids := []string{theirs}
	for range 3 {
		id, _ := office.book("Adama", "Hawassa", "")
		ids = append(ids, id)
	}
	var out api.AssignedMany
	office.call(http.StatusOK, "POST", shipmentsPath+"/assign", map[string]any{"shipment_ids": ids, "driver_id": driver}, &out)
	if out.Assigned != 2 || len(out.Shipments) != 4 || out.Shipments[0].Error == nil || out.Shipments[0].Error.Code != "not_found" || out.Shipments[0].TrackingNumber != nil ||
		out.Shipments[1].Error != nil || out.Shipments[3].Error == nil || !strings.Contains(out.Shipments[3].Error.Message, "the most your company allows") {
		t.Errorf("assigned: %+v", out)
	}
	if n := scalar[int64](t, `SELECT count(*) FROM shipments WHERE driver_id = $1`, driver); n != 2 {
		t.Errorf("the driver has %d loads, want 2", n)
	}
	office.invalid("51 at once", "shipment_ids", "POST", shipmentsPath+"/assign", fields{"shipment_ids": slices.Repeat(ids[1:2], 51), "driver_id": driver})
	for field, body := range map[string]map[string]any{
		"shipment_ids": {"shipment_ids": []string{}, "driver_id": driver},
		"driver_id":    {"shipment_ids": ids},
	} {
		if f := office.refused("without "+field, http.StatusBadRequest, "validation_error", "POST", shipmentsPath+"/assign", nil, body); f.Error.Fields[field] == "" {
			t.Errorf("%s isn't named: %v", field, f.Error.Fields)
		}
	}
}

// TestImportAPI (FR-013 AC-013.1): a file is checked with every mistake in
// it by row and column, and booked whole or not at all, once.
func TestImportAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Import API")
	const path = shipmentsPath + "/import"
	booked := func() int64 {
		return scalar[int64](t, `SELECT count(*) FROM shipments WHERE tenant_id = $1`, office.tenant())
	}
	var guide api.ImportGuide
	office.call(http.StatusOK, "GET", path, nil, &guide)
	if guide.MaxRows != 200 || !guide.TextsCustomer || len(guide.Columns) < 10 || guide.Columns[0].Name != "Origin" || !guide.Columns[0].Required {
		t.Errorf("what a file holds: %+v", guide)
	}
	var check api.ImportCheck
	_, template := office.fetch(path + "/template.csv")
	office.call(http.StatusOK, "POST", path, csvFile(template), &check)
	if len(check.Rows) != 1 || check.Bad != 0 || check.Rows[0].Line != 2 || check.Rows[0].Receiver != "Lakeside Hardware" || check.Rows[0].PlannedPickup == nil {
		t.Errorf("the template checked: %+v", check)
	}

	const head = "Origin,Destination,Customer,Customer phone,Weight (kg),Our ref\n"
	bad := csvFile(head + "Addis Ababa,Adama,Abyssinia Traders," + phoneNumber() + ",1000,1\nAddis Ababa,Atlantis,,12,heavy,2\n")
	office.call(http.StatusOK, "POST", path, bad, &check)
	columns := []string{}
	if len(check.Rows) == 2 {
		for _, p := range check.Rows[1].Problems {
			columns = append(columns, orEmpty(p.Column))
		}
		slices.Sort(columns)
	}
	if check.Bad != 1 || !slices.Equal(columns, []string{"Customer", "Customer phone", "Destination", "Weight (kg)"}) || len(check.Rows[0].Problems) != 0 || !slices.Equal(check.IgnoredColumns, []string{"Our ref"}) {
		t.Errorf("the mistakes: %d bad rows, in %v, ignoring %v", check.Bad, columns, check.IgnoredColumns)
	}
	office.refused("booking it all the same", http.StatusBadRequest, "validation_error", "POST", path+"/confirm", nil, bad)
	office.refused("no file", http.StatusBadRequest, "validation_error", "POST", path, nil, csvFile(""))
	office.refused("a column missing", http.StatusBadRequest, "validation_error", "POST", path, nil, csvFile("Origin,Destination\nAdama,Mojo\n"))
	office.refused("a huge file", http.StatusRequestEntityTooLarge, "too_large", "POST", path, nil, csvFile(strings.Repeat("x", 600<<10)))
	if n := booked(); n != 0 {
		t.Fatalf("%d shipments booked before any was confirmed", n)
	}

	customer, key := phoneNumber(), newKey()
	good := csvFile(head + strings.Repeat("Addis Ababa,Adama,Abyssinia Traders,"+customer+",1000,1\n", 3))
	var out, again api.ImportBooked
	if status, _ := office.api("POST", path+"/confirm", key, good, &out); status != http.StatusCreated || out.Booked != 3 || len(out.Shipments) != 3 || out.Shipments[0].TrackingNumber == "" {
		t.Fatalf("booking it: status %d %+v", status, out)
	}
	if _, h := office.api("POST", path+"/confirm", key, good, &again); h.Get("Idempotent-Replayed") != "true" || !slices.Equal(again.Shipments, out.Shipments) || booked() != 3 {
		t.Errorf("sent again: %+v, %d booked", again, booked())
	}
	e.received("sms", customer, "is booked")

	// All or none: a booking that fails takes those before it with it.
	exec(t, `CREATE OR REPLACE FUNCTION refuse_test_load() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
		IF NEW.cargo_description = 'refuse this one' THEN RAISE EXCEPTION 'refused by the test'; END IF; RETURN NEW; END $$`)
	exec(t, `CREATE TRIGGER refuse_test_load BEFORE INSERT ON shipments FOR EACH ROW EXECUTE FUNCTION refuse_test_load()`)
	t.Cleanup(func() {
		exec(t, `DROP TRIGGER refuse_test_load ON shipments`)
		exec(t, `DROP FUNCTION refuse_test_load`)
	})
	half := csvFile("Origin,Destination,Customer,Customer phone,Cargo\nAdama,Mojo,Abyssinia Traders," + phoneNumber() + ",Teff\nAdama,Mojo,Abyssinia Traders," + phoneNumber() + ",refuse this one\n")
	if status, _ := office.api("POST", path+"/confirm", map[string]string{expectFault: "yes"}, half, nil); status != http.StatusInternalServerError || booked() != 3 {
		t.Errorf("a file that failed half way: status %d, %d booked", status, booked())
	}
	exec(t, `UPDATE tenants SET trial_ends_at = now() - INTERVAL '1 day' WHERE id = $1`, office.tenant())
	office.refused("read-only", http.StatusPaymentRequired, "plan_limit", "POST", path+"/confirm", nil, good)
}

// TestSavedViewsAPI (FR-009 AC-009.6): a person's own views of the list.
func TestSavedViewsAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Views API")
	dispatcher := office.dispatcher()
	const path = "/api/v1/views"
	var view, renewed api.SavedView
	office.call(http.StatusCreated, "POST", path, map[string]any{"name": "Late  to Mojo", "query": "?tab=active&destination=Mojo&page=3&q=&colour=red"}, &view)
	if view.Name != "Late to Mojo" || view.Query != "destination=Mojo&tab=active" {
		t.Errorf("saved: %+v", view)
	}
	office.call(http.StatusOK, "GET", shipmentsPath+"/board?"+view.Query, nil, nil)
	office.call(http.StatusCreated, "POST", path, map[string]any{"name": "Late to Mojo", "query": "tab=attention"}, &renewed)
	var mine, theirs api.SavedViews
	office.call(http.StatusOK, "GET", path, nil, &mine)
	dispatcher.call(http.StatusOK, "GET", path, nil, &theirs)
	if len(mine.Views) != 1 || mine.Views[0].Query != "tab=attention" || len(theirs.Views) != 0 {
		t.Errorf("mine %+v, a colleague's %+v", mine, theirs)
	}
	office.refused("no name", http.StatusBadRequest, "validation_error", "POST", path, nil, map[string]any{"name": " ", "query": "tab=active"})
	office.refused("no filter", http.StatusBadRequest, "validation_error", "POST", path, nil, map[string]any{"name": "All", "query": "page=2"})
	for i := range 19 {
		office.call(http.StatusCreated, "POST", path, fields{"name": "View " + string(rune('A'+i)), "query": "tab=active"}, nil)
	}
	office.refused("a 21st view", http.StatusBadRequest, "validation_error", "POST", path, nil, fields{"name": "One too many", "query": "tab=active"})
	dispatcher.refused("a colleague's view", http.StatusNotFound, "not_found", "DELETE", path+"/"+renewed.Id.String(), nil, nil)
	office.call(http.StatusOK, "DELETE", path+"/"+renewed.Id.String(), nil, nil)
	office.refused("removed already", http.StatusNotFound, "not_found", "DELETE", path+"/"+renewed.Id.String(), nil, nil)
}

// TestWholeSpreadsheet (FR-031): the shipments' spreadsheet has every load,
// each once, however many there are and however alike (AC-031.5).
func TestWholeSpreadsheet(t *testing.T) {
	const loads = 10_050 // more than two pages of them
	office := newEnv(t).company("Endless Freight")
	tenant := office.tenant()
	exec(t, `INSERT INTO shipments (tenant_id, tracking_number, origin_address, destination_address, customer_name, customer_phone)
		SELECT $1, 'ET-20261229-' || lpad(n::text, 10, '0'), 'Main depot', 'Customer warehouse', 'Abyssinia Traders', '0911223344'
		FROM generate_series(1, $2::int) n`, tenant, loads)
	t.Cleanup(func() { exec(t, `DELETE FROM shipments WHERE tenant_id = $1`, tenant) })

	for _, sort := range []string{"created_desc", "status", "customer"} {
		_, file := office.fetch(shipmentsPath + ".csv?sort=" + sort)
		rows, seen := readCSV(t, file)[1:], map[string]bool{}
		for _, row := range rows {
			seen[row[0]] = true
		}
		if len(rows) != loads || len(seen) != loads {
			t.Errorf("sorted by %s: %d rows of %d loads, want %d of each", sort, len(rows), len(seen), loads)
		}
	}

	// Nor is one on two pages of the list.
	seen := map[string]bool{}
	for page := 1; page <= 5; page++ {
		var list api.ShipmentBoard
		office.call(http.StatusOK, "GET", fmt.Sprintf("%s/board?sort=status&per_page=100&page=%d", shipmentsPath, page), nil, &list)
		for _, sh := range list.Shipments {
			seen[sh.Id.String()] = true
		}
	}
	if len(seen) != 500 {
		t.Errorf("five pages of 100 have %d loads between them", len(seen))
	}
}
