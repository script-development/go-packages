//go:build parity

package golangci_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"text/scanner"
)

var parityCases = []struct {
	rule     string
	module   string
	settings map[string]any
}{
	{"actionshape", "actionshape/testdata", map[string]any{"packages": []any{"example.test/orchard/internal/steps"}}},
	{"dtoshape", "dtoshape/testdata", dtoshapeSettings},
	{"intenum", "intenum/testdata", map[string]any{"packages": []any{"example.test/orchard/internal/grade"}}},
	{"rawsql", "rawsql/testdata", map[string]any{"allow": []any{"example.test/orchard/internal/vault", "example.test/orchard/internal/probe", "example.test/orchard/internal/fixtures"}}},
	{"txonly", "txonly/testdata", map[string]any{"package": "example.test/orchard/internal/ledger/writes", "allow": []any{"example.test/orchard/internal/vault"}}},
	{"txonly", "txonly/testdata/renamed", map[string]any{"package": "example.test/grove/internal/store", "allow": []any{"example.test/grove/internal/store"}, "dbtx": "Handle", "queries": "Store", "new": "Open"}},
}

// containment exits 2 when a flag refuses the value, and 3 with the one diagnostic an empty
// required setting reports.
var refusedCases = []struct {
	rule            string
	module          string
	settings        map[string]any
	containmentExit int
	reason          string
}{
	{"actionshape", "actionshape/testdata", map[string]any{}, 3, `"packages" is empty`},
	{"dtoshape", "dtoshape/testdata", without(dtoshapeSettings, "actions"), 3, `"actions" is empty`},
	{"dtoshape", "dtoshape/testdata", with(dtoshapeSettings, "rawjson", []any{"Seed.Payload"}), 2, `"Seed.Payload" isn't importpath.Type.Field`},
	{"intenum", "intenum/testdata", map[string]any{"packages": []any{" "}}, 3, `"packages" is empty`},
	{"rawsql", "rawsql/testdata", map[string]any{"allow": []any{}}, 3, `"allow" is empty`},
	{"txonly", "txonly/testdata", map[string]any{"allow": []any{"example.test/orchard/internal/vault"}}, 3, `"package" is empty`},
	{"txonly", "txonly/testdata", map[string]any{"package": "a,b", "allow": []any{"example.test/orchard/internal/vault"}}, 2, "takes one import path, not a list"},
}

var dtoshapeSettings = map[string]any{
	"actions": []any{"example.test/orchard/internal/steps"},
	"inputs":  []any{"example.test/orchard/internal/baskets"},
	"results": []any{"example.test/orchard/internal/yields"},
	"forbid":  []any{"example.test/orchard/internal/ledger", "example.test/orchard/internal/web"},
	"rawjson": []any{
		"example.test/orchard/internal/baskets.Seed.Payload",
		"example.test/orchard/internal/baskets.Seed.Batch",
		"example.test/orchard/internal/baskets.Sack.Stale",
		"example.test/orchard/internal/baskets.Sack.Mixed",
		"example.test/orchard/internal/baskets.Sack.Gone",
		"example.test/orchard/internal/baskets.Sack.Envelope",
		"example.test/orchard/internal/baskets.Sack.Pair",
		"example.test/orchard/internal/baskets.Seed.Boxed",
		"example.test/orchard/internal/baskets.Hush.Size",
		"example.test/orchard/internal/tally.Note.Extra",
	},
}

func with(settings map[string]any, key string, value any) map[string]any {
	changed := maps.Clone(settings)
	changed[key] = value

	return changed
}

func without(settings map[string]any, key string) map[string]any {
	changed := maps.Clone(settings)
	delete(changed, key)

	return changed
}

type diagnostic struct {
	file      string
	line, col int
	message   string
}

func (d diagnostic) String() string {
	return fmt.Sprintf("%s:%d:%d: %s", d.file, d.line, d.col, d.message)
}

func TestParity(t *testing.T) {
	gcl := os.Getenv("CUSTOM_GCL")
	if gcl == "" {
		t.Fatal("CUSTOM_GCL names no golangci-lint built with these plugins; scripts/gate.sh builds one")
	}
	containment := filepath.Join(t.TempDir(), "containment")
	if out, err := exec.Command("go", "build", "-o", containment, "../cmd/containment").CombinedOutput(); err != nil {
		t.Fatalf("building containment: %v\n%s", err, out)
	}

	for _, c := range parityCases {
		t.Run(c.module, func(t *testing.T) {
			dir, err := filepath.Abs(filepath.Join("..", c.module))
			if err != nil {
				t.Fatal(err)
			}
			want := wants(t, dir)
			if len(want) == 0 {
				t.Fatalf("%s plants no // want, so there is nothing to compare", c.module)
			}

			out, code := runContainment(t, containment, dir, c.rule, c.settings)
			if code != 3 {
				t.Fatalf("containment exited %d, not 3 for diagnostics found:\n%s", code, out)
			}
			fromContainment := parseContainment(t, dir, out)

			out, code = runGCL(t, gcl, dir, c.rule, c.settings)
			if code != 1 {
				t.Fatalf("golangci-lint exited %d, not 1 for issues found:\n%s", code, out)
			}
			fromGCL := parseGCL(t, dir, c.rule, out)

			match(t, "containment", fromContainment, want)
			match(t, "golangci-lint", fromGCL, want)
			if !slices.Equal(fromContainment, fromGCL) {
				t.Errorf("containment and golangci-lint differ.\ncontainment:\n%s\ngolangci-lint:\n%s", list(fromContainment), list(fromGCL))
			}
		})
	}

	for _, c := range refusedCases {
		t.Run(c.rule+" refuses "+c.reason, func(t *testing.T) {
			dir, err := filepath.Abs(filepath.Join("..", c.module))
			if err != nil {
				t.Fatal(err)
			}
			out, code := runContainment(t, containment, dir, c.rule, c.settings)
			if code != c.containmentExit || !strings.Contains(string(out), c.reason) {
				t.Errorf("containment exited %d, want %d with %q:\n%s", code, c.containmentExit, c.reason, out)
			}
			out, code = runGCL(t, gcl, dir, c.rule, c.settings)
			if code != 3 || !strings.Contains(string(out), "plugin("+c.rule+")") || !strings.Contains(string(out), c.reason) {
				t.Errorf("golangci-lint exited %d, want 3 with plugin(%s) and %q:\n%s", code, c.rule, c.reason, out)
			}
		})
	}
}

func runContainment(t *testing.T, bin, dir, rule string, settings map[string]any) ([]byte, int) {
	t.Helper()
	args := []string{"-" + rule}
	for _, key := range slices.Sorted(maps.Keys(settings)) {
		args = append(args, fmt.Sprintf("-%s.%s=%s", rule, key, flagValue(t, settings[key])))
	}
	cmd := exec.Command(bin, append(args, "./...")...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")

	return run(t, cmd)
}

func runGCL(t *testing.T, bin, dir, rule string, settings map[string]any) ([]byte, int) {
	t.Helper()
	tmp := t.TempDir()
	config, err := json.Marshal(map[string]any{
		"version": "2",
		"linters": map[string]any{
			"default":  "none",
			"enable":   []string{rule},
			"settings": map[string]any{"custom": map[string]any{rule: map[string]any{"type": "module", "settings": settings}}},
		},
		"issues": map[string]any{"max-issues-per-linter": 0, "max-same-issues": 0, "uniq-by-line": false},
		"output": map[string]any{"path-mode": "abs"},
	})
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(tmp, "golangci.json")
	if err := os.WriteFile(configPath, config, 0o600); err != nil {
		t.Fatal(err)
	}
	report := filepath.Join(tmp, "report.json")
	cmd := exec.Command(bin, "run", "--config", configPath, "--output.json.path", report, "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOLANGCI_LINT_CACHE="+filepath.Join(tmp, "cache"))
	out, code := run(t, cmd)
	if code != 1 {
		return out, code
	}
	issues, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}

	return issues, code
}

func run(t *testing.T, cmd *exec.Cmd) ([]byte, int) {
	t.Helper()
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, 0
	case errors.As(err, &exit):
		return out, exit.ExitCode()
	default:
		t.Fatalf("%s: %v", cmd, err)
		return nil, 0
	}
}

func flagValue(t *testing.T, v any) string {
	t.Helper()
	switch v := v.(type) {
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case []any:
		parts := make([]string, len(v))
		for i, p := range v {
			s, ok := p.(string)
			if !ok {
				t.Fatalf("a list setting holds %T, not a string", p)
			}
			parts[i] = s
		}
		return strings.Join(parts, ",")
	default:
		t.Fatalf("no flag form for a %T setting", v)
		return ""
	}
}

var containmentLine = regexp.MustCompile(`^(.+):(\d+):(\d+): (.*)$`)

func parseContainment(t *testing.T, dir string, out []byte) []diagnostic {
	t.Helper()
	var diags []diagnostic
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		m := containmentLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("containment printed a line that is not a diagnostic: %q", line)
		}
		l, _ := strconv.Atoi(m[2])
		c, _ := strconv.Atoi(m[3])
		diags = append(diags, diagnostic{rel(t, dir, m[1]), l, c, m[4]})
	}
	slices.SortFunc(diags, compare)

	return diags
}

func parseGCL(t *testing.T, dir, rule string, report []byte) []diagnostic {
	t.Helper()
	var r struct {
		Issues []struct {
			FromLinter string
			Text       string
			Pos        struct {
				Filename     string
				Line, Column int
			}
		}
	}
	if err := json.Unmarshal(report, &r); err != nil {
		t.Fatalf("golangci-lint's report: %v\n%s", err, report)
	}
	var diags []diagnostic
	for _, i := range r.Issues {
		if i.FromLinter != rule {
			t.Fatalf("golangci-lint reported from %s, not %s: %s", i.FromLinter, rule, i.Text)
		}
		diags = append(diags, diagnostic{rel(t, dir, i.Pos.Filename), i.Pos.Line, i.Pos.Column, i.Text})
	}
	slices.SortFunc(diags, compare)

	return diags
}

func compare(a, b diagnostic) int {
	return strings.Compare(a.String(), b.String())
}

func rel(t *testing.T, dir, file string) string {
	t.Helper()
	r, err := filepath.Rel(dir, file)
	if err != nil || !filepath.IsLocal(r) {
		t.Fatalf("%s is outside %s", file, dir)
	}

	return filepath.ToSlash(r)
}

// wants reads the // want comments as analysistest does, keyed by file and line.
func wants(t *testing.T, dir string) map[string][]*regexp.Regexp {
	t.Helper()
	want := map[string][]*regexp.Regexp{}
	fset := token.NewFileSet()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != dir {
			// ./... leaves out testdata and any module nested in this one.
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil || d.Name() == "testdata" {
				return filepath.SkipDir
			}
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		for _, group := range f.Comments {
			for _, c := range group.List {
				text, ok := strings.CutPrefix(strings.TrimSpace(strings.TrimPrefix(c.Text, "//")), "want ")
				if !ok {
					continue
				}
				posn := fset.Position(c.Pos())
				key := fmt.Sprintf("%s:%d", rel(t, dir, posn.Filename), posn.Line)
				var s scanner.Scanner
				s.Init(strings.NewReader(text))
				s.Mode = scanner.ScanStrings | scanner.ScanRawStrings
				for tok := s.Scan(); tok != scanner.EOF; tok = s.Scan() {
					if tok != scanner.String && tok != scanner.RawString {
						t.Fatalf("%s: an expectation that is not a quoted regexp: %s", key, s.TokenText())
					}
					pattern, err := strconv.Unquote(s.TokenText())
					if err != nil {
						t.Fatalf("%s: %v", key, err)
					}
					want[key] = append(want[key], regexp.MustCompile(pattern))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	return want
}

func match(t *testing.T, tool string, diags []diagnostic, want map[string][]*regexp.Regexp) {
	t.Helper()
	left := map[string][]*regexp.Regexp{}
	for k, v := range want {
		left[k] = slices.Clone(v)
	}
	for _, d := range diags {
		key := fmt.Sprintf("%s:%d", d.file, d.line)
		i := slices.IndexFunc(left[key], func(re *regexp.Regexp) bool { return re.MatchString(d.message) })
		if i < 0 {
			t.Errorf("%s reported what no // want expects: %s", tool, d)
			continue
		}
		left[key] = slices.Delete(left[key], i, i+1)
	}
	for _, key := range slices.Sorted(maps.Keys(left)) {
		for _, re := range left[key] {
			t.Errorf("%s did not report %s: %s", tool, key, re)
		}
	}
}

func list(diags []diagnostic) string {
	var b bytes.Buffer
	for _, d := range diags {
		fmt.Fprintln(&b, d)
	}

	return b.String()
}
