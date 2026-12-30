package app

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/pkg/storage"
)

// aPhoto is as much of a JPEG as says that it is one.
const aPhoto = "\xff\xd8\xff\xe0 a truck at the gate"

// expects is an upload of the photo, not in storage yet.
func (p *played) expects(tenantID uuid.UUID) store.Upload {
	row := store.Upload{
		ID: uuid.New(), TenantID: tenantID, Kind: domain.KindPhoto, StorageKey: "a/uploads/b/c.jpg",
		ContentType: "image/jpeg", SizeBytes: int64(len(aPhoto)), Md5: digestOf([]byte(aPhoto)),
	}
	p.finds["PrepareUpload"], p.finds["GetUpload"] = []any{row}, []any{row}
	return row
}

func TestPrepare(t *testing.T) {
	p, driver := onTheWay()
	row := p.expects(driver.TenantID)
	file := domain.File{Kind: row.Kind, Size: row.SizeBytes, MD5: row.Md5}
	got, err := p.uploads().Prepare(t.Context(), driver, []domain.File{file, file})
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	sum, err := hex.DecodeString(row.Md5)
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": "image/jpeg", "Content-MD5": base64.StdEncoding.EncodeToString(sum)}
	if first := got[0]; first.ID != row.ID || first.Key != row.StorageKey || first.Kind != row.Kind || first.Stored ||
		!first.ExpiresAt.Equal(now.Add(15*time.Minute)) || !maps.Equal(first.Headers, headers) ||
		!strings.HasPrefix(first.URL, "https://kiflet.example/api/v1/driver/uploads/"+row.ID.String()+"?token=") {
		t.Errorf("a ticket is %+v", first)
	}
	asked := p.gave["PrepareUpload"][0]
	key := asked[3].(string)
	if prefix := driver.TenantID.String() + "/uploads/" + driver.UserID.String() + "/"; !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, ".jpg") ||
		asked[0] != driver.TenantID || asked[1] != driver.UserID || asked[4] != "image/jpeg" || asked[5] != file.Size || asked[6] != file.MD5 {
		t.Errorf("recorded as %v", asked)
	}

	if _, err := p.uploads().Prepare(t.Context(), driver, nil); codeOf(err) != "validation_error" {
		t.Errorf("no files: %v", err)
	}
	row.Md5 = "not hex"
	p.finds["PrepareUpload"] = []any{row}
	if _, err := p.uploads().Prepare(t.Context(), driver, []domain.File{file}); err == nil {
		t.Error("a digest that can't be read was given a ticket")
	}
	p.fails["PrepareUpload"] = errDown
	if _, err := p.uploads().Prepare(t.Context(), driver, []domain.File{file}); !errors.Is(err, errDown) {
		t.Errorf("a lost connection is %v", err)
	}
}

// presigning is storage that takes uploads itself.
type presigning struct {
	*played
	asked storage.Put
}

func (s *presigning) PutURL(_ context.Context, key string, put storage.Put) (string, error) {
	s.asked = put
	return "https://files.example/" + key, s.fails["PutURL"]
}

func TestPreparePresigned(t *testing.T) {
	p, driver := onTheWay()
	row := p.expects(driver.TenantID)
	row.StoredAt = &now
	p.finds["PrepareUpload"] = []any{row}
	s := &presigning{played: p}
	uploads := NewUploads(UploadsDeps{DB: p, Files: s, Now: func() time.Time { return now }})
	files := []domain.File{{Kind: row.Kind, Size: row.SizeBytes, MD5: row.Md5}}
	got, err := uploads.Prepare(t.Context(), driver, files)
	if err != nil || got[0].URL != "https://files.example/"+row.StorageKey || !got[0].Stored {
		t.Fatalf("%+v, %v", got, err)
	}
	if s.asked.ContentType != "image/jpeg" || hex.EncodeToString(s.asked.MD5) != row.Md5 || s.asked.Expires != 15*time.Minute {
		t.Errorf("signed for %+v", s.asked)
	}
	p.fails["PutURL"] = errDown
	if _, err := uploads.Prepare(t.Context(), driver, files); !errors.Is(err, errDown) {
		t.Errorf("a failure to sign is %v", err)
	}
}

// linked is an upload with its token, as the driver's app sends it.
func (p *played) linked(t *testing.T, tenantID uuid.UUID) (store.Upload, Sent) {
	t.Helper()
	row := p.expects(tenantID)
	to, err := url.Parse(p.uploads().links.to(tenantID, row.ID, now.Add(time.Minute)))
	if err != nil {
		t.Fatal(err)
	}
	return row, Sent{
		ID: row.ID, Token: to.Query().Get("token"), ContentType: "image/jpeg; q=1", Body: strings.NewReader(aPhoto),
	}
}

func TestReceive(t *testing.T) {
	p, driver := onTheWay()
	row, sent := p.linked(t, driver.TenantID)
	if err := p.uploads().Receive(t.Context(), sent); err != nil || p.stored[row.StorageKey] != aPhoto {
		t.Errorf("stored %q, %v", p.stored, err)
	}
	if asked := p.gave["GetUpload"][0]; !slices.Equal(asked, []any{driver.TenantID, row.ID}) {
		t.Errorf("looked for %v", asked)
	}
	if marked := p.gave["MarkUploadStored"]; len(marked) != 1 || !slices.Equal(marked[0], []any{driver.TenantID, row.ID}) {
		t.Errorf("marked %v", marked)
	}
}

func TestReceiveRefused(t *testing.T) {
	const link, another = "This upload link isn't valid or has expired. Ask for a new one.",
		"The file isn't the one announced: its size or MD5 differs. Ask for a new link if it changed."
	for name, c := range map[string]struct {
		change func(p *played, sent *Sent)
		want   string
	}{
		"no token":          {func(_ *played, sent *Sent) { sent.Token = "" }, link},
		"half a token":      {func(_ *played, sent *Sent) { sent.Token = strings.Split(sent.Token, ".")[0] }, link},
		"another's token":   {func(_ *played, sent *Sent) { sent.ID = uuid.New() }, link},
		"another company's": {func(_ *played, sent *Sent) { sent.Token = uuid.NewString() + sent.Token[36:] }, link},
		"longer than given": {func(_ *played, sent *Sent) { sent.Token = strings.Replace(sent.Token, ".1", ".2", 1) }, link},
		"signed otherwise":  {func(_ *played, sent *Sent) { sent.Token += "0" }, link},
		"no such upload":    {func(p *played, _ *Sent) { p.finds["GetUpload"] = nil }, link},
		"another type":      {func(_ *played, sent *Sent) { sent.ContentType = "image/png" }, "Send it as image/jpeg."},
		"more than it":      {func(_ *played, sent *Sent) { sent.Body = strings.NewReader(aPhoto + "!") }, another},
		"less than it":      {func(_ *played, sent *Sent) { sent.Body = strings.NewReader(aPhoto[1:]) }, another},
		"another file":      {func(_ *played, sent *Sent) { sent.Body = strings.NewReader(strings.ToUpper(aPhoto)) }, another},
		"no photo": {func(p *played, sent *Sent) {
			row := p.finds["GetUpload"][0].(store.Upload)
			row.SizeBytes, row.Md5 = 5, digestOf([]byte("words"))
			p.finds["GetUpload"], sent.Body = []any{row}, strings.NewReader("words")
		}, "The file isn't a jpeg image."},
		"not found":  {func(p *played, _ *Sent) { p.fails["GetUpload"] = errDown }, ""},
		"cut off":    {func(_ *played, sent *Sent) { sent.Body = iotest.ErrReader(errDown) }, ""},
		"not stored": {func(p *played, _ *Sent) { p.fails["Upload "] = errDown }, ""},
		"not marked": {func(p *played, _ *Sent) { p.fails["MarkUploadStored"] = errDown }, ""},
	} {
		p, driver := onTheWay()
		_, sent := p.linked(t, driver.TenantID)
		c.change(p, &sent)
		err := p.uploads().Receive(t.Context(), sent)
		if c.want == "" && !errors.Is(err, errDown) || c.want != "" && (err == nil || err.Error() != c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if name != "not marked" && len(p.stored) != 0 {
			t.Errorf("%s: it was stored", name)
		}
	}
}

func TestLinkExpires(t *testing.T) {
	l := links{secret: []byte("a secret")}
	tenantID, id := uuid.New(), uuid.New()
	to, err := url.Parse(l.to(tenantID, id, now))
	if err != nil {
		t.Fatal(err)
	}
	token := to.Query().Get("token")
	if got, ok := l.company(token, id, now); !ok || got != tenantID {
		t.Errorf("until it expires it is %v's, %v", got, ok)
	}
	if _, ok := l.company(token, id, now.Add(time.Second)); ok {
		t.Error("it works once it has expired")
	}
	if _, ok := (links{secret: []byte("another")}).company(token, id, now); ok {
		t.Error("it works on another deployment")
	}
}

type key struct{ Key string }

func TestExpire(t *testing.T) {
	p, _ := onTheWay()
	p.stored = map[string]string{"old.jpg": "", "new.jpg": ""}
	p.finds["DeleteUnusedUploads"] = []any{key{"old.jpg"}, key{"never-sent.jpg"}}
	if n, err := p.uploads().Expire(t.Context()); err != nil || n != 2 || len(p.stored) != 1 {
		t.Errorf("%d, %v, with %v left", n, err, p.stored)
	}
	if before := p.gave["DeleteUnusedUploads"][0][0].(time.Time); !before.Equal(now.AddDate(0, 0, -30)) {
		t.Errorf("those from before %v", before)
	}
	p.stored["old.jpg"], p.fails["Delete"] = "", errDown
	if _, err := p.uploads().Expire(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("a file that can't be deleted: %v", err)
	}
	p.fails["DeleteUnusedUploads"] = io.ErrUnexpectedEOF
	if _, err := p.uploads().Expire(t.Context()); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a lost connection: %v", err)
	}
}

func TestTenantKeys(t *testing.T) {
	p, by := onTheWay()
	p.finds["ListTenantUploadKeys"] = []any{key{"a.jpg"}, key{"b.png"}}
	if keys, err := p.uploads().TenantKeys(t.Context(), p, by.TenantID); err != nil || !slices.Equal(keys, []string{"a.jpg", "b.png"}) {
		t.Errorf("%v, %v", keys, err)
	}
	p.fails["ListTenantUploadKeys"] = errDown
	if _, err := p.uploads().TenantKeys(t.Context(), p, by.TenantID); !errors.Is(err, errDown) {
		t.Errorf("a lost connection: %v", err)
	}
}
