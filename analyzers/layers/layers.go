// Package layers holds a module's packages to the layers its own table gives them. Every package of
// the module must be placed in a layer, and a package may import the module's own packages, and the
// packages outside it that the table places, only in its own layer or in a layer the table says it
// may import. No table is built in.
package layers

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/tools/go/analysis"

	"github.com/script-development/go-packages/analyzers/internal/scope"
)

var Analyzer = &analysis.Analyzer{
	Name: "layers",
	Doc:  "reports a package the layer table doesn't place, and an import of the module's own packages that its layer may not make",
	Run:  run,
}

var tablePath string

func init() {
	Analyzer.Flags.StringVar(&tablePath, "table", "", "the layer table: a JSON file with the module's path, each package's layer, and the layers each layer may import")
}

// Table is the layer table's file. Packages are named relative to Module, "." for the module's
// root package, or by their full import path when they are outside it: an import of a package
// placed that way is judged as one of the module's own, and an import of one not placed is free.
// May lists, for each layer, the other layers it may import.
type Table struct {
	Module   string              `json:"module"`
	Packages map[string]string   `json:"packages"`
	May      map[string][]string `json:"may"`
}

var (
	loadedMu sync.Mutex
	loaded   = map[string]*Table{}
)

func load(path string) (*Table, error) {
	if path == "" {
		return nil, errors.New("layers: no -layers.table was given")
	}
	loadedMu.Lock()
	defer loadedMu.Unlock()
	if t, ok := loaded[path]; ok {
		return t, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("layers: %w", err)
	}
	var t Table
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return nil, fmt.Errorf("layers: %s: %w", path, err)
	}
	if err := t.validate(); err != nil {
		return nil, fmt.Errorf("layers: %s: %w", path, err)
	}
	loaded[path] = &t

	return &t, nil
}

func (t *Table) validate() error {
	if t.Module == "" {
		return errors.New("the table names no module")
	}
	if len(t.Packages) == 0 {
		return errors.New("the table places no package")
	}
	for pkg, layer := range t.Packages {
		if err := t.checkKey(pkg); err != nil {
			return err
		}
		if _, ok := t.May[layer]; !ok {
			return fmt.Errorf("%s is in layer %q, which has no entry under may: give it an empty list if it imports no other layer", pkg, layer)
		}
	}
	for layer, others := range t.May {
		for _, other := range others {
			if _, ok := t.May[other]; !ok {
				return fmt.Errorf("layer %q may import %q, which isn't a layer", layer, other)
			}
		}
	}

	return nil
}

// external reports whether a packages key is a full import path, its first element a domain.
func external(key string) bool {
	first, _, _ := strings.Cut(key, "/")

	return strings.Contains(first, ".") && first != "." && first != ".."
}

func (t *Table) checkKey(key string) error {
	if key == "." {
		return nil
	}
	if strings.HasPrefix(key, "./") || strings.HasPrefix(key, "../") || strings.HasPrefix(key, "/") || strings.Contains(key, `\`) {
		return fmt.Errorf("%s: name a package relative to the module, as internal/ui, or by its full import path", key)
	}
	if rel, inside := t.relative(key); external(key) && inside {
		return fmt.Errorf("%s is the module's own: name it relative to the module, as %s", key, rel)
	}

	return nil
}

func (t *Table) relative(path string) (string, bool) {
	if path == t.Module {
		return ".", true
	}
	rel, inside := strings.CutPrefix(path, t.Module+"/")

	return rel, inside
}

func run(pass *analysis.Pass) (any, error) {
	t, err := load(tablePath)
	if err != nil {
		return nil, err
	}
	from, inside := t.relative(scope.Path(pass))
	if !inside || len(pass.Files) == 0 {
		return nil, nil
	}
	layer, placed := t.Packages[from]
	if !placed {
		pass.Reportf(pass.Files[0].Name.Pos(), "%s: no layer; place it in the layer table", from)

		return nil, nil
	}

	for _, f := range pass.Files {
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				continue
			}
			to, own := t.relative(path)
			if !own {
				if !external(path) {
					continue
				}
				to = path
			}
			other, placed := t.Packages[to]
			if !placed || other == layer || slices.Contains(t.May[layer], other) {
				continue
			}
			pass.Reportf(spec.Pos(), "%s imports %s: layer %s may not import layer %s", from, to, layer, other)
		}
	}

	return nil, nil
}
