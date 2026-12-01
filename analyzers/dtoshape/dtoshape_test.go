package dtoshape

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
	"golang.org/x/tools/go/analysis/checker"
	"golang.org/x/tools/go/packages"

	"github.com/script-development/go-packages/analyzers/actionshape"
	"github.com/script-development/go-packages/analyzers/internal/scope"
)

const orchard = "example.test/orchard/internal/"

var settings = map[string]string{
	"actions": orchard + "steps",
	"inputs":  orchard + "baskets",
	"results": orchard + "yields",
	"forbid":  orchard + "ledger," + orchard + "web",
	"rawjson": orchard + "baskets.Seed.Payload," + orchard + "baskets.Seed.Batch," + orchard + "baskets.Sack.Stale," + orchard + "baskets.Sack.Mixed," + orchard + "baskets.Sack.Gone," + orchard + "baskets.Sack.Envelope," + orchard + "baskets.Sack.Pair," + orchard + "baskets.Seed.Boxed," + orchard + "baskets.Hush.Size," + orchard + "tally.Note.Extra",
}

func setFlag(t *testing.T, a *analysis.Analyzer, name, value string) {
	t.Helper()
	old := a.Flags.Lookup(name).Value.String()
	if err := a.Flags.Set(name, value); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Flags.Set(name, old) })
}

func setFlags(t *testing.T, values map[string]string) {
	t.Helper()
	for name, value := range values {
		setFlag(t, Analyzer, name, value)
	}
}

func testdata(t *testing.T, elem ...string) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join(append([]string{"testdata"}, elem...)...))
	if err != nil {
		t.Fatal(err)
	}

	return dir
}

func TestDTOShape(t *testing.T) {
	setFlags(t, settings)
	analysistest.Run(t, testdata(t), Analyzer, "./...")
}

func settingsFrom(values map[string]string) Settings {
	split := func(name string) []string { return strings.Split(values[name], ",") }

	return Settings{Actions: split("actions"), Inputs: split("inputs"), Results: split("results"), Forbid: split("forbid"), RawJSON: split("rawjson")}
}

func TestDTOShapeNew(t *testing.T) {
	a, err := New(settingsFrom(settings))
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, testdata(t), a, "./...")
}

func TestDTOShapePassesACleanModule(t *testing.T) {
	const grove = "example.test/grove/internal/"
	setFlags(t, map[string]string{
		"actions": grove + "acts",
		"inputs":  grove + "forms",
		"results": grove + "answers",
		"forbid":  grove + "store",
		"rawjson": grove + "forms.Upload.Body",
	})
	analysistest.Run(t, testdata(t, "clean"), Analyzer, "./...")
}

func TestDTOShapeNeedsItsSettings(t *testing.T) {
	for _, name := range []string{"actions", "inputs", "results", "forbid"} {
		for _, blank := range []string{"", " , "} {
			t.Run("should fail the run with "+name+" set to "+strconv.Quote(blank), func(t *testing.T) {
				values := maps.Clone(settings)
				values[name] = blank
				setFlags(t, values)
				got := reported(t)
				if len(got) != 1 || !strings.Contains(got[0], `"`+name+`" is empty`) {
					t.Fatalf("Run reported %q, want one diagnostic naming the empty setting", got)
				}
				if _, newErr := New(settingsFrom(values)); newErr == nil || newErr.Error() != got[0] {
					t.Errorf("New: got %v, want %v", newErr, got[0])
				}
			})
		}
	}
}

func TestFields(t *testing.T) {
	t.Run("should take fields and list their packages once each", func(t *testing.T) {
		var f Fields
		if err := f.Set(" example.test/m/in.A.B , ,example.test/m/in.A.C,gopkg.example.test/m.v2/in.D.e"); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(f, Fields{"example.test/m/in.A.B", "example.test/m/in.A.C", "gopkg.example.test/m.v2/in.D.e"}) {
			t.Errorf("Set left %q", f)
		}
		if !slices.Equal(f.Paths(), []string{"example.test/m/in", "gopkg.example.test/m.v2/in"}) || f.Subtrees() {
			t.Errorf("Paths() = %q, Subtrees() = %v", f.Paths(), f.Subtrees())
		}
	})

	for _, refused := range []string{"Seed.Payload", "example.test/m/in.Payload", "example.test/m/in.Seed.", "example.test/m/in..Payload", "example.test/m/.Seed.Payload", ".Seed.Payload", "example.test/m/in.Seed.Pay-load"} {
		t.Run("should refuse "+refused, func(t *testing.T) {
			f := Fields{"example.test/m/in.A.B"}
			if err := f.Set("example.test/m/in.A.C," + refused); err == nil || !strings.Contains(err.Error(), "isn't importpath.Type.Field") {
				t.Errorf("Set = %v, want it refused", err)
			}
			if !slices.Equal(f, Fields{"example.test/m/in.A.B"}) {
				t.Errorf("a refused value changed the fields to %q", f)
			}
			if _, err := New(Settings{Actions: []string{"a"}, Inputs: []string{"b"}, Results: []string{"c"}, Forbid: []string{"d"}, RawJSON: Fields{refused}}); err == nil {
				t.Error("New took it")
			}
		})
	}
}

// TestExecuteJudgedOnce runs actionshape and dtoshape together: actionshape owns an Execute's
// parameters, so dtoshape judges its input only when they are (context.Context, input).
func TestExecuteJudgedOnce(t *testing.T) {
	setFlags(t, settings)
	setFlag(t, actionshape.Analyzer, "packages", settings["actions"])
	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadAllSyntax, Dir: testdata(t)}, "./internal/steps")
	if err != nil {
		t.Fatal(err)
	}
	graph, err := checker.Analyze([]*analysis.Analyzer{actionshape.Analyzer, Analyzer}, pkgs, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for act := range graph.All() {
		if act.Err != nil {
			t.Fatalf("%s on %s: %v", act.Analyzer.Name, act.Package.PkgPath, act.Err)
		}
		for _, d := range act.Diagnostics {
			action, _, _ := strings.Cut(strings.TrimPrefix(d.Message, "action "), ".")
			action, _, _ = strings.Cut(action, " ")
			got[action] = append(got[action], act.Analyzer.Name+": "+d.Message)
		}
	}
	for action, want := range map[string][]string{
		"Water": {"actionshape: Water.Execute's parameters must be (context.Context, input)"},
		"Spray": {"actionshape: Spray.Execute's parameters must be (context.Context, input)", "dtoshape: Spray.Execute returns (yields.Crop, int), and an action returns (R, error) or error"},
		"Glean": {"actionshape: Glean.Execute's parameters must be (context.Context, input)", "dtoshape: Glean.Execute returns *yields.Crop, and an action returns (R, error) or error"},
		"Plant": {"dtoshape: Plant.Execute takes *baskets.Seed, and an input is a struct type declared in an input package"},
		"Pick":  nil,
	} {
		if slices.Sort(got[action]); !slices.Equal(got[action], want) {
			t.Errorf("%s: reported %q, want %q", action, got[action], want)
		}
	}
}

func TestRawMessageWithAndWithoutJSONv2(t *testing.T) {
	bytes := types.NewSlice(types.Typ[types.Byte])
	named := func(path, name string) types.Type {
		return types.NewNamed(types.NewTypeName(token.NoPos, types.NewPackage(path, filepath.Base(path)), name, nil), bytes, nil)
	}
	value := named("encoding/json/jsontext", "Value")
	for _, c := range []struct {
		name string
		t    types.Type
		want bool
	}{
		{"should take json.RawMessage as a defined type, as without v2", named("encoding/json", "RawMessage"), true},
		{"should take json.RawMessage as an alias of jsontext.Value, as with v2", types.NewAlias(types.NewTypeName(token.NoPos, types.NewPackage("encoding/json", "json"), "RawMessage", nil), value), true},
		{"should take jsontext.Value", value, true},
		{"should leave a type of the same name elsewhere", named("example.test/m/json", "RawMessage"), false},
		{"should leave a []byte", bytes, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := isRawMessage(c.t); got != c.want {
				t.Errorf("isRawMessage(%s) = %v, want %v", c.t, got, c.want)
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
