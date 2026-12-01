package rawsql

import (
	"fmt"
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
	"golang.org/x/tools/go/analysis/checker"
	"golang.org/x/tools/go/packages"

	"github.com/script-development/go-packages/analyzers/transactions"
)

const (
	vault = "example.test/orchard/internal/vault"
	allow = vault + ",example.test/orchard/internal/probe,example.test/orchard/internal/fixtures"
)

func setFlag(t *testing.T, a *analysis.Analyzer, name, value string) {
	t.Helper()
	old := a.Flags.Lookup(name).Value.String()
	if err := a.Flags.Set(name, value); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Flags.Set(name, old) })
}

func testdata(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestRawSQL(t *testing.T) {
	setFlag(t, Analyzer, "allow", allow)
	analysistest.Run(t, testdata(t), Analyzer, "./...")
}

func TestRawSQLNew(t *testing.T) {
	a, err := New(Settings{Allow: strings.Split(allow, ",")})
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata(t), a, "./...")
}

func TestRawSQLNeedsItsAllowList(t *testing.T) {
	for _, c := range []struct{ name, value string }{
		{"should fail the run with no allow list", ""},
		{"should fail the run with a blank allow list", " , "},
	} {
		t.Run(c.name, func(t *testing.T) {
			setFlag(t, Analyzer, "allow", c.value)
			got := reported(t)
			if len(got) != 1 || !strings.Contains(got[0], `"allow" is empty`) {
				t.Fatalf("Run reported %q, want one diagnostic naming the empty setting", got)
			}
			if _, newErr := New(Settings{Allow: strings.Split(c.value, ",")}); newErr == nil || newErr.Error() != got[0] {
				t.Errorf("New: got %v, want %v", newErr, got[0])
			}
		})
	}
}

func TestTransactionsAloneJudgeABegin(t *testing.T) {
	const steps = "example.test/orchard/internal/steps"
	for _, c := range []struct {
		name, rawAllow, txAllow string
		inSteps                 int
	}{
		{"should report each Begin once", allow, vault, 1},
		{"should report a Begin in a package only rawsql allows", allow + "," + steps, vault, 1},
		{"should leave a Begin in a package only transactions allows", allow, vault + "," + steps, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			setFlag(t, Analyzer, "allow", c.rawAllow)
			setFlag(t, transactions.Analyzer, "allow", c.txAllow)
			reports, begins := beginReports(t)
			if len(begins) != 6 {
				t.Fatalf("found %d Begin and BeginTx calls in begin.go and vault.go, want the six planted", len(begins))
			}
			for at, inVault := range begins {
				want := c.inSteps
				if inVault {
					want = 0
				}
				if reports[at] != want {
					t.Errorf("%s: reported %d times, want %d", at, reports[at], want)
				}
			}
		})
	}
}

// beginReports runs rawsql and transactions together, and gives the diagnostics at each line, and
// each Begin and BeginTx in begin.go and vault.go, true for vault.go's.
func beginReports(t *testing.T) (map[string]int, map[string]bool) {
	t.Helper()
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadAllSyntax, Dir: testdata(t)}, "./...")
	if err != nil {
		t.Fatal(err)
	}
	graph, err := checker.Analyze([]*analysis.Analyzer{Analyzer, transactions.Analyzer}, pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	reports := map[string]int{}
	for act := range graph.All() {
		if act.Err != nil {
			t.Fatalf("%s on %s: %v", act.Analyzer.Name, act.Package.PkgPath, act.Err)
		}
		for _, d := range act.Diagnostics {
			reports[where(act.Package.Fset.Position(d.Pos))]++
		}
	}
	begins := map[string]bool{}
	for _, pkg := range pkgs {
		for _, f := range pkg.Syntax {
			name := filepath.Base(pkg.Fset.File(f.Pos()).Name())
			if name != "begin.go" && name != "vault.go" {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && (sel.Sel.Name == "Begin" || sel.Sel.Name == "BeginTx") {
					begins[where(pkg.Fset.Position(sel.Sel.Pos()))] = name == "vault.go"
				}

				return true
			})
		}
	}

	return reports, begins
}

func where(p token.Position) string { return fmt.Sprintf("%s:%d", filepath.Base(p.Filename), p.Line) }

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
