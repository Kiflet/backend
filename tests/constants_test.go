package tests

import (
	"encoding/json"
	"errors"
	"fmt"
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
	"sync"
	"testing"
)

// module is this repository's, and what its packages' paths start with.
const module = "github.com/kiflet/backend/"

// constantsOf are the values of a type of strings that the code of internal uses, each
// with a place that has it, but for those of the package that declares the type. The
// compiler knows them however they are written: in a struct, as an argument, or in a
// variable.
func constantsOf(t *testing.T, declaredIn, name string) map[string]string {
	t.Helper()
	code, err := typed()
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]string{}
	for _, c := range code {
		if c.pkg != module+declaredIn && c.typ == module+declaredIn+"."+name && c.value != "" {
			used[c.value] = c.at
		}
	}
	return used
}

// typedConstant is a constant string in the code, of a type that this repository
// declares.
type typedConstant struct{ pkg, typ, value, at string }

// goPackage is what go list says of a package.
type goPackage struct {
	ImportPath, Dir, Export string
	GoFiles                 []string
}

// typed are the constants in the code of internal. The packages are read once,
// whichever tests ask.
var typed = sync.OnceValues(func() ([]typedConstant, error) {
	list := exec.Command("go", "list", "-export", "-deps", "-json=ImportPath,Dir,Export,GoFiles", "./internal/...")
	list.Dir, list.Stderr = "..", os.Stderr
	out, err := list.Output()
	if err != nil {
		return nil, fmt.Errorf("go list: %w", err)
	}
	compiled := map[string]string{} // what each package exports, for those that import it
	var ours []goPackage
	for d := json.NewDecoder(strings.NewReader(string(out))); ; {
		var p goPackage
		if err := d.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("what go list says: %w", err)
		}
		compiled[p.ImportPath] = p.Export
		if strings.HasPrefix(p.ImportPath, module) {
			ours = append(ours, p)
		}
	}

	files := token.NewFileSet()
	check := types.Config{Importer: importer.ForCompiler(files, "gc", func(path string) (io.ReadCloser, error) {
		return os.Open(compiled[path])
	})}
	var found []typedConstant
	for _, p := range ours {
		in, err := constantsIn(p, files, check)
		if err != nil {
			return nil, err
		}
		found = append(found, in...)
	}
	return found, nil
})

// constantsIn are the constants in one package.
func constantsIn(p goPackage, files *token.FileSet, check types.Config) ([]typedConstant, error) {
	var parsed []*ast.File
	for _, name := range p.GoFiles {
		f, err := parser.ParseFile(files, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		parsed = append(parsed, f)
	}
	info := types.Info{Types: map[ast.Expr]types.TypeAndValue{}}
	if _, err := check.Check(p.ImportPath, files, parsed, &info); err != nil {
		return nil, err
	}
	var found []typedConstant
	for e, is := range info.Types {
		if is.Value == nil || is.Value.Kind() != constant.String {
			continue
		}
		if typ := types.Unalias(is.Type).String(); strings.HasPrefix(typ, module) {
			found = append(found, typedConstant{
				pkg: p.ImportPath, typ: typ, value: constant.StringVal(is.Value), at: files.Position(e.Pos()).String(),
			})
		}
	}
	return found, nil
}
