//go:build integration

package integration

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
)

// A person's own account, the questions a company asks Kiflet, and its
// audit log through the API (Kiflet/web's wave 3).

// TestAccountAPI (FR-001, FR-002, FR-003): someone changes their own
// details, password and alert emails, and signs their other browsers out;
// with a password they were given they can only choose their own.
func TestAccountAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Account Freight")
	office.confirmEmail()

	// What is left out stays, and a new address is confirmed again.
	next := fmt.Sprintf("new%d@example.et", rand.IntN(1e9))
	var me api.Me
	office.call(http.StatusOK, "PATCH", "/api/v1/me", map[string]any{"email": next}, &me)
	if me.Person.Email != next || me.Person.EmailConfirmed || me.Person.Phone != office.phone || me.Person.Name != "Owner of Account Freight" {
		t.Errorf("after a new address: %+v", me.Person)
	}
	if again := office.me(); again.Person != me.Person {
		t.Errorf("the change answered %+v, and is now %+v", me.Person, again.Person)
	}
	e.received("email", next, "/verify-email/")
	office.call(http.StatusOK, "POST", "/api/v1/me/verify-email", nil, nil)
	f := office.refused("a bad name and address", http.StatusBadRequest, "validation_error", "PATCH", "/api/v1/me", nil, map[string]any{"full_name": " ", "email": "nowhere"})
	if f.Error.Fields["full_name"] == "" || f.Error.Fields["email"] == "" {
		t.Errorf("not every field is named: %v", f.Error.Fields)
	}

	// Alerts by email.
	var alerts api.AlertEmails
	office.call(http.StatusOK, "PUT", "/api/v1/me/alert-emails", map[string]any{"codes": []string{"driver_offline", "earthquake"}}, nil)
	office.call(http.StatusOK, "GET", "/api/v1/me/alert-emails", nil, &alerts)
	var on []string
	for _, a := range alerts.Alerts {
		if a.Label == "" || a.Label == a.Code {
			t.Errorf("%s has no words", a.Code)
		}
		if a.Emailed {
			on = append(on, a.Code)
		}
	}
	if !slices.Equal(on, []string{"driver_offline"}) || len(alerts.Alerts) < 10 {
		t.Errorf("alerts by email: %v of %d", on, len(alerts.Alerts))
	}

	// Browsers signed in.
	signIn := func(password string) *browser {
		t.Helper()
		b := e.browser()
		b.call(http.StatusCreated, "POST", "/api/v1/session", map[string]any{"identifier": office.phone, "password": password}, nil)
		return b
	}
	second, third := signIn("correct-horse-1"), signIn("correct-horse-1")
	var list api.Sessions
	second.call(http.StatusOK, "GET", "/api/v1/me/sessions", nil, &list)
	current := ""
	for _, s := range list.Sessions {
		if s.Current {
			current = s.Id.String()
		}
	}
	if len(list.Sessions) != 3 || current == "" {
		t.Fatalf("the browsers signed in: %+v", list.Sessions)
	}
	// Someone else's session isn't theirs to end.
	stranger := e.company("Nosy Freight")
	stranger.call(http.StatusOK, "POST", "/api/v1/me/sessions/"+current+"/revoke", nil, nil)
	second.me()
	third.call(http.StatusOK, "POST", "/api/v1/me/sessions/"+current+"/revoke", nil, nil)
	second.refused("a browser signed out from another", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)
	third.refused("no session's ID", http.StatusNotFound, "not_found", "POST", "/api/v1/me/sessions/none/revoke", nil, nil)
	office.call(http.StatusOK, "POST", "/api/v1/me/sessions/revoke-others", nil, nil)
	third.refused("everywhere else", http.StatusUnauthorized, "unauthorized", "GET", "/api/v1/me", nil, nil)

	// The password.
	const chosen = "new-horse-22"
	change := func(current string) map[string]any {
		return map[string]any{"current_password": current, "new_password": chosen}
	}
	if f := office.refused("a wrong current password", http.StatusBadRequest, "validation_error", "POST", "/api/v1/me/password", nil, change("wrong-horse-1")); f.Error.Fields["current_password"] == "" {
		t.Errorf("a wrong current password doesn't name its field: %+v", f)
	}
	office.call(http.StatusOK, "POST", "/api/v1/me/password", change("correct-horse-1"), nil)
	signIn(chosen)

	// A password someone was given.
	exec(t, `UPDATE users SET password_reset_required = TRUE WHERE phone = $1`, office.phone)
	given := signIn(chosen)
	for _, path := range []string{"/api/v1/me/sessions", "/api/v1/tickets", "/api/v1/audit"} {
		given.refused(path+" before choosing a password", http.StatusForbidden, "password_change_required", "GET", path, nil, nil)
	}
	given.call(http.StatusOK, "POST", "/api/v1/me/password", map[string]any{"new_password": "own-horse-333"}, nil)
	given.call(http.StatusOK, "GET", "/api/v1/me/sessions", nil, nil)
}

// TestTicketsAPI (FR-049): a company asks Kiflet a question, once however
// often it is sent, the operator answers, and no other company sees it. Whoever
// asks can also see how to reach Kiflet otherwise.
func TestTicketsAPI(t *testing.T) {
	e := newEnv(t)
	office, other, operator := e.company("Asking Freight"), e.company("Quiet Freight"), e.operator()
	var support api.Support
	office.call(http.StatusOK, "GET", "/api/v1/support", nil, &support)
	if support.Phone != "+251 11 000 0000" || support.Telegram != "kiflet_support" || !strings.HasSuffix(support.DriverAppUrl, "/driver") {
		t.Errorf("how to reach support: %+v", support)
	}

	const tickets = "/api/v1/tickets"

	f := office.refused("an empty question", http.StatusBadRequest, "validation_error", "POST", tickets, nil, map[string]any{"subject": "", "body": ""})
	if f.Error.Fields["subject"] == "" || f.Error.Fields["body"] == "" {
		t.Errorf("not every field is named: %v", f.Error.Fields)
	}
	question := map[string]any{"subject": "Changing a plate", "body": "How do we change\na truck's plate?"}
	key := map[string]string{"Idempotency-Key": "ask-" + phoneNumber()}
	var asked, again api.Ticket
	if status, _ := office.api("POST", tickets, key, question, &asked); status != http.StatusCreated || asked.Status.Code != "open" ||
		len(asked.Messages) != 1 || asked.Messages[0].Body != question["body"] || !slices.Equal(asked.Actions, []string{"reply", "close"}) {
		t.Fatalf("ask: status %d %+v", status, asked)
	}
	if _, h := office.api("POST", tickets, key, question, &again); again.Id != asked.Id || h.Get("Idempotent-Replayed") != "true" {
		t.Errorf("the question sent twice is asked twice: %s and %s", asked.Id, again.Id)
	}
	path := tickets + "/" + asked.Id.String()
	if body := e.received("email", operator.email, "a truck's plate?").Body; !strings.Contains(body, "/app/platform/support/"+asked.Id.String()) {
		t.Errorf("the operator's email has no link to the question:\n%s", body)
	}
	other.refused("another company's question", http.StatusNotFound, "not_found", "GET", path, nil, nil)
	other.refused("a reply to another company's question", http.StatusNotFound, "not_found", "POST", path+"/reply", nil, map[string]any{"body": "Hello"})
	other.refused("closing another company's question", http.StatusNotFound, "not_found", "POST", path+"/close", nil, nil)
	if n := operator.me().Counts.Support; n < 1 {
		t.Errorf("%d questions wait for the operator", n)
	}

	var ticket api.Ticket
	operator.call(http.StatusOK, "POST", path+"/reply", map[string]any{"body": "On the truck's page."}, &ticket)
	if ticket.Status.Code != "answered" || ticket.Company != "Asking Freight" || len(ticket.Messages) != 2 || !ticket.Messages[1].FromKiflet {
		t.Errorf("answered: %+v", ticket)
	}
	if body := e.received("email", office.email, "On the truck's page.").Body; !strings.Contains(body, "/app/help/"+asked.Id.String()) {
		t.Errorf("the company's email has no link to the question:\n%s", body)
	}
	office.call(http.StatusOK, "POST", path+"/close", nil, &ticket)
	if ticket.Status.Code != "closed" || !slices.Equal(ticket.Actions, []string{"reply"}) {
		t.Errorf("closed: %+v", ticket)
	}
	office.call(http.StatusOK, "POST", path+"/reply", map[string]any{"body": "And its colour?"}, &ticket)
	var list api.Tickets
	office.call(http.StatusOK, "GET", tickets, nil, &list)
	if len(list.Tickets) != 1 || list.Tickets[0].Status.Code != "open" || list.Tickets[0].Messages != 3 {
		t.Errorf("the company's questions: %+v", list.Tickets)
	}
	operator.refused("the operator's own questions", http.StatusForbidden, "forbidden", "GET", tickets, nil, nil)
}

// TestAuditAPI (FR-042): an admin reads who did what, a page at a time,
// without a row twice or missed while others are written.
func TestAuditAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Audited Freight")
	driverID, _, _ := office.addDriver("Kebede Alemu")
	office.dispatcher().refused("a dispatcher", http.StatusForbidden, "forbidden", "GET", "/api/v1/audit", nil, nil)

	var page api.AuditPage
	office.call(http.StatusOK, "GET", "/api/v1/audit", nil, &page)
	found := false
	for _, a := range page.Entries {
		if a.Action.Code == "driver_created" {
			found = a.Action.Label == "Added a driver" && a.Who != nil && *a.Who == "Owner of Audited Freight" &&
				a.Subject != nil && a.Subject.Type == "driver" && a.Subject.Id.String() == driverID && a.Subject.Name != nil && *a.Subject.Name == "Kebede Alemu"
		}
	}
	if !found || page.Next != nil {
		t.Errorf("the driver added isn't in the log as it was: %+v", page)
	}

	// 120 more at the same instant: the place in the log is the row's.
	tenant := office.tenant()
	exec(t, `INSERT INTO audit_logs (tenant_id, action, entity_type, new_value, created_at)
		SELECT $1, 'settings_updated', 'tenant', jsonb_build_object('n', n), NOW() FROM generate_series(1, 120) n`, tenant)
	want := scalar[int64](t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1`, tenant)
	seen := map[string]bool{}
	path, pages := "/api/v1/audit", 0
	for {
		page = api.AuditPage{}
		office.call(http.StatusOK, "GET", path, nil, &page)
		for _, a := range page.Entries {
			if seen[a.Id.String()] {
				t.Fatalf("%s is on two pages", a.Id)
			}
			seen[a.Id.String()] = true
		}
		pages++
		if page.Next == nil {
			break
		}
		exec(t, `INSERT INTO audit_logs (tenant_id, action, entity_type) VALUES ($1, 'settings_updated', 'tenant')`, tenant)
		path = "/api/v1/audit?after=" + *page.Next
	}
	if int64(len(seen)) != want || pages != 3 {
		t.Errorf("%d actions on %d pages, want %d on 3", len(seen), pages, want)
	}
	office.refused("no place in the log", http.StatusBadRequest, "validation_error", "GET", "/api/v1/audit?after="+strings.Repeat("x", 12), nil, nil)
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "GET", "/api/v1/audit", nil, nil)
}

// TestReportsAPI (FR-034): the reports' figures, narrowed to a driver, a
// route and a period, and their tables as spreadsheets.
func TestReportsAPI(t *testing.T) {
	e := newEnv(t)
	office := e.company("Report API")
	a, _, _ := office.addDriver("Alemitu Bekele")
	b, _, _ := office.addDriver("Birhanu Tesfaye")
	s1, _ := office.book("Adama", "Addis Ababa", a)
	s2, _ := office.book("Addis Ababa", "Hawassa", a)
	s3, _ := office.book("Adama", "Addis Ababa", b)
	exec(t, `UPDATE shipments SET status = 'delivered', picked_up_at = NOW() - INTERVAL '5 hours', actual_delivery = NOW() - INTERVAL '1 hour',
		estimated_delivery = CASE WHEN id = $2 THEN NOW() - INTERVAL '3 hours' ELSE NOW() END WHERE id = ANY($1::uuid[])`, []string{s1, s2, s3}, s2)
	s4, _ := office.book("Adama", "Jimma", b)
	exec(t, `UPDATE shipments SET status = 'cancelled', status_reason = 'customer_request' WHERE id = $1`, s4)

	report := func(query string) (rep api.Report) {
		t.Helper()
		office.call(http.StatusOK, "GET", "/api/v1/reports?"+query, nil, &rep)
		return rep
	}
	all := report("")
	sum := all.Summary
	if sum.Booked != 4 || sum.Delivered != 3 || sum.OnTime != 2 || sum.WithDueTime != 3 || sum.Cancelled != 1 ||
		sum.OnTimeRate == nil || *sum.OnTimeRate < 0.66 || *sum.OnTimeRate > 0.67 || sum.AverageTransitHours == nil || *sum.AverageTransitHours != 4 {
		t.Errorf("the summary: %+v", sum)
	}
	if all.Group != "day" || len(all.Periods) != 30 || len(all.Presets) == 0 || len(all.Options.Drivers) != 2 || !slices.Contains(all.Options.Towns, "Hawassa") {
		t.Errorf("the page's parts: by %s, %d periods, %+v, %+v", all.Group, len(all.Periods), all.Presets, all.Options.Drivers)
	}
	delivered := 0
	for _, p := range all.Periods {
		delivered += p.Delivered
	}
	if delivered != 3 || len(all.Cancellations) != 1 || all.Cancellations[0].Reason.Label == "" || all.Cancellations[0].AfterDeparture != 0 {
		t.Errorf("%d deliveries on the chart; cancellations %+v", delivered, all.Cancellations)
	}

	// One driver, from a town by its other name, by the month.
	one := report("driver=" + a + "&origin=nazret&group=month")
	if one.Summary.Delivered != 1 || one.Group != "month" || len(one.Routes) != 1 || one.Routes[0].Origin != "Adama" || one.Routes[0].Destination != "Addis Ababa" {
		t.Errorf("one driver from Adama: %+v %+v", one.Summary, one.Routes)
	}
	if none := report("from=2020-01-01&to=2020-01-07"); none.Summary.OnTimeRate != nil || none.Summary.AverageTransitHours != nil ||
		len(none.Periods) != 7 || none.From.String() != "2020-01-01" || none.To.String() != "2020-01-07" {
		t.Errorf("a week with nothing: %+v from %s to %s", none.Summary, none.From, none.To)
	}

	// Someone else's driver is refused, not read as everyone.
	other := e.company("Other API Reports")
	theirs, _, _ := other.addDriver("Someone Else")
	for _, d := range []string{theirs, "nobody"} {
		if f := office.refused("a driver who isn't theirs", http.StatusBadRequest, "validation_error", "GET", "/api/v1/reports?driver="+d, nil, nil); f.Error.Fields["driver"] == "" {
			t.Errorf("driver %s: %+v", d, f)
		}
	}
	var empty api.Report
	other.call(http.StatusOK, "GET", "/api/v1/reports", nil, &empty)
	if empty.Summary.Booked != 0 || len(empty.Customers) != 0 {
		t.Errorf("another company's report: %+v", empty)
	}

	res, csv := office.fetch("/api/v1/reports.csv?section=routes&driver=" + a)
	if res.StatusCode != http.StatusOK || !strings.Contains(string(csv), "Adama,Addis Ababa,1,100.0,4.0") || !strings.Contains(string(csv), "Addis Ababa,Hawassa,1,0.0,4.0") {
		t.Errorf("the routes' spreadsheet: status %d\n%s", res.StatusCode, csv)
	}
	month := scalar[string](t, `SELECT to_char((NOW() - INTERVAL '1 hour') AT TIME ZONE 'Africa/Addis_Ababa', 'YYYY-MM')`)
	if _, csv := office.fetch("/api/v1/reports.csv?section=daily&group=month"); !strings.Contains(string(csv), "Month,Delivered,On time") || !strings.Contains(string(csv), month+",3,") {
		t.Errorf("the months' spreadsheet:\n%s", csv)
	}
	if _, csv := office.fetch("/api/v1/reports.csv?section=drivers&destination=hawassa"); !strings.Contains(string(csv), "Alemitu Bekele,1,") || strings.Contains(string(csv), "Birhanu") {
		t.Errorf("the spreadsheet of drivers to Hawassa:\n%s", csv)
	}
	office.refused("no such table", http.StatusBadRequest, "validation_error", "GET", "/api/v1/reports.csv?section=secrets", nil, nil)
	e.operator().refused("the operator", http.StatusForbidden, "forbidden", "GET", "/api/v1/reports", nil, nil)
}
