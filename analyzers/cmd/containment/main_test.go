package main

import (
	"errors"
	"go/ast"
	"go/types"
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

type tree []string

func (t *tree) String() string     { return strings.Join(*t, ",") }
func (t *tree) Set(v string) error { *t = strings.Split(v, ","); return nil }
func (t *tree) Paths() []string    { return *t }
func (t *tree) Subtrees() bool     { return true }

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
		if err := checkPaths(set, listing()); err == nil || !strings.Contains(err.Error(), "found no package") {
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
	t.Setenv("GOWORK", "off")

	t.Run("should list the whole module from a directory inside it", func(t *testing.T) {
		root, pkgs, err := goList(filepath.Join("testdata", "app", "internal", "config"))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"example.test/app/internal/audition", "example.test/app/internal/config", "example.test/app/internal/store"}
		if filepath.Base(root) != "app" || !slices.Equal(pkgs, want) {
			t.Errorf("goList = %s, %q, want %q", root, pkgs, want)
		}
	})

	t.Run("should fail outside any module", func(t *testing.T) {
		if _, pkgs, err := goList(t.TempDir()); err == nil || !strings.Contains(err.Error(), "is in no module") {
			t.Errorf("goList = %q, %v, want it to say the directory is in no module", pkgs, err)
		}
	})

	t.Run("should fail the check on a module that holds no package", func(t *testing.T) {
		root := module(t, map[string]string{"go.mod": "module example.test/bare\n\ngo 1.27\n", "doc/README.md": "nothing\n"})
		set := rule(scope.Packages{"example.test/bare/doc"}, nil, "")
		err := checkPaths(set, func(string) (string, []string, error) { return goList(root) })
		if err == nil || !strings.Contains(err.Error(), "found no package") {
			t.Errorf("checkPaths = %v, want an error for the empty walk", err)
		}
	})

	t.Run("should fail on an unreadable directory", func(t *testing.T) {
		root := module(t, map[string]string{"go.mod": "module example.test/locked\n\ngo 1.27\n", "a/a.go": "package a\n", "locked/l.go": "package locked\n"})
		locked := filepath.Join(root, "locked")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(locked, 0o755) })
		if _, pkgs, err := goList(root); err == nil {
			t.Errorf("goList = %q, want an error", pkgs)
		}
	})

	t.Run("should fail on an unreadable Go file", func(t *testing.T) {
		root := module(t, map[string]string{"go.mod": "module example.test/locked\n\ngo 1.27\n", "a/a.go": "package a\n"})
		if err := os.Chmod(filepath.Join(root, "a", "a.go"), 0); err != nil {
			t.Fatal(err)
		}
		if _, pkgs, err := goList(root); err == nil {
			t.Errorf("goList = %q, want an error", pkgs)
		}
	})

	t.Run("should fail on a root that isn't there", func(t *testing.T) {
		if pkgs, err := walk(filepath.Join(t.TempDir(), "gone"), "example.test/gone", nil); err == nil {
			t.Errorf("walk = %q, want an error", pkgs)
		}
	})
}

func TestWalk(t *testing.T) {
	t.Setenv("GOWORK", "off")
	const pkg = "package p\n"
	root := module(t, map[string]string{
		"go.mod":                        "module example.test/walk\n\ngo 1.27\n\nignore (\n\t./internal/skip\n\tgen\n)\n",
		"internal/plain/p.go":           pkg,
		"internal/tagged/p.go":          "//go:build audition\n\npackage p\n",
		"internal/generator/p.go":       "//go:build ignore\n\npackage main\n",
		"internal/onlytest/p_test.go":   "package p_test\n",
		"internal/generated/p.go":       pkg,
		"vendor/p.go":                   pkg,
		"vendor/below/p.go":             pkg,
		"internal/empty/README.md":      "no Go here\n",
		"internal/underscore/_p.go":     pkg,
		"internal/dotfile/.p.go":        pkg,
		"internal/noclause/p.go":        "no package clause\n",
		"internal/notgo/p.txt":          pkg,
		"internal/testdata/inside/p.go": pkg,
		"internal/_under/p.go":          pkg,
		"internal/.dot/p.go":            pkg,
		"nested/go.mod":                 "module example.test/nested\n\ngo 1.27\n",
		"nested/p.go":                   pkg,
		"internal/skip/p.go":            pkg,
		"other/internal/skip/p.go":      pkg,
		"tools/gen/p.go":                pkg,
	})
	if err := os.Symlink(filepath.Join(root, "internal", "tagged"), filepath.Join(root, "internal", "plain", "zlink")); err != nil {
		t.Fatal(err)
	}
	_, pkgs, err := goList(root)
	if err != nil {
		t.Fatal(err)
	}
	listed := func(string) (string, []string, error) { return root, pkgs, nil }

	cases := []struct {
		name string
		dir  string
		pass bool
	}{
		{"should pass on a package", "internal/plain", true},
		{"should pass on a package only a build tag admits", "internal/tagged", true},
		{"should pass on a package only go:build ignore holds", "internal/generator", true},
		{"should pass on a package of external tests only", "internal/onlytest", true},
		{"should pass on a package whose name holds a bare ignore entry", "internal/generated", true},
		{"should pass on the vendor directory itself", "vendor", true},
		{"should pass on a package a ./ ignore entry names only below another directory", "other/internal/skip", true},
		{"should fail on a directory with no Go files", "internal/empty", false},
		{"should fail on a directory holding only an underscore file", "internal/underscore", false},
		{"should fail on a directory holding only a dot file", "internal/dotfile", false},
		{"should fail on a directory whose Go file declares no package", "internal/noclause", false},
		{"should fail inside testdata", "internal/testdata/inside", false},
		{"should fail inside an underscore directory", "internal/_under", false},
		{"should fail inside a dot directory", "internal/.dot", false},
		{"should fail inside a nested module", "nested", false},
		{"should fail on a directory a ./ ignore entry names", "internal/skip", false},
		{"should fail on a directory a bare ignore entry names", "tools/gen", false},
		{"should fail below vendor", "vendor/below", false},
		{"should fail through a symlinked directory", "internal/plain/zlink", false},
		{"should fail on a directory whose package clause isn't in a .go file", "internal/notgo", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := checkPaths(rule(scope.Packages{"example.test/walk/" + c.dir}, nil, ""), listed)
			if c.pass && err != nil || !c.pass && err == nil {
				t.Errorf("checkPaths = %v, want pass %v; walked %q", err, c.pass, pkgs)
			}
		})
	}
}

func module(t *testing.T, files map[string]string) string {
	root := t.TempDir()
	for name, body := range files {
		file := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	return root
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
		if out, err := run(os.Args[0], "-layers=false", "-actionshape=false", "-dtoshape=false", "-intenum=false", "-rawsql=false", "-txonly=false", allowed, "-transactions.allow=example.test/app/internal/store", "./internal/config"); err != nil {
			t.Errorf("containment: %v\n%s", err, out)
		}
	})

	t.Run("should pass on a package only a build tag admits, with the tag under go vet and without it standalone", func(t *testing.T) {
		tagged := "-transactions.allow=example.test/app/internal/audition"
		if out, err := run(os.Args[0], "-layers=false", "-actionshape=false", "-dtoshape=false", "-intenum=false", "-rawsql=false", "-txonly=false", allowed, tagged, "./..."); err != nil {
			t.Errorf("containment: %v\n%s", err, out)
		}
		cache := []string{"GOCACHE=" + t.TempDir()}
		if out, err := command(app, cache, "go", "vet", "-tags=audition", "-vettool="+os.Args[0], "-layers=false", "-actionshape=false", "-dtoshape=false", "-intenum=false", "-rawsql=false", "-txonly=false", allowed, tagged, "./..."); err != nil {
			t.Errorf("go vet -tags=audition: %v\n%s", err, out)
		}
	})

	t.Run("should fail and name the flag and the path that match no package", func(t *testing.T) {
		out, err := run(os.Args[0], "-layers=false", "-actionshape=false", "-dtoshape=false", "-intenum=false", "-rawsql=false", "-txonly=false", allowed, typo, "./...")
		if err == nil || !strings.Contains(out, want) {
			t.Errorf("containment: %v\n%s\nwant a failure holding %q", err, out, want)
		}
	})

	t.Run("should fail under go vet -vettool, and again from its cache", func(t *testing.T) {
		cache := []string{"GOCACHE=" + t.TempDir()}
		for _, round := range []string{"cold", "cached"} {
			out, err := command(app, cache, "go", "vet", "-vettool="+os.Args[0], "-layers=false", "-actionshape=false", "-dtoshape=false", "-intenum=false", "-rawsql=false", "-txonly=false", allowed, typo, "./...")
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

	t.Run("should report the failure once, at a package clause and not a test main's, and still run the rule", func(t *testing.T) {
		var runs int
		a := guarded(&runs)
		file := &ast.File{Package: 7, Name: ast.NewIdent("store")}
		var found []analysis.Diagnostic
		report := func(d analysis.Diagnostic) { found = append(found, d) }
		testMain := &analysis.Pass{Pkg: types.NewPackage("example.test/app/internal/store.test", "main"), Files: []*ast.File{{Package: 3, Name: ast.NewIdent("main")}}, Report: report}
		pass := &analysis.Pass{Pkg: types.NewPackage("example.test/app/internal/store", "store"), Files: []*ast.File{file}, Report: report}
		for _, p := range []*analysis.Pass{testMain, pass, pass} {
			if _, err := a.Run(p); err != nil {
				t.Fatalf("Run = %v, want the failure as a diagnostic", err)
			}
		}
		if len(found) != 1 || found[0].Pos != file.Package || !strings.Contains(found[0].Message, "go list broke") {
			t.Errorf("diagnostics = %+v, want one at the package clause naming the lister's error, none on the test main", found)
		}
		if runs != 3 {
			t.Errorf("the rule ran %d times, want 3", runs)
		}
	})

	t.Run("should return the failure for a package with no files", func(t *testing.T) {
		var runs int
		if _, err := guarded(&runs).Run(&analysis.Pass{Pkg: types.NewPackage("example.test/app/internal/store", "store")}); err == nil || !strings.Contains(err.Error(), "go list broke") {
			t.Errorf("Run = %v, want the lister's error", err)
		}
	})
}
