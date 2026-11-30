// Package subtests reports a subtest whose name doesn't start with "should ", so every subtest says
// what it holds, as a Laravel test's it('should …') does. A name it can't read is reported too.
package subtests

import (
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

var Analyzer = &analysis.Analyzer{
	Name: "subtests",
	Doc:  `reports a (*testing.T).Run whose name doesn't start with "should ", or can't be read`,
	Run:  run,
}

func runsSubtest(pass *analysis.Pass, call *ast.CallExpr) bool {
	sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok || len(call.Args) != 2 {
		return false
	}
	fn, ok := pass.TypesInfo.Uses[sel.Sel].(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Path() != "testing" || fn.Name() != "Run" {
		return false
	}
	ptr, ok := fn.Signature().Recv().Type().(*types.Pointer)
	if !ok {
		return false
	}
	named, ok := ptr.Elem().(*types.Named)

	return ok && named.Obj().Name() == "T"
}

func run(pass *analysis.Pass) (any, error) {
	if scope.Path(pass) == "" {
		return nil, nil
	}
	for _, f := range pass.Files {
		if !scope.IsTest(pass, f) {
			continue
		}
		walk(f, func(n ast.Node, outer []ast.Node) {
			call, ok := n.(*ast.CallExpr)
			if !ok || !runsSubtest(pass, call) {
				return
			}
			names, readable := subtestName(pass, call.Args[0], outer)
			if !readable {
				pass.Reportf(call.Pos(), "a subtest name the rule can't read: use a literal or a constant, one first, or a table's field")
			}
			for _, name := range names {
				if !strings.HasPrefix(name, "should ") {
					pass.Reportf(call.Pos(), "subtest %q doesn't start with \"should \"", name)
				}
			}
		})
	}

	return nil, nil
}

// subtestName gives the constant a name starts with, or, for a table's field, every value the
// table gives it. It is unreadable when neither holds.
func subtestName(pass *analysis.Pass, e ast.Expr, outer []ast.Node) ([]string, bool) {
	for {
		sum, ok := ast.Unparen(e).(*ast.BinaryExpr)
		if !ok || sum.Op != token.ADD {
			break
		}
		e = sum.X
	}
	if s, ok := stringConstant(pass, e); ok {
		return []string{s}, true
	}

	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return nil, false
	}
	row, ok := sel.X.(*ast.Ident)
	if !ok {
		return nil, false
	}
	table := rangedTable(row.Name, outer)
	if table == nil {
		return nil, false
	}

	return fieldValues(pass, table, sel.Sel.Name)
}

func stringConstant(pass *analysis.Pass, e ast.Expr) (string, bool) {
	v := pass.TypesInfo.Types[e].Value
	if v == nil || v.Kind() != constant.String {
		return "", false
	}

	return constant.StringVal(v), true
}

// rangedTable finds the composite literal a range over row walks, written in the range itself or
// assigned to a variable in an enclosing block.
func rangedTable(row string, outer []ast.Node) *ast.CompositeLit {
	for i := len(outer) - 1; i >= 0; i-- {
		loop, ok := outer[i].(*ast.RangeStmt)
		if !ok || !names(loop.Value, row) {
			continue
		}
		if lit, ok := loop.X.(*ast.CompositeLit); ok {
			return lit
		}
		variable, ok := loop.X.(*ast.Ident)
		if !ok {
			return nil
		}
		for j := i - 1; j >= 0; j-- {
			block, ok := outer[j].(*ast.BlockStmt)
			if !ok {
				continue
			}
			for _, stmt := range block.List {
				if lit := assigned(stmt, variable.Name); lit != nil {
					return lit
				}
			}
		}

		return nil
	}

	return nil
}

func names(e ast.Expr, name string) bool {
	id, ok := e.(*ast.Ident)

	return ok && id.Name == name
}

func assigned(stmt ast.Stmt, name string) *ast.CompositeLit {
	switch stmt := stmt.(type) {
	case *ast.AssignStmt:
		for i, lhs := range stmt.Lhs {
			if names(lhs, name) && i < len(stmt.Rhs) {
				lit, _ := stmt.Rhs[i].(*ast.CompositeLit)

				return lit
			}
		}
	case *ast.DeclStmt:
		decl, ok := stmt.Decl.(*ast.GenDecl)
		if !ok {
			return nil
		}
		for _, spec := range decl.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, n := range vs.Names {
				if n.Name == name && i < len(vs.Values) {
					lit, _ := vs.Values[i].(*ast.CompositeLit)

					return lit
				}
			}
		}
	}

	return nil
}

// fieldValues reads one field of every row of a table written as a slice of an unnamed struct.
func fieldValues(pass *analysis.Pass, table *ast.CompositeLit, field string) ([]string, bool) {
	slice, ok := table.Type.(*ast.ArrayType)
	if !ok {
		return nil, false
	}
	row, ok := slice.Elt.(*ast.StructType)
	if !ok {
		return nil, false
	}
	position, n := -1, 0
	for _, f := range row.Fields.List {
		for _, name := range f.Names {
			if name.Name == field {
				position = n
			}
			n++
		}
	}
	if position < 0 {
		return nil, false
	}

	var values []string
	for _, elt := range table.Elts {
		lit, ok := elt.(*ast.CompositeLit)
		if !ok {
			return nil, false
		}
		var value ast.Expr
		for i, e := range lit.Elts {
			if kv, ok := e.(*ast.KeyValueExpr); ok {
				if names(kv.Key, field) {
					value = kv.Value
				}
			} else if i == position {
				value = e
			}
		}
		if value == nil {
			return nil, false
		}
		name, readable := subtestName(pass, value, nil)
		if !readable || len(name) != 1 {
			return nil, false
		}
		values = append(values, name[0])
	}

	return values, true
}

// walk visits every node with the nodes that enclose it, outermost first.
func walk(root ast.Node, visit func(n ast.Node, outer []ast.Node)) {
	var outer []ast.Node
	ast.Inspect(root, func(n ast.Node) bool {
		if n == nil {
			outer = outer[:len(outer)-1]

			return false
		}
		visit(n, outer)
		outer = append(outer, n)

		return true
	})
}
