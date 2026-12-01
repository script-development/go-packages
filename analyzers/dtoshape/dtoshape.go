// Package dtoshape holds an action's input and result to plain data. An action's Execute, in the
// packages a module names for actions, takes (context.Context, I) and returns (R, error) or error,
// with I a struct type declared in an input package and R one declared in a result package. No
// type declared in an input or result package holds an interface or a json.RawMessage, at any
// depth, but in a field the module names for raw JSON. Those packages import neither net/http nor
// database/sql, nor their subpackages, nor the module's action packages or the packages it forbids
// them. Test files are left alone.
package dtoshape

import (
	"flag"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/types/typeutil"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

type Settings struct {
	Actions scope.Tree `json:"actions"`
	Inputs  scope.Tree `json:"inputs"`
	Results scope.Tree `json:"results"`
	Forbid  scope.Tree `json:"forbid"`
	RawJSON Fields     `json:"rawjson"`
}

var Analyzer = &analysis.Analyzer{
	Name: "dtoshape",
	Doc:  "reports an action's Execute whose input or result isn't a struct declared in the input or result packages, a type declared there that holds an interface or json.RawMessage, and an import there of net/http, database/sql, or the module's action or forbidden packages",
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
	Analyzer.Flags.Var(&flagged.Actions, "actions", "comma-separated import paths of the packages that hold actions; each covers its subpackages too")
	Analyzer.Flags.Var(&flagged.Inputs, "inputs", "comma-separated import paths of the packages that declare actions' inputs; each covers its subpackages too")
	Analyzer.Flags.Var(&flagged.Results, "results", "comma-separated import paths of the packages that declare actions' results; each covers its subpackages too")
	Analyzer.Flags.Var(&flagged.Forbid, "forbid", "comma-separated import paths of the module's packages, such as its stores and web, that an input or result package may not import; each covers its subpackages too")
	Analyzer.Flags.Var(&flagged.RawJSON, "rawjson", "comma-separated fields, each as importpath.Type.Field, that may hold a json.RawMessage")
}

func New(s Settings) (*analysis.Analyzer, error) {
	for _, setting := range []struct {
		name  string
		value flag.Value
	}{
		{"actions", &s.Actions},
		{"inputs", &s.Inputs},
		{"results", &s.Results},
		{"forbid", &s.Forbid},
		{"rawjson", &s.RawJSON},
	} {
		if err := scope.Reset(setting.value); err != nil {
			return nil, fmt.Errorf("dtoshape: %s: %w", setting.name, err)
		}
	}
	if err := s.check(); err != nil {
		return nil, err
	}

	return &analysis.Analyzer{Name: Analyzer.Name, Doc: Analyzer.Doc, Run: s.run}, nil
}

func (s Settings) check() error {
	for _, required := range []struct {
		name string
		tree scope.Tree
		what string
	}{
		{"actions", s.Actions, "the packages that hold actions"},
		{"inputs", s.Inputs, "the packages that declare actions' inputs"},
		{"results", s.Results, "the packages that declare actions' results"},
		{"forbid", s.Forbid, "the module's packages, such as its stores and web, that an input or result package may not import"},
	} {
		if len(required.tree) == 0 {
			return fmt.Errorf("dtoshape: %q is empty: name the import paths of %s", required.name, required.what)
		}
	}

	return nil
}

// Fields is a comma-separated list of struct fields, each as importpath.Type.Field, as a flag.
type Fields []string

func (f *Fields) String() string { return strings.Join(*f, ",") }

func (f *Fields) Set(value string) error {
	var fields Fields
	for _, field := range strings.Split(value, ",") {
		if field = strings.TrimSpace(field); field == "" {
			continue
		}
		if _, _, _, ok := split(field); !ok {
			return fmt.Errorf("%q isn't importpath.Type.Field", field)
		}
		fields = append(fields, field)
	}
	*f = fields

	return nil
}

func (f *Fields) Paths() []string {
	var paths []string
	for _, field := range *f {
		if path, _, _, _ := split(field); !slices.Contains(paths, path) {
			paths = append(paths, path)
		}
	}

	return paths
}

func (f *Fields) Subtrees() bool { return false }

func split(field string) (path, typ, name string, ok bool) {
	dot := strings.LastIndex(field, ".")
	if dot < 0 {
		return "", "", "", false
	}
	path, name = field[:dot], field[dot+1:]
	dot = strings.LastIndex(path, ".")
	if dot < 0 {
		return "", "", "", false
	}
	path, typ = path[:dot], path[dot+1:]

	return path, typ, name, path != "" && !strings.HasSuffix(path, "/") && token.IsIdentifier(typ) && token.IsIdentifier(name)
}

func (s Settings) run(pass *analysis.Pass) (any, error) {
	path := scope.Path(pass)
	if path == "" {
		return nil, nil
	}
	var files []*ast.File
	for _, f := range pass.Files {
		if !scope.IsTest(pass, f) {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		return nil, nil
	}
	if s.Actions.Covers(path) {
		s.checkActions(pass, files)
	}
	dto := s.isDTO(path)
	if dto {
		s.checkImports(pass, files)
	}
	var specs []*ast.TypeSpec
	for _, f := range files {
		for _, decl := range f.Decls {
			if gen, ok := decl.(*ast.GenDecl); ok && gen.Tok == token.TYPE {
				for _, spec := range gen.Specs {
					specs = append(specs, spec.(*ast.TypeSpec))
				}
			}
		}
	}
	for _, field := range s.RawJSON {
		fieldPath, typ, name, _ := split(field)
		if fieldPath != path {
			continue
		}
		if !dto {
			pass.Reportf(files[0].Package, "dtoshape: rawjson names %s, which is in no input or result package", field)
		} else if !hasField(pass, specs, typ, name) {
			pass.Reportf(files[0].Package, "dtoshape: rawjson names %s, which matches no field", field)
		}
	}
	if dto {
		for _, spec := range specs {
			s.checkType(pass, spec)
		}
	}

	return nil, nil
}

func (s Settings) isDTO(path string) bool { return s.Inputs.Covers(path) || s.Results.Covers(path) }

func hasField(pass *analysis.Pass, specs []*ast.TypeSpec, typ, name string) bool {
	for _, spec := range specs {
		if spec.Name.Name != typ || spec.Assign.IsValid() {
			continue
		}
		if st, ok := pass.TypesInfo.Defs[spec.Name].Type().Underlying().(*types.Struct); ok {
			for field := range st.Fields() {
				if field.Name() == name {
					return true
				}
			}
		}
	}

	return false
}

func (s Settings) checkActions(pass *analysis.Pass, files []*ast.File) {
	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || fn.Name.Name != "Execute" {
				continue
			}
			sig := pass.TypesInfo.Defs[fn.Name].(*types.Func).Signature()
			recv := types.Unalias(sig.Recv().Type())
			if ptr, ok := recv.(*types.Pointer); ok {
				recv = types.Unalias(ptr.Elem())
			}
			named, ok := recv.(*types.Named)
			if !ok || !named.Obj().Exported() {
				continue
			}
			if _, ok := named.Underlying().(*types.Struct); !ok {
				continue
			}
			s.checkExecute(pass, fn.Name, named.Obj().Name(), sig)
		}
	}
}

// checkExecute leaves the parameters to actionshape unless they are (context.Context, X): then it
// judges X alone.
func (s Settings) checkExecute(pass *analysis.Pass, at *ast.Ident, action string, sig *types.Signature) {
	qualify := func(p *types.Package) string {
		if p == pass.Pkg {
			return ""
		}

		return p.Name()
	}
	if params := sig.Params(); params.Len() == 2 && isContext(params.At(0).Type()) {
		if in := params.At(1).Type(); !declaredStruct(in, s.Inputs) {
			pass.Reportf(at.Pos(), "%s.Execute takes %s, and an input is a struct type declared in an input package", action, types.TypeString(in, qualify))
		}
	}
	results := sig.Results()
	switch {
	case results.Len() == 1 && isError(results.At(0).Type()):
	case results.Len() == 2 && isError(results.At(1).Type()):
		if out := results.At(0).Type(); !declaredStruct(out, s.Results) {
			pass.Reportf(at.Pos(), "%s.Execute returns %s, and a result is a struct type declared in a result package", action, types.TypeString(out, qualify))
		}
	default:
		returns := types.TypeString(results, qualify)
		switch results.Len() {
		case 0:
			returns = "nothing"
		case 1:
			returns = types.TypeString(results.At(0).Type(), qualify)
		}
		pass.Reportf(at.Pos(), "%s.Execute returns %s, and an action returns (R, error) or error", action, returns)
	}
}

func declaredStruct(t types.Type, packages scope.Tree) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || !packages.Covers(named.Obj().Pkg().Path()) {
		return false
	}
	_, isStruct := named.Underlying().(*types.Struct)

	return isStruct
}

func isContext(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)

	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "context" && named.Obj().Name() == "Context"
}

func isError(t types.Type) bool { return types.Identical(t, types.Universe.Lookup("error").Type()) }

func (s Settings) checkImports(pass *analysis.Pass, files []*ast.File) {
	refused := scope.Tree{"net/http", "database/sql"}
	for _, f := range files {
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			if refused.Covers(path) || s.Actions.Covers(path) || s.Forbid.Covers(path) {
				pass.Reportf(spec.Path.Pos(), "%s imports %s, and an input or result package may not", pass.Pkg.Name(), path)
			}
		}
	}
}

func (s Settings) checkType(pass *analysis.Pass, spec *ast.TypeSpec) {
	if spec.Assign.IsValid() {
		return
	}
	named := pass.TypesInfo.Defs[spec.Name].Type().(*types.Named)
	name := named.Obj().Name()
	if named.TypeParams().Len() > 0 {
		pass.Reportf(spec.Name.Pos(), "%s is generic, so what it holds can't be judged: declare it with concrete types", name)
		return
	}
	if rhs, ok := types.Unalias(pass.TypesInfo.TypeOf(spec.Type)).(*types.Named); ok {
		if at, found := (&walker{s: s}).typeArgs(rhs, name); found != nil {
			s.reportFound(pass, spec.Name.Pos(), at, found)
		}
	}
	switch under := named.Underlying().(type) {
	case *types.Interface:
		pass.Reportf(spec.Name.Pos(), "%s is an interface, and an input or result type is concrete", name)
	case *types.Struct:
		for field := range under.Fields() {
			if !s.enters(field) {
				continue
			}
			pos := field.Pos()
			if field.Pkg() != pass.Pkg {
				pos = spec.Name.Pos()
			}
			selector := name + "." + field.Name()
			w := &walker{s: s, rawAllowed: slices.Contains(s.RawJSON, pass.Pkg.Path()+"."+selector)}
			if at, found := w.find(field.Type(), selector); found != nil {
				s.reportFound(pass, pos, at, found)
			} else if w.rawAllowed && !w.sawRaw {
				pass.Reportf(pos, "dtoshape: rawjson names %s.%s, which holds no json.RawMessage", pass.Pkg.Path(), selector)
			}
		}
	default:
		if at, found := (&walker{s: s}).find(under, name); found != nil {
			s.reportFound(pass, spec.Name.Pos(), at, found)
		}
	}
}

func (s Settings) reportFound(pass *analysis.Pass, pos token.Pos, at string, found types.Type) {
	if isRawMessage(found) {
		pass.Reportf(pos, "%s holds json.RawMessage, which only a field the rawjson setting names may", at)
		return
	}
	what := "any"
	if iface, ok := types.Unalias(found).(*types.Interface); !ok || !iface.Empty() {
		what = types.TypeString(types.Unalias(found), func(p *types.Package) string { return p.Name() })
	}
	pass.Reportf(pos, "%s holds %s: give it a concrete type", at, what)
}

type walker struct {
	s          Settings
	seen       typeutil.Map
	rawAllowed bool
	sawRaw     bool
}

// find returns the first interface or json.RawMessage that t holds, and where, a named type's type
// arguments included. A type declared in an input or result package is judged where it is
// declared, so of it only the type arguments are entered.
func (w *walker) find(t types.Type, at string) (string, types.Type) {
	t = types.Unalias(t)
	if isRawMessage(t) {
		if !w.rawAllowed {
			return at, t
		}
		w.sawRaw = true

		return "", nil
	}
	switch t := t.(type) {
	case *types.Interface:
		return at, t
	case *types.Named:
		if _, ok := t.Underlying().(*types.Interface); ok {
			return at, t
		}
		if t.Obj().Pkg() == nil || w.seen.At(t) != nil {
			return "", nil
		}
		w.seen.Set(t, true)
		if at, found := w.typeArgs(t, at); found != nil {
			return at, found
		}
		if w.s.isDTO(t.Obj().Pkg().Path()) {
			return "", nil
		}
		if st, ok := t.Underlying().(*types.Struct); ok {
			return w.fields(st, at)
		}

		return w.find(t.Underlying(), at)
	case *types.Pointer:
		return w.find(t.Elem(), at)
	case *types.Slice:
		return w.find(t.Elem(), at+"[i]")
	case *types.Array:
		return w.find(t.Elem(), at+"[i]")
	case *types.Map:
		if at, found := w.find(t.Key(), at+"[key]"); found != nil {
			return at, found
		}

		return w.find(t.Elem(), at+"[value]")
	case *types.Struct:
		if w.rawAllowed {
			// rawjson names a field, so its allowance stops at an anonymous struct's fields. They get
			// a walker of their own: a type this one has seen was seen under the allowance.
			return (&walker{s: w.s}).fields(t, at)
		}

		return w.fields(t, at)
	}

	return "", nil
}

func (w *walker) typeArgs(t *types.Named, at string) (string, types.Type) {
	for i := range t.TypeArgs().Len() {
		if at, found := w.find(t.TypeArgs().At(i), at+"["+t.Origin().TypeParams().At(i).Obj().Name()+"]"); found != nil {
			return at, found
		}
	}

	return "", nil
}

func (w *walker) fields(t *types.Struct, at string) (string, types.Type) {
	for field := range t.Fields() {
		if !w.s.enters(field) {
			continue
		}
		if at, found := w.find(field.Type(), at+"."+field.Name()); found != nil {
			return at, found
		}
	}

	return "", nil
}

// enters reports whether a struct's field is judged: any field declared in an input or result
// package, and of a field another package declares, what encoding/json sees.
func (s Settings) enters(field *types.Var) bool {
	return field.Exported() || field.Embedded() || field.Pkg() != nil && s.isDTO(field.Pkg().Path())
}

// isRawMessage reports json.RawMessage, which is jsontext.Value under encoding/json's v2.
func isRawMessage(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return false
	}
	path, name := named.Obj().Pkg().Path(), named.Obj().Name()

	return path == "encoding/json" && name == "RawMessage" || path == "encoding/json/jsontext" && name == "Value"
}
