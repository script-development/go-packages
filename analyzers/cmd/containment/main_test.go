package main

import (
	"errors"
	"go/ast"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

// With this set, the test binary is containment itself, so the tests can run it as a command.
const asCommand = "CONTAINMENT_TEST_AS_COMMAND"

func TestMain(m *testing.M) {
	if os.Getenv(asCommand) == "1" {
		main()
	}
	os.Exit(m.Run())
}

// tree stands in for a setting whose paths cover their subpackages.
type tree []string

func (t *tree) String() string     { return strings.Join(*t, ",") }
func (t *tree) Set(v string) error { *t = strings.Split(v, ","); return nil }
func (t *tree) Paths() []string    { return *t }
func (t *tree) Subtrees() bool     { return true }

// single stands in for a setting of one path.
type single string

func (s *single) String() string     { return string(*s) }
func (s *single) Set(v string) error { *s = single(v); return nil }
func (s *single) Subtrees() bool     { return false }
func (s *single) Paths() []string {
	if *s == "" {
		return nil
	}

	return []string{string(*s)}
}

func rule(exact scope.Packages, below tree, one single) []*analysis.Analyzer {
	a := &analysis.Analyzer{Name: "fake"}
	a.Flags.Var(&exact, "allow", "")
	a.Flags.Var(&below, "below", "")
	a.Flags.Var(&one, "one", "")

	return []*analysis.Analyzer{a}
}

func listing(pkgs ...string) lister {
	return func(string) (string, []string, error) { return "/src/app", pkgs, nil }
}

func TestCheckPaths(t *testing.T) {
	pkgs := listing("example.test/app/internal/store", "example.test/app/internal/web/api")

	cases := []struct {
		name  string
		exact scope.Packages
		below tree
		want  string
	}{
		{"should pass when every exact and subtree path names a package", scope.Packages{"example.test/app/internal/store"}, tree{"example.test/app/internal/web"}, ""},
		{"should name the flag and the path that match no package", scope.Packages{"example.test/app/internal/stor"}, nil, "-fake.allow names example.test/app/internal/stor, which matches no package of the module at /src/app"},
		{"should not let an exact path cover its subpackages", scope.Packages{"example.test/app/internal/web"}, nil, "-fake.allow names example.test/app/internal/web,"},
		{"should not let a subtree path cover a sibling that shares its prefix", nil, tree{"example.test/app/internal/sto"}, "-fake.below names example.test/app/internal/sto,"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkPaths(rule(c.exact, c.below, ""), pkgs)
			if c.want == "" {
				if err != nil {
					t.Errorf("checkPaths = %v, want nil", err)
				}

				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("checkPaths = %v, want it to hold %q", err, c.want)
			}
		})
	}
}

func TestCheckPathsListing(t *testing.T) {
	set := rule(scope.Packages{"example.test/app/internal/store"}, nil, "")

	t.Run("should fail when the lister fails", func(t *testing.T) {
		failing := func(string) (string, []string, error) { return "", nil, errors.New("go list broke") }
		if err := checkPaths(set, failing); err == nil || !strings.Contains(err.Error(), "go list broke") {
			t.Errorf("checkPaths = %v, want the lister's error", err)
		}
	})

	t.Run("should fail when the lister lists nothing", func(t *testing.T) {
		if err := checkPaths(set, listing()); err == nil || !strings.Contains(err.Error(), "named no package") {
			t.Errorf("checkPaths = %v, want an error for the empty list", err)
		}
	})

	t.Run("should not list when no path is set", func(t *testing.T) {
		unset := rule(nil, nil, "")
		listed := func(string) (string, []string, error) { return "", nil, errors.New("listed with no path set") }
		if err := checkPaths(unset, listed); err != nil {
			t.Errorf("checkPaths = %v, want nil", err)
		}
	})
}

func TestGoList(t *testing.T) {
	t.Run("should list the whole module from a directory inside it", func(t *testing.T) {
		root, pkgs, err := goList(filepath.Join("testdata", "app", "internal", "config"))
		if err != nil {
			t.Fatal(err)
		}
		if filepath.Base(root) != "app" || !slices.Equal(pkgs, []string{"example.test/app/internal/config", "example.test/app/internal/store"}) {
			t.Errorf("goList = %s, %q", root, pkgs)
		}
	})

	t.Run("should fail outside any module", func(t *testing.T) {
		t.Setenv("GOWORK", "off")
		if _, pkgs, err := goList(t.TempDir()); err == nil {
			t.Errorf("goList = %q, want an error", pkgs)
		}
	})
}

func TestContainment(t *testing.T) {
	app, err := filepath.Abs(filepath.Join("testdata", "app"))
	if err != nil {
		t.Fatal(err)
	}
	const (
		allowed = "-environment.allow=example.test/app/internal/config"
		typo    = "-transactions.allow=example.test/app/internal/stor"
		want    = "-transactions.allow names example.test/app/internal/stor, which matches no package"
	)

	run := func(name string, args ...string) (string, error) {
		return command(app, nil, name, args...)
	}

	t.Run("should pass when every path names a package of the module, in view or not", func(t *testing.T) {
		if out, err := run(os.Args[0], "-layers=false", allowed, "-transactions.allow=example.test/app/internal/store", "./internal/config"); err != nil {
			t.Errorf("containment: %v\n%s", err, out)
		}
	})

	t.Run("should fail and name the flag and the path that match no package", func(t *testing.T) {
		out, err := run(os.Args[0], "-layers=false", allowed, typo, "./...")
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("containment: %v\n%s\nwant a failure holding %q", err, out, want)
		}
	})

	t.Run("should fail under go vet -vettool, and again from its cache", func(t *testing.T) {
		cache := []string{"GOCACHE=" + t.TempDir()}
		for _, round := range []string{"cold", "cached"} {
			out, err := command(app, cache, "go", "vet", "-vettool="+os.Args[0], "-layers=false", allowed, typo, "./...")
			if err == nil || !strings.Contains(out, want) {
				t.Errorf("go vet, %s: %v\n%s\nwant a failure holding %q", round, err, out, want)
			}
		}
	})
}

func command(dir string, env []string, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), asCommand+"=1", "GOWORK=off"), env...)
	out, err := cmd.CombinedOutput()

	return string(out), err
}

func TestGuard(t *testing.T) {
	failing := func(string) (string, []string, error) { return "", nil, errors.New("go list broke") }
	guarded := func(runs *int) *analysis.Analyzer {
		a := rule(scope.Packages{"example.test/app/internal/store"}, nil, "")[0]
		a.Run = func(*analysis.Pass) (any, error) { *runs++; return nil, nil }
		guard([]*analysis.Analyzer{a}, failing)

		return a
	}

	t.Run("should report the failure once, at the package clause, and still run the rule", func(t *testing.T) {
		var runs int
		a := guarded(&runs)
		file := &ast.File{Package: 7, Name: ast.NewIdent("store")}
		var found []analysis.Diagnostic
		pass := &analysis.Pass{Files: []*ast.File{file}, Report: func(d analysis.Diagnostic) { found = append(found, d) }}
		for range 2 {
			if _, err := a.Run(pass); err != nil {
				t.Fatalf("Run = %v, want the failure as a diagnostic", err)
			}
		}
		if len(found) != 1 || found[0].Pos != file.Package || !strings.Contains(found[0].Message, "go list broke") {
			t.Errorf("diagnostics = %+v, want one at the package clause naming the lister's error", found)
		}
		if runs != 2 {
			t.Errorf("the rule ran %d times, want 2", runs)
		}
	})

	t.Run("should return the failure for a package with no files", func(t *testing.T) {
		var runs int
		if _, err := guarded(&runs).Run(&analysis.Pass{}); err == nil || !strings.Contains(err.Error(), "go list broke") {
			t.Errorf("Run = %v, want the lister's error", err)
		}
	})
}
