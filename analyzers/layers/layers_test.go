package layers

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

func TestLayers(t *testing.T) {
	dir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	if err := Analyzer.Flags.Set("table", filepath.Join(dir, "layers.json")); err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, dir, Analyzer, "./...")
}

func TestTheTableIsChecked(t *testing.T) {
	cases := []struct {
		name  string
		table string
		want  string
	}{
		{"should refuse no table at all", "", "no -layers.table"},
		{"should refuse a table without a module", `{"packages": {"a": "x"}, "may": {"x": []}}`, "names no module"},
		{"should refuse a table that places nothing", `{"module": "example.test/m", "may": {"x": []}}`, "places no package"},
		{"should refuse a layer with no entry under may", `{"module": "example.test/m", "packages": {"a": "x"}, "may": {}}`, `layer "x", which has no entry under may`},
		{"should refuse an import of a layer that doesn't exist", `{"module": "example.test/m", "packages": {"a": "x"}, "may": {"x": ["y"]}}`, `may import "y", which isn't a layer`},
		{"should refuse a field it doesn't know", `{"module": "example.test/m", "packages": {"a": "x"}, "may": {"x": []}, "allow": {}}`, "unknown field"},
		{"should refuse a package named from the module's directory", `{"module": "example.test/m", "packages": {"../kit/sqlkit": "x"}, "may": {"x": []}}`, "../kit/sqlkit: name a package relative to the module, as internal/ui, or by its full import path"},
		{"should refuse a package named with ./", `{"module": "example.test/m", "packages": {"./internal/a": "x"}, "may": {"x": []}}`, "./internal/a: name a package"},
		{"should refuse the module's own package by its full path", `{"module": "example.test/m", "packages": {"example.test/m/internal/a": "x"}, "may": {"x": []}}`, "example.test/m/internal/a is the module's own: name it relative to the module, as internal/a"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path := ""
			if c.table != "" {
				path = filepath.Join(t.TempDir(), "layers.json")
				if err := os.WriteFile(path, []byte(c.table), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := load(path); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v, want an error with %q", err, c.want)
			}
		})
	}
}
