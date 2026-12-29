package web

import (
	"io"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/kiflet/backend/internal/service"
)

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
		notFound(w, r)
		return
	}
	rc, ct, err := s.svc.Media.Open(r.Context(), key)
	if err != nil {
		if service.IsNotFound(err) {
			notFound(w, r)
			return
		}
		s.apiError(w, r, err)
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
