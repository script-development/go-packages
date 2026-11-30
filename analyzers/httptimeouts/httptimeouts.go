// Package httptimeouts reports an outbound HTTP request that can wait for good: an http.Client
// built without a positive Timeout, and any use of net/http's default client, which has none.
package httptimeouts

import (
	"go/ast"
	"go/constant"
	"go/types"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

var Analyzer = &analysis.Analyzer{
	Name: "httptimeouts",
	Doc:  "reports an http.Client without a positive Timeout, and every use of net/http's default client",
	Run:  run,
}

var defaultClient = map[string]bool{"DefaultClient": true, "Get": true, "Post": true, "Head": true, "PostForm": true}

func isClient(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok {
		return false
	}
	obj := named.Obj()

	return obj.Pkg() != nil && obj.Pkg().Path() == "net/http" && obj.Name() == "Client"
}

func run(pass *analysis.Pass) (any, error) {
	if scope.Path(pass) == "" {
		return nil, nil
	}
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.Ident:
				obj := pass.TypesInfo.Uses[n]
				if obj != nil && obj.Pkg() != nil && obj.Pkg().Path() == "net/http" && obj.Parent() == obj.Pkg().Scope() && defaultClient[obj.Name()] {
					pass.Reportf(n.Pos(), "http.%s uses the default client, which has no timeout", obj.Name())
				}
			case *ast.CompositeLit:
				if isClient(pass.TypesInfo.TypeOf(n)) {
					checkTimeout(pass, n)
				}
			case *ast.CallExpr:
				if b, ok := pass.TypesInfo.Uses[calleeIdent(n.Fun)].(*types.Builtin); ok && b.Name() == "new" && len(n.Args) == 1 && isClient(pass.TypesInfo.TypeOf(n.Args[0])) {
					pass.Reportf(n.Pos(), "new(http.Client) has no Timeout")
				}
			case *ast.ValueSpec:
				if len(n.Values) == 0 {
					for _, name := range n.Names {
						if obj := pass.TypesInfo.Defs[name]; obj != nil && isClient(obj.Type()) {
							pass.Reportf(n.Pos(), "a zero http.Client has no Timeout")

							break
						}
					}
				}
			case *ast.StructType:
				for _, field := range n.Fields.List {
					if isClient(pass.TypesInfo.TypeOf(field.Type)) {
						pass.Reportf(field.Pos(), "a struct holds a zero http.Client, which has no Timeout")
					}
				}
			}

			return true
		})
	}

	return nil, nil
}

func calleeIdent(e ast.Expr) *ast.Ident {
	id, _ := ast.Unparen(e).(*ast.Ident)

	return id
}

// checkTimeout reports a literal that sets no Timeout, or one whose constant value isn't positive.
// A Timeout the compiler can't fold is taken as given.
func checkTimeout(pass *analysis.Pass, lit *ast.CompositeLit) {
	var timeout ast.Expr
	for i, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "Timeout" {
				timeout = kv.Value
			}
		} else if field := clientField(pass, lit, i); field == "Timeout" {
			timeout = elt
		}
	}
	if timeout == nil {
		pass.Reportf(lit.Pos(), "an http.Client without a Timeout")

		return
	}
	if v := pass.TypesInfo.Types[timeout].Value; v != nil && constant.Sign(v) <= 0 {
		pass.Reportf(lit.Pos(), "an http.Client with a Timeout that isn't positive")
	}
}

func clientField(pass *analysis.Pass, lit *ast.CompositeLit, i int) string {
	st, ok := pass.TypesInfo.TypeOf(lit).Underlying().(*types.Struct)
	if !ok || i >= st.NumFields() {
		return ""
	}

	return st.Field(i).Name()
}
