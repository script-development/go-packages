// Package intenum reports an enum, a type with constants of its own, that isn't an integer, and an
// enum constant without a value written out, in the packages a module names and their subpackages.
// Generated files and test files are left alone.
package intenum

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

type Settings struct {
	Packages scope.Tree `json:"packages"`
}

var Analyzer = &analysis.Analyzer{
	Name: "intenum",
	Doc:  "reports an enum that isn't an integer, and an enum constant whose value is implicit or computed from iota",
	Run: func(pass *analysis.Pass) (any, error) {
		if err := flagged.check(); err != nil {
			return nil, unset.Report(pass, err)
		}

		return flagged.run(pass)
	},
}

var (
	flagged Settings
	unset   = new(scope.Unset)
)

func init() {
	Analyzer.Flags.Var(&flagged.Packages, "packages", "comma-separated import paths of the packages whose enums are judged; each covers its subpackages too")
}

// New builds the rule from settings decoded elsewhere than its flags.
func New(s Settings) (*analysis.Analyzer, error) {
	if err := scope.Reset(&s.Packages); err != nil {
		return nil, fmt.Errorf("intenum: packages: %w", err)
	}
	if err := s.check(); err != nil {
		return nil, err
	}

	return &analysis.Analyzer{Name: Analyzer.Name, Doc: Analyzer.Doc, Run: s.run}, nil
}

func (s Settings) check() error {
	if len(s.Packages) == 0 {
		return errors.New(`intenum: "packages" is empty: name the import paths of the packages whose enums are judged`)
	}

	return nil
}

func (s Settings) run(pass *analysis.Pass) (any, error) {
	path := scope.Path(pass)
	if path == "" || !s.Packages.Covers(path) {
		return nil, nil
	}
	reported := map[*types.Named]bool{}
	for _, f := range pass.Files {
		if ast.IsGenerated(f) || scope.IsTest(pass, f) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if gen, ok := n.(*ast.GenDecl); ok && gen.Tok == token.CONST {
				check(pass, gen, reported)
			}

			return true
		})
	}

	return nil, nil
}

func check(pass *analysis.Pass, gen *ast.GenDecl, reported map[*types.Named]bool) {
	for _, spec := range gen.Specs {
		vs := spec.(*ast.ValueSpec)
		for i, name := range vs.Names {
			named := enumOf(pass, name)
			if named == nil {
				continue
			}
			if !reported[named] && !isInteger(named) {
				reported[named] = true
				pass.Reportf(named.Obj().Pos(), "enum %s is over %s: an enum's type is an integer", named.Obj().Name(), named.Underlying())
			}
			switch {
			case len(vs.Values) == 0:
				pass.Reportf(name.Pos(), "enum constant %s takes its value from the one above: give it its own", name.Name)
			case i < len(vs.Values) && usesIota(pass, vs.Values[i]):
				pass.Reportf(name.Pos(), "enum constant %s is computed from iota: write its value", name.Name)
			}
		}
	}
}

func enumOf(pass *analysis.Pass, name *ast.Ident) *types.Named {
	c, ok := pass.TypesInfo.Defs[name].(*types.Const)
	if !ok {
		return nil
	}
	named, ok := c.Type().(*types.Named)
	if !ok || named.Obj().Pkg() != pass.Pkg {
		return nil
	}

	return named
}

func isInteger(named *types.Named) bool {
	basic, ok := named.Underlying().(*types.Basic)

	return ok && basic.Info()&types.IsInteger != 0
}

func usesIota(pass *analysis.Pass, e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && pass.TypesInfo.Uses[id] == types.Universe.Lookup("iota") {
			found = true
		}

		return !found
	})

	return found
}
