package tests

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/constant"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	audit "github.com/kiflet/backend/internal/modules/audit/domain"
)

// TestEveryAuditedActionHasWords: whatever the code writes in the audit log has words
// there, and so is among the actions that the operator filters by. One without would
// be read as its code.
func TestEveryAuditedActionHasWords(t *testing.T) {
	has := map[audit.Action]bool{}
	for _, a := range audit.Actions() {
		has[a] = true
	}
	written := writtenActions(t)
	if len(written) < 40 {
		t.Fatalf("found only %d actions in the code: %v", len(written), written)
	}
	for action, where := range written {
		if !has[action] {
			t.Errorf("%s: %q has no words in internal/modules/audit/domain/actions.go", where, action)
		}
	}
}

// goPackage is what go list says of a package.
type goPackage struct {
	ImportPath, Dir, Export string
	GoFiles                 []string
}

// writtenActions are the constants of the type audit.Action in the code of internal,
// each with a place that has it. The compiler knows them however they are written: in
// an entry, as an argument, or in a variable.
func writtenActions(t *testing.T) map[audit.Action]string {
	t.Helper()
	const module = "github.com/kiflet/backend/"
	const domain = module + "internal/modules/audit/domain"
	list := exec.CommandContext(t.Context(), "go", "list", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles", "./internal/...")
	list.Dir, list.Stderr = "..", os.Stderr
	out, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}
	compiled := map[string]string{} // what each package exports, for those that import it
	var ours []goPackage
	for d := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p goPackage
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		compiled[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, module) && p.ImportPath != domain {
			ours = append(ours, p)
		}
	}

	files := token.NewFileSet()
	check := types.Config{Importer: importer.ForCompiler(files, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(compiled[path])
	})}
	written := map[audit.Action]string{}
	for _, p := range ours {
		var parsed []*ast.File
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(files, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatal(err)
			}
			parsed = append(parsed, f)
		}
		info := types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
		if _, err := check.Check(p.ImportPath, files, parsed, &info); err != nil {
			t.Fatal(err)
		}
		for e, is := range info.Types {
			if is.Value == nil || is.Value.Kind() != constant.String || types.Unalias(is.Type).String() != domain+".Action" {
				continue
			}
			if action := constant.StringVal(is.Value); action != "" {
				written[audit.Action(action)] = files.Position(e.Pos()).String()
			}
		}
	}
	return written
}
