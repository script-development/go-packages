package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

// lister returns the root of the main module of dir and the import paths of all its packages.
type lister func(dir string) (root string, pkgs []string, err error)

// guard has the first rule to run in a process report checkPaths' failure. Under go vet each
// package runs in its own process, so each of them checks. It is a diagnostic, not an error,
// because go vet caches a package whose analysis returned an error as if it had passed.
func guard(analyzers []*analysis.Analyzer, list lister) {
	var once sync.Once
	for _, a := range analyzers {
		run := a.Run
		a.Run = func(pass *analysis.Pass) (any, error) {
			var err error
			if scope.Path(pass) != "" {
				once.Do(func() { err = checkPaths(analyzers, list) })
			}
			if err != nil {
				if len(pass.Files) == 0 {
					return nil, err
				}
				pass.Reportf(pass.Files[0].Package, "%v", err)
			}

			return run(pass)
		}
	}
}

func checkPaths(analyzers []*analysis.Analyzer, list lister) error {
	type setting struct {
		flag  string
		value scope.PathSetting
	}
	var settings []setting
	for _, a := range analyzers {
		a.Flags.VisitAll(func(f *flag.Flag) {
			if v, ok := f.Value.(scope.PathSetting); ok && len(v.Paths()) > 0 {
				settings = append(settings, setting{"-" + a.Name + "." + f.Name, v})
			}
		})
	}
	if len(settings) == 0 {
		return nil
	}

	root, pkgs, err := list(".")
	if err != nil {
		return fmt.Errorf("containment: listing the module's packages to check the path settings: %w", err)
	}
	if len(pkgs) == 0 {
		return fmt.Errorf("containment: found no package in the module at %s, so the path settings can't be checked", root)
	}

	var unmatched []string
	for _, s := range settings {
		for _, path := range s.value.Paths() {
			if !matches(path, s.value.Subtrees(), pkgs) {
				unmatched = append(unmatched, fmt.Sprintf("%s names %s, which matches no package of the module at %s", s.flag, path, root))
			}
		}
	}
	if len(unmatched) > 0 {
		return errors.New("containment: " + strings.Join(unmatched, "; "))
	}

	return nil
}

func matches(path string, subtree bool, pkgs []string) bool {
	for _, pkg := range pkgs {
		if pkg == path || subtree && strings.HasPrefix(pkg, path+"/") {
			return true
		}
	}

	return false
}

func goList(dir string) (string, []string, error) {
	gomod, err := goCommand(dir, "env", "GOMOD")
	if err != nil {
		return "", nil, err
	}
	if gomod = strings.TrimSpace(gomod); gomod == "" || gomod == os.DevNull {
		return "", nil, fmt.Errorf("%s is in no module", dir)
	}

	root := filepath.Dir(gomod)
	out, err := goCommand(root, "mod", "edit", "-json")
	if err != nil {
		return root, nil, err
	}
	var mod struct {
		Module struct{ Path string }
		Ignore []struct{ Path string }
	}
	if err := json.Unmarshal([]byte(out), &mod); err != nil {
		return root, nil, fmt.Errorf("go mod edit -json in %s: %w", root, err)
	}
	var ignore []string
	for _, i := range mod.Ignore {
		ignore = append(ignore, i.Path)
	}
	pkgs, err := walk(root, mod.Module.Path, ignore)

	return root, pkgs, err
}

// walk lists the packages of the module at root by a policy that holds whatever the build
// settings, and so differs from go list's set on purpose: a package is a directory holding a .go
// file that declares a package, build constraints aside. It skips what cmd/go's matchPackages, in
// cmd/go/internal/modload/search.go, skips for ./...: testdata, directories starting with . or _,
// what is below vendor, nested modules, go.mod's ignore directives and symlinked directories.
func walk(root, module string, ignore []string) ([]string, error) {
	var pkgs []string
	err := filepath.WalkDir(root, func(dir string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if dir != root {
			if name := d.Name(); strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || ignored(rel, ignore) {
				return filepath.SkipDir
			}
			if info, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil && !info.IsDir() {
				return filepath.SkipDir
			}
		}

		holds, err := holdsPackage(dir)
		if err != nil {
			return err
		}
		if holds {
			pkgs = append(pkgs, path.Join(module, rel))
		}
		if dir != root && d.Name() == "vendor" {
			return filepath.SkipDir
		}

		return nil
	})

	return pkgs, err
}

func holdsPackage(dir string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasPrefix(name, "_") || strings.HasPrefix(name, ".") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return false, err
		}
		if _, err := parser.ParseFile(token.NewFileSet(), name, src, parser.PackageClauseOnly); err == nil {
			return true, nil
		}
	}

	return false, nil
}

// ignored applies go.mod's ignore directives: one starting with ./ covers that directory of the
// module, and any other covers every directory of that name or path.
func ignored(rel string, ignore []string) bool {
	dir := "/" + rel + "/"
	for _, pattern := range ignore {
		relative, isRelative := strings.CutPrefix(pattern, "./")
		pattern = "/" + strings.Trim(relative, "/") + "/"
		if isRelative && strings.HasPrefix(dir, pattern) || !isRelative && strings.Contains(dir, pattern) {
			return true
		}
	}

	return false
}

func goCommand(dir string, args ...string) (string, error) {
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go %s in %s: %w: %s", strings.Join(args, " "), dir, err, strings.TrimSpace(stderr.String()))
	}

	return string(out), nil
}
