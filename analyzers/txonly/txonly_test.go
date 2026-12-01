package txonly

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

const (
	writes = "example.test/orchard/internal/ledger/writes"
	vault  = "example.test/orchard/internal/vault"
)

func setFlag(t *testing.T, name, value string) {
	t.Helper()
	old := Analyzer.Flags.Lookup(name).Value.String()
	if err := Analyzer.Flags.Set(name, value); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Analyzer.Flags.Set(name, old) })
}

func testdata(t *testing.T, elem ...string) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(append([]string{"testdata"}, elem...)...))
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestTxOnly(t *testing.T) {
	setFlag(t, "package", writes)
	setFlag(t, "allow", vault)
	analysistest.Run(t, testdata(t), Analyzer, "./...")
}

func TestTxOnlyNew(t *testing.T) {
	a, err := New(Settings{Package: writes, Allow: []string{vault}})
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata(t), a, "./...")
}

func TestTxOnlyReadsTheNamesItIsGiven(t *testing.T) {
	const store, keeper = "example.test/grove/internal/store", "example.test/grove/internal/unused"
	t.Run("should read them from its flags", func(t *testing.T) {
		setFlag(t, "package", store)
		setFlag(t, "allow", keeper)
		setFlag(t, "dbtx", "Handle")
		setFlag(t, "queries", "Store")
		setFlag(t, "new", "Open")
		analysistest.Run(t, testdata(t, "renamed"), Analyzer, "./...")
	})
	t.Run("should read them from its settings", func(t *testing.T) {
		a, err := New(Settings{Package: store, Allow: []string{keeper}, DBTX: "Handle", Queries: "Store", New: "Open"})
		if err != nil {
			t.Fatal(err)
		}
		analysistest.Run(t, testdata(t, "renamed"), a, "./...")
	})
}

func TestTxOnlyNeedsItsSettings(t *testing.T) {
	for _, c := range []struct{ name, pkg, allow, want string }{
		{"should fail the run with no package", "", vault, `"package" is empty`},
		{"should fail the run with a blank package", "  ", vault, `"package" is empty`},
		{"should fail the run with no allow list", writes, "", `"allow" is empty`},
		{"should fail the run with a blank allow list", writes, " , ", `"allow" is empty`},
	} {
		t.Run(c.name, func(t *testing.T) {
			setFlag(t, "package", c.pkg)
			setFlag(t, "allow", c.allow)
			got := reported(t)
			if len(got) != 1 || !strings.Contains(got[0], c.want) {
				t.Fatalf("Run reported %q, want one diagnostic naming the empty setting", got)
			}
			if _, newErr := New(Settings{Package: scope.Package(c.pkg), Allow: strings.Split(c.allow, ",")}); newErr == nil || newErr.Error() != got[0] {
				t.Errorf("New: got %v, want %v", newErr, got[0])
			}
		})
	}
}

func TestTxOnlyTakesOnePackage(t *testing.T) {
	const list = writes + "," + vault
	flagErr := Analyzer.Flags.Set("package", list)
	_, newErr := New(Settings{Package: list, Allow: []string{vault}})
	if flagErr == nil || newErr == nil {
		t.Fatalf("a list was taken as the package: flag %v, New %v", flagErr, newErr)
	}
	if !strings.Contains(newErr.Error(), flagErr.Error()) {
		t.Errorf("New refused it with %q, the flag with %q", newErr, flagErr)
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
