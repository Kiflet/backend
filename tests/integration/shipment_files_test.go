//go:build integration

package integration

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/api"
)

// uploadDocument keeps a file with a load.
func (b *browser) uploadDocument(ref, name, kind string, content []byte) (doc api.ShipmentDocument) {
	b.e.t.Helper()
	query := url.Values{"name": {name}, "kind": {kind}}
	b.call(http.StatusCreated, "POST", shipmentsPath+"/"+ref+"/documents?"+query.Encode(), content, &doc)
	return doc
}

// export is the files of the ZIP with all the company's data.
func (b *browser) export() map[string][]byte {
	b.e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, b.e.srv.URL+"/api/v1/export", nil)
	res, err := b.c.Do(req)
	if err != nil {
		b.e.t.Fatal(err)
	}
	defer res.Body.Close()
	zipped, _ := io.ReadAll(res.Body)
	z, err := zip.NewReader(bytes.NewReader(zipped), int64(len(zipped)))
	if err != nil {
		b.e.t.Fatalf("the export isn't a ZIP: status %d, %v", res.StatusCode, err)
	}
	files := map[string][]byte{}
	for _, f := range z.File {
		rc, err := f.Open()
		if err != nil {
			b.e.t.Fatal(err)
		}
		files[f.Name], _ = io.ReadAll(rc)
		rc.Close()
	}
	return files
}

var pdf = []byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF\n")

// TestDocumentsExportedAndRemoved (FR-010, FR-041): a load's documents and
// charges go with the company's export, and the keeping period removes the
// documents, files and all, with the customer's other details.
func TestDocumentsExportedAndRemoved(t *testing.T) {
	e := newEnv(t)
	office := e.company("Paperwork Freight")
	id, tracking := office.book("Addis Ababa", "Adama", "")
	before := len(storedFiles(t, e.files))

	// The name is the file's own, wherever it lay on the sender's computer.
	doc := office.uploadDocument(id, `C:\scans\Customs declaration.pdf`, "customs", pdf)
	if doc.Name != "Customs declaration.pdf" || len(storedFiles(t, e.files)) != before+1 {
		t.Fatalf("stored: %+v", doc)
	}
	office.invalid("an empty file", "file", "POST", shipmentsPath+"/"+id+"/documents?kind=other", []byte{})
	office.call(http.StatusCreated, "POST", shipmentsPath+"/"+id+"/charges", fields{"description": "Freight", "amount_santim": 900000}, nil)

	files := office.export()
	inZip := "documents/" + tracking + "/1-Customs-declaration.pdf"
	if !bytes.Equal(files[inZip], pdf) || !strings.Contains(string(files["documents.csv"]), "Customs papers,Customs declaration.pdf") ||
		!strings.Contains(string(files["documents.csv"]), inZip) || !strings.Contains(string(files["charges.csv"]), tracking+",Freight,9000.00") {
		t.Errorf("the export's documents and charges:\n%s\n%s", files["documents.csv"], files["charges.csv"])
	}

	exec(t, `UPDATE shipments SET status = 'cancelled', status_changed_at = NOW() - INTERVAL '400 days', updated_at = NOW() - INTERVAL '400 days' WHERE id = $1`, id)
	if err := e.svc.Jobs.Retention(everyone); err != nil {
		t.Fatal(err)
	}
	if left := read[api.ShipmentDocuments](office, shipmentsPath+"/"+id+"/documents").Documents; len(left) != 0 || len(storedFiles(t, e.files)) != before {
		t.Errorf("after the keeping period: %d documents, %d files", len(left), len(storedFiles(t, e.files))-before)
	}
}
