// Package modules_test checks the modules' boundaries
// (docs/architecture.md, section 4; docs/migration.md, section 5).
package modules_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/kiflet/backend/"

// TestModulesKeepToTheirBoundaries: a module's packages may import the
// platform packages (internal/platform, pkg), their own module's packages
// and other modules' root packages, which are their interfaces, and
// nothing else of this repository: not another module's app or store, and
// not the code the modules are being moved out of (internal/service,
// internal/db, internal/model, internal/web, internal/app). Nor may it
// import pgxpool, whose connections see every company's rows: a module's
// are a database.Conn, or a database.Pool. Only a module's http package
// knows of the API: its types, and what its operations share
// (internal/http).
func TestModulesKeepToTheirBoundaries(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	modules := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		modules++
		name := e.Name()
		err := filepath.WalkDir(name, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			pkg := filepath.ToSlash(filepath.Dir(path))
			for _, imp := range f.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				if !allowed(pkg, p) {
					t.Errorf("%s imports %s", filepath.Join("internal/modules", path), p)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if modules == 0 {
		t.Fatal("no modules found")
	}
}

// allowed says whether a package, named by its folder here, may import path.
func allowed(pkg, path string) bool {
	name, layer, _ := strings.Cut(pkg, "/")
	if path == "github.com/jackc/pgx/v5/pgxpool" {
		return false
	}
	rest, ours := strings.CutPrefix(path, module)
	if !ours {
		return true // the standard library and third parties
	}
	switch {
	case rest == "internal/http", rest == "internal/platform/api":
		return layer == "http"
	case strings.HasPrefix(rest, "internal/platform/"), strings.HasPrefix(rest, "pkg/"):
		return true
	case rest == "internal/modules/"+name, strings.HasPrefix(rest, "internal/modules/"+name+"/"):
		return true
	}
	other, isModule := strings.CutPrefix(rest, "internal/modules/")
	return isModule && !strings.Contains(other, "/")
}

func TestAllowed(t *testing.T) {
	for _, tt := range []struct {
		pkg, path string
		want      bool
	}{
		{"audit/http", module + "internal/http", true},
		{"audit/http", module + "internal/platform/api", true},
		{"audit/http", module + "internal/service", false},
		{"audit/app", module + "internal/http", false},
		{"audit/domain", module + "internal/platform/api", false},
	} {
		if got := allowed(tt.pkg, tt.path); got != tt.want {
			t.Errorf("%s importing %s: %v, want %v", tt.pkg, tt.path, got, tt.want)
		}
	}
	for path, want := range map[string]bool{
		"context":                               true,
		"github.com/jackc/pgx/v5":               true,
		"github.com/jackc/pgx/v5/pgxpool":       false,
		module + "internal/platform/database":   true,
		module + "pkg/metrics":                  true,
		module + "internal/modules/audit":       true,
		module + "internal/modules/audit/store": true,
		module + "internal/modules/tenancy":     true,
		module + "internal/modules/tenancy/app": false,
		module + "internal/db":                  false,
		module + "internal/service":             false,
		module + "internal/model":               false,
	} {
		if got := allowed("audit", path); got != want {
			t.Errorf("audit importing %s: %v, want %v", path, got, want)
		}
	}
}
