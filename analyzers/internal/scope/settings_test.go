package scope

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"slices"
	"testing"

	"golang.org/x/tools/go/analysis"
)

var (
	_ PathSetting = (*Tree)(nil)
	_ PathSetting = (*Package)(nil)
)

func TestTreeCovers(t *testing.T) {
	var tree Tree
	if err := tree.Set(" example.test/m/internal/steps , ,example.test/m/cmd"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tree.Paths(), []string{"example.test/m/internal/steps", "example.test/m/cmd"}) || !tree.Subtrees() {
		t.Fatalf("Paths() = %q, Subtrees() = %v", tree.Paths(), tree.Subtrees())
	}
	for path, want := range map[string]bool{
		"example.test/m/internal/steps":        true,
		"example.test/m/internal/steps/nested": true,
		"example.test/m/cmd/tool":              true,
		"example.test/m/internal/stepsmore":    false,
		"example.test/m/internal":              false,
		"example.test/other/internal/steps":    false,
	} {
		if got := tree.Covers(path); got != want {
			t.Errorf("Covers(%q) = %v", path, got)
		}
	}
}

func TestPackage(t *testing.T) {
	var p Package
	if p.Paths() != nil || p.Subtrees() {
		t.Fatalf("an empty Package: Paths() = %q, Subtrees() = %v", p.Paths(), p.Subtrees())
	}
	if err := p.Set(" example.test/m/internal/store "); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Paths(), []string{"example.test/m/internal/store"}) {
		t.Fatalf("Paths() = %q", p.Paths())
	}
	if err := p.Set("example.test/m/a,example.test/m/b"); err == nil {
		t.Error("a list was taken as one package")
	}
	if p != "example.test/m/internal/store" {
		t.Errorf("a refused value changed the package to %q", p)
	}
}

func TestResetTrimsAsTheFlagDoes(t *testing.T) {
	decoded := Packages{" example.test/m/a", "", " "}
	if err := Reset(&decoded); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(decoded, Packages{"example.test/m/a"}) {
		t.Errorf("Reset left %q", decoded)
	}
	tree := Tree{"example.test/m/a ", "  "}
	if err := Reset(&tree); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(tree, Tree{"example.test/m/a"}) {
		t.Errorf("Reset left %q", tree)
	}
	pkg := Package("example.test/m/a,example.test/m/b")
	if err := Reset(&pkg); err == nil {
		t.Error("Reset took a list as one package")
	}
}

func TestUnsetReportsOnceAtThePackageClause(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "a.go", "// The package a.\n\npackage a\n", parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var got []analysis.Diagnostic
	report := func(d analysis.Diagnostic) { got = append(got, d) }
	empty := errors.New(`rule: "allow" is empty`)

	var u Unset
	testMain := &analysis.Pass{Pkg: types.NewPackage("example.test/m/a.test", "main"), Fset: fset, Files: []*ast.File{f}, Report: report}
	if err := u.Report(testMain, empty); err != nil || len(got) != 0 {
		t.Fatalf("at a test binary's main: returned %v, reported %v; want neither", err, got)
	}
	pass := &analysis.Pass{Pkg: types.NewPackage("example.test/m/a", "a"), Fset: fset, Files: []*ast.File{f}, Report: report}
	for range 2 {
		if err := u.Report(pass, empty); err != nil {
			t.Fatalf("Report returned %v, want a diagnostic", err)
		}
	}
	if len(got) != 1 || got[0].Message != empty.Error() || got[0].Pos != f.Package {
		t.Fatalf("reported %v, want one diagnostic at the package clause", got)
	}
	if err := u.Report(&analysis.Pass{}, empty); err != empty {
		t.Errorf("with no file to report at, Report returned %v, want the error", err)
	}
}
