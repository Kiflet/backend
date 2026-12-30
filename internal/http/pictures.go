package http

import (
	"io"
	"net/http"
)

// WritePicture answers with a picture of a delivery, and closes it. A browser may
// keep it for a day: a picture never changes.
func WritePicture(w http.ResponseWriter, contentType string, picture io.ReadCloser) error {
	defer picture.Close()
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Cache-Control", "private, max-age=86400")
	// Signatures were once drawn as SVG, which can carry a script: drawn, never run.
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	if _, err := io.Copy(w, picture); err != nil {
		return Unfinished(err)
	}
	return nil
}
