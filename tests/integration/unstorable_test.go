//go:build integration

package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/service"
)

// TestUnstorableText (operations): a text the database can't keep, one with a
// NUL character or bytes that aren't UTF-8, is a bad value wherever it is
// sent, and no fault of ours.
func TestUnstorableText(t *testing.T) {
	e := newEnv(t)
	office := e.company("Unstorable Freight")
	id, _ := office.book("Addis Ababa", "Adama", "")
	load := booking()
	load["special_instructions"] = "Ring\x00twice"
	for name, call := range map[string]struct {
		method, path string
		body         any
	}{
		"a booking":              {"POST", shipmentsPath, load},
		"a change to it":         {"PATCH", shipmentsPath + "/" + id, fields{"special_instructions": "Ring\x00twice"}},
		"a note on it":           {"POST", shipmentsPath + "/" + id + "/notes", fields{"text": "Ring\x00twice", "to": "office"}},
		"a vehicle":              {"POST", "/api/v1/vehicles", fields{"plate": "3-A70009 AA\x00"}},
		"the settings":           {"PATCH", "/api/v1/settings", fields{"name": "Unstorable\x00"}},
		"a text from a driver":   {"POST", "/api/v1/sms/simulate", fields{"from": phoneNumber(), "body": "ET\x00"}},
		"a ticket":               {"POST", "/api/v1/tickets", fields{"subject": "Help\x00", "body": "Please"}},
		"a search":               {"GET", shipmentsPath + "?q=%00", nil},
		"a search in no charset": {"GET", shipmentsPath + "?q=%ff", nil},
	} {
		var said struct {
			Error struct{ Code, Message string }
		}
		status, _ := office.api(call.method, call.path, newKey(), call.body, &said)
		if status != http.StatusBadRequest || said.Error.Code != "validation_error" {
			t.Errorf("%s: %d %+v", name, status, said)
		}
	}
	signIn := fields{"identifier": "a\x00@example.com", "password": "correct-horse-1"}
	if status, _ := e.browser().api("POST", "/api/v1/session", nil, signIn, nil); status != http.StatusBadRequest {
		t.Errorf("signing in: %d", status)
	}
}

// TestUnstorableNote (FR-035): a driver's note that the database can't keep is
// refused for good, where it was to be sent again for ever, and what was
// written after it is kept.
func TestUnstorableNote(t *testing.T) {
	e := newEnv(t)
	office := e.company("Unstorable Notes")
	driverID, phone, pin := office.addDriver("Tigist Bekele")
	load, _ := office.book("Addis Ababa", "Adama", driverID)
	resp, code := e.signIn(phone, pin).sync(service.SyncRequest{Messages: []service.SyncMessage{
		{ClientID: clientID(), ShipmentID: load, Text: "Load\x00ing", RecordedAt: time.Now()},
		{ClientID: clientID(), ShipmentID: load, Text: "On the road", RecordedAt: time.Now()},
	}})
	if code != http.StatusOK || len(resp.Results) != 2 {
		t.Fatalf("answered %d with %+v", code, resp.Results)
	}
	if bad := resp.Results[0]; bad.OK || bad.Retry || bad.Code != driversync.RefusedInvalid {
		t.Errorf("the note it can't keep: %+v", bad)
	}
	if !resp.Results[1].OK {
		t.Errorf("the note after it: %+v", resp.Results[1])
	}
}
