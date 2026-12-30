//go:build integration

package integration

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/messaging"
	messagingapp "github.com/kiflet/backend/internal/modules/messaging/app"
)

// TestBroadcastsOfAnotherCompany (FR-035 AC-035.4): whom a company can write to and what
// it wrote, asked for as if they were another company's, are never seen, on a connection
// that sees every company's rows; and what is past keeping goes, whoever's it is.
func TestBroadcastsOfAnotherCompany(t *testing.T) {
	e := newEnv(t)
	ours, theirs := e.company("Asking Messages"), e.company("Asked Messages")
	us, them := uuid.MustParse(ours.tenant()), uuid.MustParse(theirs.tenant())
	driverID, _, _ := theirs.addDriver("Kenenisa Bekele")
	theirs.book("Addis Ababa", "Adama", driverID)
	theirs.tellEveryone("Wait at Modjo.")
	var message uuid.UUID
	if err := pool.QueryRow(everyone, `SELECT id FROM broadcasts WHERE tenant_id = $1`, them).Scan(&message); err != nil {
		t.Fatal(err)
	}

	driver, all := uuid.MustParse(driverID), messagingapp.NewBroadcasts(messagingapp.Deps{DB: everyRow{pool}, Now: time.Now})
	seen := func(company uuid.UUID) (reached, sent, got, named int) {
		t.Helper()
		drivers, err := all.OnTheRoad(everyone, company)
		if err != nil {
			t.Fatal(err)
		}
		latest, err := all.Latest(everyone, company)
		if err != nil {
			t.Fatal(err)
		}
		q := messaging.DriverQuery{TenantID: company, DriverID: driver, Since: time.Now().Add(-time.Hour), Max: 10}
		forDriver, err := all.ForDriver(everyone, everyRow{pool}, q)
		if err != nil {
			t.Fatal(err)
		}
		q.IDs, q.Since = []uuid.UUID{message}, time.Time{}
		byID, err := all.ForDriver(everyone, everyRow{pool}, q)
		if err != nil {
			t.Fatal(err)
		}
		return len(drivers), len(latest), len(forDriver), len(byID)
	}
	if reached, sent, got, named := seen(them); reached != 1 || sent != 1 || got != 1 || named != 1 {
		t.Errorf("their own: %d on the road, %d sent, %d and %d got", reached, sent, got, named)
	}
	if reached, sent, got, named := seen(us); reached+sent+got+named != 0 {
		t.Errorf("as ours: %d on the road, %d sent, %d and %d got", reached, sent, got, named)
	}

	exec(t, `UPDATE broadcasts SET created_at = now() - INTERVAL '181 days' WHERE tenant_id = $1`, them)
	if err := all.DeleteOld(everyone); err != nil {
		t.Fatal(err)
	}
	if _, sent, got, named := seen(them); sent+got+named != 0 {
		t.Errorf("after 180 days: %d sent, %d and %d got", sent, got, named)
	}
}
