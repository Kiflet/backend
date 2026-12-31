package server

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"os"
	"strings"
)

//go:embed static
var embedded embed.FS

// openAssets are the static files: those built in, or with reload those on the disk.
func openAssets(reload bool) (fs.FS, error) {
	var root fs.FS = embedded
	if reload {
		root = os.DirFS("internal/http/server")
	}
	return fs.Sub(root, "static")
}

// Version is the version that this server says it is, by its static files.
func Version(reload bool) (string, error) {
	assets, err := openAssets(reload)
	if err != nil {
		return "", err
	}
	return assetVersion(assets)
}

// assetVersion fingerprints the static files: the version a release says it is.
func assetVersion(fsys fs.FS) (string, error) {
	h := sha256.New()
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		h.Write([]byte(p))
		h.Write(b)
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:10], nil
}

// staticFiles serves what the driver app and the API's documentation load
// from /static, revalidated each time. The driver app's own files are
// driverapp.go's.
func (s *Server) staticFiles() http.Handler {
	files := http.FileServerFS(s.assets)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || strings.HasPrefix(r.URL.Path, "driver/") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

func favicon(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/static/icon.svg", http.StatusMovedPermanently)
}

func robots(w http.ResponseWriter, _ *http.Request) {
	say(w, "User-agent: *\nDisallow: /app/\nDisallow: /track/\nDisallow: /c/\nDisallow: /api/\n")
}
