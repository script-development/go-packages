package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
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
			once.Do(func() { err = checkPaths(analyzers, list) })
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
		return fmt.Errorf("containment: go list named no package of the module at %s, so the path settings can't be checked", root)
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
	// Outside a module, go list -e ./... names the pattern itself as a package and succeeds.
	if gomod = strings.TrimSpace(gomod); gomod == "" || gomod == os.DevNull {
		return "", nil, fmt.Errorf("%s is in no module", dir)
	}

	root := filepath.Dir(gomod)
	out, err := goCommand(root, "list", "-e", "-f", "{{.ImportPath}}", "./...")
	if err != nil {
		return root, nil, err
	}

	return root, strings.Fields(out), nil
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
