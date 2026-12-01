package scope

import (
	"errors"
	"flag"
	"strings"
	"sync"

	"golang.org/x/tools/go/analysis"
)

// Tree is a comma-separated list of import paths, as a flag. A path covers its subpackages too.
type Tree []string

func (t *Tree) String() string { return strings.Join(*t, ",") }

func (t *Tree) Set(value string) error {
	*t = nil
	for _, path := range strings.Split(value, ",") {
		if path = strings.TrimSpace(path); path != "" {
			*t = append(*t, path)
		}
	}

	return nil
}

func (t *Tree) Covers(path string) bool {
	for _, root := range *t {
		if path == root || strings.HasPrefix(path, root+"/") {
			return true
		}
	}

	return false
}

func (t *Tree) Paths() []string { return *t }

func (t *Tree) Subtrees() bool { return true }

// Package is one import path, as a flag.
type Package string

func (p *Package) String() string { return string(*p) }

func (p *Package) Set(value string) error {
	value = strings.TrimSpace(value)
	if strings.Contains(value, ",") {
		return errors.New("takes one import path, not a list")
	}
	*p = Package(value)

	return nil
}

func (p *Package) Paths() []string {
	if *p == "" {
		return nil
	}

	return []string{string(*p)}
}

func (p *Package) Subtrees() bool { return false }

// Reset sets a setting from its own text, so a value decoded from JSON is trimmed, and refused,
// exactly as the same value given as a flag.
func Reset(v flag.Value) error { return v.Set(v.String()) }

// Unset fails a run whose required setting is empty. It reports the error at the package clause of
// the first file the rule sees, a test binary's generated main aside, once, instead of returning it:
// go vet caches a run whose analyzer returned an error, and replays it on the next run as one that
// found nothing.
type Unset struct{ once sync.Once }

func (u *Unset) Report(pass *analysis.Pass, err error) error {
	if len(pass.Files) == 0 {
		return err
	}
	if Path(pass) == "" {
		return nil
	}
	u.once.Do(func() { pass.Report(analysis.Diagnostic{Pos: pass.Files[0].Package, Message: err.Error()}) })

	return nil
}
