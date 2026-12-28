package web

import (
	"io"
	"mime"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/modules/shipments"
	"github.com/kiflet/backend/internal/service"
)

// serveDocument sends a document's file: disposition is inline, to be
// shown, or attachment, to be saved.
func serveDocument(w http.ResponseWriter, doc shipments.Document, rc io.Reader, disposition string) {
	w.Header().Set("Content-Type", doc.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(int(doc.SizeBytes)))
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": doc.Name}))
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// A PDF shown in the browser runs no script of its own.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; style-src 'unsafe-inline'; object-src 'self'; sandbox")
	_, _ = io.Copy(w, rc)
}

// mediaNumber is a proof's file in the path, {n}: 0 for the signature, then
// the photos; -1 when it isn't a number.
func mediaNumber(r *http.Request) int {
	n, err := strconv.Atoi(chi.URLParam(r, "n"))
	if err != nil {
		return -1
	}
	return n
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request, key string) {
	if key == "" {
		s.notFound(w, r)
		return
	}
	rc, ct, err := s.svc.Media.Open(r.Context(), key)
	if err != nil {
		if service.IsNotFound(err) {
			s.notFound(w, r)
			return
		}
		s.fail(w, r, err)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=86400")
	// SVG signatures are refused now, but ones stored before that are
	// still here: drawn, never executed.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	_, _ = io.Copy(w, rc)
}
