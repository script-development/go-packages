// Package httptimeouts reports an outbound HTTP request that can wait for good: an http.Client
// built without a positive Timeout, and any use of net/http's default client, which has none. A zero
// client counts wherever one is made by value: by var, new, make, or an array or slice literal that
// leaves an element out, as a Client, an array of them, or a type defined over either. It follows no
// values, so a zero client read from a missing map key or a closed channel, a named result, or a type
// parameter's zero value goes unseen. A Timeout assigned later counts only when a plain assignment
// sets it to a constant that isn't positive: a compound assignment or a value the compiler can't fold is
// taken as given.
package httptimeouts

import (
	"go/ast"
	"go/constant"
	"go/token"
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

// isClient reports net/http's Client, through an alias or a type defined over it.
func isClient(t types.Type) bool {
	st, ok := t.Underlying().(*types.Struct)
	if !ok || st.NumFields() == 0 {
		return false
	}
	pkg := st.Field(0).Pkg()
	if pkg.Path() != "net/http" {
		return false
	}
	client, ok := pkg.Scope().Lookup("Client").(*types.TypeName)

	return ok && types.Identical(st, client.Type().Underlying())
}

// holdsClient reports a type whose zero value holds a Client by value: a Client, or an array of one.
// A struct is judged where it declares the field.
func holdsClient(t types.Type) bool {
	if isClient(t) {
		return true
	}
	arr, ok := t.Underlying().(*types.Array)

	return ok && arr.Len() > 0 && holdsClient(arr.Elem())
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
				if t := pass.TypesInfo.TypeOf(n); isClient(t) {
					checkTimeout(pass, n)
				} else if leavesZero(pass, n, t) {
					pass.Reportf(n.Pos(), "a zero http.Client has no Timeout")
				}
			case *ast.CallExpr:
				b, ok := pass.TypesInfo.Uses[calleeIdent(n.Fun)].(*types.Builtin)
				switch {
				case !ok || len(n.Args) == 0:
				case b.Name() == "new" && !pass.TypesInfo.Types[n.Args[0]].IsType():
					// new(value) copies a value, which is judged where it is built.
				case b.Name() == "new" && isClient(pass.TypesInfo.TypeOf(n.Args[0])):
					pass.Reportf(n.Pos(), "new(http.Client) has no Timeout")
				case b.Name() == "new" && holdsClient(pass.TypesInfo.TypeOf(n.Args[0])),
					b.Name() == "make" && makesClients(pass, n):
					pass.Reportf(n.Pos(), "a zero http.Client has no Timeout")
				}
			case *ast.ValueSpec:
				if len(n.Values) == 0 {
					for _, name := range n.Names {
						if obj := pass.TypesInfo.Defs[name]; obj != nil && holdsClient(obj.Type()) {
							pass.Reportf(n.Pos(), "a zero http.Client has no Timeout")

							break
						}
					}
				}
			case *ast.AssignStmt:
				if n.Tok != token.ASSIGN || len(n.Lhs) != len(n.Rhs) {
					break
				}
				for i, lhs := range n.Lhs {
					if isTimeoutField(pass, lhs) && nonPositive(pass, n.Rhs[i]) {
						pass.Reportf(n.Rhs[i].Pos(), "an http.Client Timeout set to a value that isn't positive")
					}
				}
			case *ast.StructType:
				for _, field := range n.Fields.List {
					if holdsClient(pass.TypesInfo.TypeOf(field.Type)) {
						pass.Reportf(field.Pos(), "a struct holds a zero http.Client, which has no Timeout")
					}
				}
			}

			return true
		})
	}

	return nil, nil
}

// makesClients reports a make of a slice of clients with a length or a capacity that may not be zero.
// The capacity counts too: slicing up to it hands out the zero clients without an append.
func makesClients(pass *analysis.Pass, call *ast.CallExpr) bool {
	slice, ok := pass.TypesInfo.TypeOf(call.Args[0]).Underlying().(*types.Slice)
	if !ok || !holdsClient(slice.Elem()) {
		return false
	}
	for _, size := range call.Args[1:] {
		if v := pass.TypesInfo.Types[size].Value; v == nil || constant.Sign(v) != 0 {
			return true
		}
	}

	return false
}

func leavesZero(pass *analysis.Pass, lit *ast.CompositeLit, t types.Type) bool {
	var length int64
	switch u := t.Underlying().(type) {
	case *types.Array:
		if !holdsClient(u.Elem()) {
			return false
		}
		length = u.Len()
	case *types.Slice:
		if !holdsClient(u.Elem()) {
			return false
		}
	default:
		return false
	}

	set := map[int64]bool{}
	var i int64
	for _, elt := range lit.Elts {
		if kv, ok := elt.(*ast.KeyValueExpr); ok {
			if v, ok := constant.Int64Val(pass.TypesInfo.Types[kv.Key].Value); ok {
				i = v
			}
		}
		set[i] = true
		i++
		length = max(length, i)
	}

	return int64(len(set)) < length
}

// isTimeoutField reports a selector whose field is net/http's Client.Timeout, through a defined type,
// an alias or an embedded Client.
func isTimeoutField(pass *analysis.Pass, e ast.Expr) bool {
	sel, ok := ast.Unparen(e).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	s, ok := pass.TypesInfo.Selections[sel]
	if !ok || s.Obj().Pkg().Path() != "net/http" {
		return false
	}
	client, ok := s.Obj().Pkg().Scope().Lookup("Client").(*types.TypeName)
	if !ok {
		return false
	}
	timeout, _, _ := types.LookupFieldOrMethod(client.Type(), false, nil, "Timeout")

	return s.Obj() == timeout
}

func nonPositive(pass *analysis.Pass, e ast.Expr) bool {
	v := pass.TypesInfo.Types[e].Value

	return v != nil && constant.Sign(v) <= 0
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
	if nonPositive(pass, timeout) {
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
