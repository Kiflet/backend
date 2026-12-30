package app

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/platform/apperror"
)

// drawing is a small picture, as a data URL.
func drawing(t *testing.T) string {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, 8, 8))); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

// delivery is a delivery of the load at its gate, an hour ago, signed and with one
// photo.
func (p *played) delivery(t *testing.T) domain.Recorded {
	return domain.Recorded{
		Load: p.load.ID, ClientID: "a1", ReceivedBy: "Hana Girma", ReceivedByPhone: "0911223344", Notes: "Gate 4",
		Lat: new(8.5405), Lng: new(39.27), At: now.Add(-time.Hour),
		Signature: drawing(t), Photos: []string{drawing(t)},
	}
}

type driverID struct{ ID uuid.UUID }

// codeOf is the code that an app is told, and "" for none.
func codeOf(err error) string {
	if e, ok := apperror.As(err); ok {
		return e.APICode()
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestRecord(t *testing.T) {
	p, driver := onTheWay()
	if err := p.proofs().Record(t.Context(), driver, p.delivery(t)); err != nil {
		t.Fatal(err)
	}
	if !p.committed || len(p.stored) != 2 {
		t.Errorf("committed %v, with %d pictures stored", p.committed, len(p.stored))
	}

	kept := p.gave["CreateProof"][0]
	keys := slices.Sorted(maps.Keys(p.stored)) // the photo's, then the signature's
	want := []any{
		driver.TenantID, p.load.ID, driver.UserID, "Hana Girma", new("0911223344"), &keys[1], keys[:1],
		new("Industrial zone"), new(8.5405), new(39.27), new("Gate 4"), new(true), new(55.0), (*string)(nil),
		now.Add(-time.Hour), new("a1"), domain.Accepted, (*string)(nil),
	}
	for i := range max(len(kept), len(want)) {
		if !reflect.DeepEqual(kept[i], want[i]) {
			t.Errorf("$%d of the proof is %v, want %v", i+1, kept[i], want[i])
		}
	}
	if !strings.HasPrefix(keys[1], "pod/"+p.load.ID.String()+"/signature_20261230_090000_") || !strings.HasSuffix(keys[1], ".png") ||
		!strings.HasPrefix(keys[0], "pod/"+p.load.ID.String()+"/photo_1_20261230_090000_") || !strings.HasSuffix(keys[0], ".jpg") {
		t.Errorf("stored as %q", keys)
	}
	for i, picture := range p.gave["AddPicture"] {
		key := keys[1-i]
		size, sum := picture[6].(*int64), picture[7].(*string)
		if picture[3] != int16(i) || picture[4] != key || *size != int64(len(p.stored[key])) || *sum != digestOf([]byte(p.stored[key])) {
			t.Errorf("picture %d is kept as %v", i, picture)
		}
	}

	if len(p.happened) != 1 || p.happened[0].Type != "pod_recorded" || p.happened[0].Note != "Received by Hana Girma" ||
		!p.happened[0].OccurredAt.Equal(now.Add(-time.Hour)) || p.happened[0].DriverID != uuid.Nil {
		t.Fatalf("the history has %+v", p.happened)
	}
	details := map[string]any{
		"recipient": "Hana Girma", "photos": 1, "location_verified": true, "distance_m": 55, "has_fix": true,
	}
	if got := p.happened[0]; !maps.Equal(got.Details, details) || got.POD == nil || got.POD.Driver != driver.UserID ||
		!got.POD.HaveFix || !got.POD.Verified || int(got.POD.Distance) != 55 {
		t.Errorf("with %+v, %+v", got.Details, got.POD)
	}
	if len(p.delivered) != 1 || p.delivered[0].ReceivedBy != "Hana Girma" || p.delivered[0].Reviewed ||
		!p.delivered[0].At.Equal(now.Add(-time.Hour)) || *p.delivered[0].Lat != 8.5405 {
		t.Errorf("delivered as %+v", p.delivered)
	}
}

// Without a position, there is nothing to compare.
func TestRecordWithoutPosition(t *testing.T) {
	p, driver := onTheWay()
	said := p.delivery(t)
	said.Lat, said.Lng, said.AwayBecause = nil, nil, "met_elsewhere"
	if err := p.proofs().Record(t.Context(), driver, said); err != nil {
		t.Fatal(err)
	}
	if kept := p.gave["CreateProof"][0]; *kept[11].(*bool) || kept[12].(*float64) != nil || *kept[13].(*string) != "met_elsewhere" {
		t.Errorf("verified %v, %v metres away, because %v", kept[11], kept[12], kept[13])
	}
	if d := p.happened[0].Details; d["has_fix"] != false || d["distance_m"] != 0 || p.happened[0].POD.Reason != "met_elsewhere" {
		t.Errorf("the history has %+v", p.happened[0])
	}
}

// The office may have changed the load while the driver was offline: their proof is
// kept for it to review, and the load stays as it is.
func TestRecordHeld(t *testing.T) {
	for name, c := range map[string]struct {
		change func(p *played)
		why    string
	}{
		"cancelled":  {func(p *played) { p.load.Status = shipments.StatusCancelled }, "cancelled"},
		"reassigned": {func(p *played) { p.load.DriverID, p.had = new(uuid.New()), true }, "reassigned"},
		"unassigned": {func(p *played) { p.load.DriverID, p.had = nil, true }, "unassigned"},
		"proved":     {func(p *played) { p.finds["GetAcceptedDriver"] = []any{driverID{uuid.New()}} }, "duplicate"},
		"proved by another, said by an app without IDs": {
			func(p *played) { p.finds["GetAcceptedDriver"] = []any{driverID{uuid.New()}} }, "duplicate",
		},
	} {
		p, driver := onTheWay()
		c.change(p)
		said := p.delivery(t)
		if strings.HasSuffix(name, "without IDs") {
			said.ClientID = ""
		}
		err := p.proofs().Record(t.Context(), driver, said)
		if e, ok := apperror.As(err); !ok || e.Kind != apperror.KindConflict || e.Code != "held_for_review" ||
			e.Message != domain.WhyHeld("driver", c.why) {
			t.Errorf("%s: the driver is told %v", name, err)
		}
		kept := p.gave["CreateProof"][0]
		if !p.committed || kept[16] != domain.Held || *kept[17].(*string) != c.why || len(p.stored) != 2 {
			t.Errorf("%s: kept as %v for %v, with %d pictures", name, kept[16], kept[17], len(p.stored))
		}
		if len(p.happened) != 1 || p.happened[0].Type != "pod_held" || p.happened[0].DriverID != driver.UserID ||
			p.happened[0].Details["reason"] != c.why || p.happened[0].Details["pod_id"] == "" || p.happened[0].POD != nil {
			t.Errorf("%s: the history has %+v", name, p.happened)
		}
		if len(p.delivered) != 0 {
			t.Errorf("%s: the load was delivered", name)
		}
	}
}

// A phone that didn't hear the answer sends the delivery again: it counts once, and
// is answered the same.
func TestRecordAgain(t *testing.T) {
	for name, c := range map[string]struct {
		before store.GetProofByClientIDRow
		code   string
	}{
		"accepted":  {store.GetProofByClientIDRow{Status: domain.Accepted}, ""},
		"held":      {store.GetProofByClientIDRow{Status: domain.Held, HeldReason: new("cancelled")}, "held_for_review"},
		"dismissed": {store.GetProofByClientIDRow{Status: domain.Dismissed, HeldReason: new("reassigned")}, "held_for_review"},
	} {
		p, driver := onTheWay()
		p.finds["GetProofByClientID"] = []any{c.before}
		if got := codeOf(p.proofs().Record(t.Context(), driver, p.delivery(t))); got != c.code {
			t.Errorf("%s: answered %q, want %q", name, got, c.code)
		}
		if len(p.stored) != 0 || p.gave["CreateProof"] != nil {
			t.Errorf("%s: kept again", name)
		}
	}
}

// Two of the same at once: the one that comes second finds the first once it holds
// the load, and leaves no pictures behind. An app that gives no IDs is known by its
// driver.
func TestRecordTwiceAtOnce(t *testing.T) {
	for _, clientID := range []string{"a1", ""} {
		p, driver := onTheWay()
		said := p.delivery(t)
		said.ClientID = clientID
		p.meanwhile = func() {
			if clientID == "" {
				p.finds["GetAcceptedDriver"] = []any{driverID{driver.UserID}}
			} else {
				p.finds["GetProofByClientID"] = []any{store.GetProofByClientIDRow{Status: domain.Accepted}}
			}
		}
		if err := p.proofs().Record(t.Context(), driver, said); err != nil {
			t.Errorf("with the ID %q: answered %v", clientID, err)
		}
		if len(p.stored) != 0 || p.gave["CreateProof"] != nil {
			t.Errorf("with the ID %q: kept again, with %d pictures", clientID, len(p.stored))
		}
	}
	p, driver := onTheWay()
	p.meanwhile = func() { p.fails["GetProofByClientID"] = errDown }
	if err := p.proofs().Record(t.Context(), driver, p.delivery(t)); !errors.Is(err, errDown) || len(p.stored) != 0 {
		t.Errorf("a connection lost then: %v, with %d pictures", err, len(p.stored))
	}
}

// The office had confirmed the delivery: this is the proof that it lacked.
func TestRecordOfDelivered(t *testing.T) {
	p, driver := onTheWay()
	p.load.Status = shipments.StatusDelivered
	if err := p.proofs().Record(t.Context(), driver, p.delivery(t)); err != nil || !p.committed || len(p.delivered) != 0 {
		t.Errorf("answered %v, committed %v, delivered %+v", err, p.committed, p.delivered)
	}
}

// What is refused, or fails, leaves nothing behind: the phone keeps it, and may send
// it again.
func TestRecordRefused(t *testing.T) {
	for name, c := range map[string]struct {
		change func(p *played, said *domain.Recorded)
		want   string
	}{
		"no recipient":      {func(_ *played, said *domain.Recorded) { said.ReceivedBy = "" }, "validation_error"},
		"no signature":      {func(_ *played, said *domain.Recorded) { said.Signature = "" }, "validation_error"},
		"no such load":      {func(_ *played, said *domain.Recorded) { said.Load = uuid.New() }, "not_found"},
		"never theirs":      {func(p *played, _ *domain.Recorded) { p.load.DriverID = new(uuid.New()) }, "not_found"},
		"can't look back":   {func(p *played, _ *domain.Recorded) { p.fails["GetProofByClientID"] = errDown }, ""},
		"whose, unknown":    {func(p *played, _ *domain.Recorded) { p.load.DriverID, p.fails["WasAssignedTo"] = nil, errDown }, ""},
		"a full disk":       {func(p *played, _ *domain.Recorded) { p.fails["Upload signature"] = errDown }, ""},
		"full by the photo": {func(p *played, _ *domain.Recorded) { p.fails["Upload photo_1"] = errDown }, ""},
		"can't be held":     {func(p *played, _ *domain.Recorded) { p.fails["GetForUpdate"] = errDown }, ""},
		"no company":        {func(p *played, _ *domain.Recorded) { p.fails["Company"] = errDown }, ""},
		"no other's proof":  {func(p *played, _ *domain.Recorded) { p.fails["GetAcceptedDriver"] = errDown }, ""},
		"not written":       {func(p *played, _ *domain.Recorded) { p.fails["CreateProof"] = errDown }, ""},
		"without pictures":  {func(p *played, _ *domain.Recorded) { p.fails["AddPicture"] = errDown }, ""},
		"not in history":    {func(p *played, _ *domain.Recorded) { p.fails["Record pod_recorded"] = errDown }, ""},
		"not delivered":     {func(p *played, _ *domain.Recorded) { p.fails["Deliver"] = errDown }, ""},
		"not committed":     {func(p *played, _ *domain.Recorded) { p.fails["Commit"] = errDown }, ""},
	} {
		p, driver := onTheWay()
		said := p.delivery(t)
		c.change(p, &said)
		err := p.proofs().Record(t.Context(), driver, said)
		if c.want == "" && !errors.Is(err, errDown) || c.want != "" && codeOf(err) != c.want {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if p.committed || len(p.stored) != 0 {
			t.Errorf("%s: committed %v, with %d pictures left", name, p.committed, len(p.stored))
		}
	}
}

// A picture that can't be deleted is only logged.
func TestRecordLeavesPicture(t *testing.T) {
	p, driver := onTheWay()
	p.fails["Commit"], p.fails["Delete"] = errDown, errors.New("the disk is gone")
	if err := p.proofs().Record(t.Context(), driver, p.delivery(t)); !errors.Is(err, errDown) {
		t.Errorf("answered %v", err)
	}
	if log := p.log.String(); strings.Count(log, "could not be deleted") != 2 || !strings.Contains(log, "the disk is gone") {
		t.Errorf("logged %s", log)
	}
}

// uploaded puts a file of a kind in storage, as a driver's app does, and names it.
func (p *played) uploaded(by identity.Actor, kind string, stored *time.Time) domain.Named {
	contentType, extension := domain.TypeOf(kind)
	key := by.TenantID.String() + "/uploads/" + kind + extension
	p.finds["GetDriverUploadByKey"] = append(p.finds["GetDriverUploadByKey"], store.Upload{
		ID: uuid.New(), TenantID: by.TenantID, DriverID: by.UserID, Kind: kind, StorageKey: key, ContentType: contentType,
		SizeBytes: 7, Md5: digestOf([]byte(kind)), StoredAt: stored,
	})
	p.stored[key] = kind
	return domain.Named{Key: key}
}

func TestRecordUploaded(t *testing.T) {
	p, driver := onTheWay()
	said := p.delivery(t)
	said.Signature, said.Photos = "", nil
	signature := p.uploaded(driver, domain.KindSignature, nil)
	signature.TakenAt, signature.Lat, signature.Lng = new(now.Add(-time.Hour)), new(8.54), new(39.27)
	said.SignatureFile = &signature
	if err := p.proofs().Record(t.Context(), driver, said); err != nil {
		t.Fatal(err)
	}
	// It was put straight into storage, which is now known.
	if len(p.gave["MarkUploadStored"]) != 1 || p.gave["GetDriverUploadByKey"][0][2] != signature.Key {
		t.Errorf("asked %v", p.gave)
	}
	picture := p.gave["AddPicture"][0]
	if picture[4] != signature.Key || *picture[6].(*int64) != 7 || !picture[8].(*time.Time).Equal(now.Add(-time.Hour)) ||
		*picture[9].(*float64) != 8.54 || *picture[10].(*float64) != 39.27 {
		t.Errorf("kept as %v", picture)
	}

	// When and where it was taken are left out when they can't be so.
	signature.TakenAt, signature.Lat = new(now.Add(time.Minute)), new(98.54)
	if err := p.proofs().Record(t.Context(), driver, said); err != nil {
		t.Fatal(err)
	}
	if picture := p.gave["AddPicture"][1]; picture[8].(*time.Time) != nil || picture[9].(*float64) != nil {
		t.Errorf("kept as %v", picture)
	}
}

func TestRecordUploadedRefused(t *testing.T) {
	named := &domain.Named{Key: "a/key"}
	for name, c := range map[string]struct {
		change func(p *played, by identity.Actor, said *domain.Recorded)
		want   string
	}{
		"inline as well": {func(_ *played, _ identity.Actor, said *domain.Recorded) { said.Photos = []string{"data:"} }, "Send a delivery's files by key or inline, not both."},
		"signed inline":  {func(_ *played, _ identity.Actor, said *domain.Recorded) { said.Signature = "data:" }, "Send a delivery's files by key or inline, not both."},
		"no signature": {func(_ *played, _ identity.Actor, said *domain.Recorded) {
			said.SignatureFile, said.PhotoFiles = nil, []domain.Named{*named}
		}, "The recipient's signature is required."},
		"too many photos": {func(_ *played, _ identity.Actor, said *domain.Recorded) {
			said.PhotoFiles = slices.Repeat([]domain.Named{*named}, domain.MaxPhotos+1)
		}, "A delivery has at most 3 photos."},
		"another's": {func(p *played, _ identity.Actor, _ *domain.Recorded) { p.finds["GetDriverUploadByKey"] = nil }, "No such signature was uploaded by you."},
		"a photo of it": {func(p *played, by identity.Actor, _ *domain.Recorded) {
			p.finds["GetDriverUploadByKey"] = nil
			p.uploaded(by, domain.KindPhoto, &now)
		}, "No such signature was uploaded by you."},
		"a signature as a photo": {func(_ *played, _ identity.Actor, said *domain.Recorded) {
			said.PhotoFiles = []domain.Named{*named}
		}, "No such photo was uploaded by you."},
		"on its way":    {func(p *played, _ identity.Actor, _ *domain.Recorded) { clear(p.stored) }, "The photos haven't reached the server yet. They will be sent again."},
		"unknown":       {func(p *played, _ identity.Actor, _ *domain.Recorded) { p.fails["GetDriverUploadByKey"] = errDown }, ""},
		"storage down":  {func(p *played, _ identity.Actor, _ *domain.Recorded) { p.fails["Download"] = errDown }, ""},
		"storage slow":  {func(p *played, _ identity.Actor, _ *domain.Recorded) { p.fails["Close"] = errDown }, ""},
		"not marked":    {func(p *played, _ identity.Actor, _ *domain.Recorded) { p.fails["MarkUploadStored"] = errDown }, ""},
		"not committed": {func(p *played, _ identity.Actor, _ *domain.Recorded) { p.fails["Commit"] = errDown }, ""},
	} {
		p, driver := onTheWay()
		said := p.delivery(t)
		said.Signature, said.Photos = "", nil
		said.SignatureFile = new(p.uploaded(driver, domain.KindSignature, nil))
		c.change(p, driver, &said)
		had := len(p.stored)
		err := p.proofs().Record(t.Context(), driver, said)
		if c.want == "" && !errors.Is(err, errDown) || c.want != "" && (err == nil || err.Error() != c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		// The app's own files stay: the delivery may be sent again.
		if p.committed || len(p.stored) != had {
			t.Errorf("%s: committed %v, with %d files of %d left", name, p.committed, len(p.stored), had)
		}
	}
}
