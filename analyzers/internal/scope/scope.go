// Package scope holds what the analyzers share: which package a pass is, whether a file is a test,
// and a flag that lists packages.
package scope

import (
	"flag"
	"go/ast"
	"slices"
	"strings"

	"golang.org/x/tools/go/analysis"
)

// PathSetting is a flag that names import paths of the module's packages. cmd/containment fails a
// run when one of them matches no package, so every flag that names packages implements it.
type PathSetting interface {
	flag.Value
	Paths() []string
	// Subtrees reports whether each path also covers the packages below it.
	Subtrees() bool
}

// Packages is a comma-separated list of import paths, as a flag.
type Packages []string

func (p *Packages) String() string { return strings.Join(*p, ",") }

func (p *Packages) Set(value string) error {
	*p = nil
	for _, path := range strings.Split(value, ",") {
		if path = strings.TrimSpace(path); path != "" {
			*p = append(*p, path)
		}
	}

	return nil
}

func (p *Packages) Contains(path string) bool { return slices.Contains(*p, path) }

func (p *Packages) Paths() []string { return *p }

func (p *Packages) Subtrees() bool { return false }

// Path is the import path of the package a pass analyzes, with an external test package counted
// as the package it tests. It is "" for a test binary's generated main, which no rule judges.
func Path(pass *analysis.Pass) string {
	path := pass.Pkg.Path()
	if pass.Pkg.Name() == "main" && strings.HasSuffix(path, ".test") {
		return ""
	}

	return strings.TrimSuffix(path, "_test")
}

func IsTest(pass *analysis.Pass, f *ast.File) bool {
	return strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go")
}
