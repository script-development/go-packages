package actionshape

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

const steps = "example.test/orchard/internal/steps"

func setFlag(t *testing.T, name, value string) {
	t.Helper()
	old := Analyzer.Flags.Lookup(name).Value.String()
	if err := Analyzer.Flags.Set(name, value); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Analyzer.Flags.Set(name, old) })
}

func testdata(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestActionShape(t *testing.T) {
	setFlag(t, "packages", steps)
	analysistest.Run(t, testdata(t), Analyzer, "./...")
}

func TestActionShapeNew(t *testing.T) {
	a, err := New(Settings{Packages: []string{steps}})
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata(t), a, "./...")
}

func TestActionShapeNeedsItsPackages(t *testing.T) {
	for _, c := range []struct{ name, value string }{
		{"should fail the run with no packages", ""},
		{"should fail the run with blank packages", " , "},
	} {
		t.Run(c.name, func(t *testing.T) {
			setFlag(t, "packages", c.value)
			got := reported(t)
			if len(got) != 1 || !strings.Contains(got[0], `"packages" is empty`) {
				t.Fatalf("Run reported %q, want one diagnostic naming the empty setting", got)
			}
			if _, newErr := New(Settings{Packages: strings.Split(c.value, ",")}); newErr == nil || newErr.Error() != got[0] {
				t.Errorf("New: got %v, want %v", newErr, got[0])
			}
		})
	}
}

func reported(t *testing.T) []string {
	t.Helper()
	unset = new(scope.Unset)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "a.go", "package a\n", 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	pass := &analysis.Pass{Pkg: types.NewPackage("example.test/orchard/a", "a"), Fset: fset, Files: []*ast.File{f}, Report: func(d analysis.Diagnostic) { got = append(got, d.Message) }}
	if _, err := Analyzer.Run(pass); err != nil {
		t.Fatalf("Run returned %v, want a diagnostic", err)
	}

	return got
}
