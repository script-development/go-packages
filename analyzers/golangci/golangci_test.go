package golangci_test

import (
	"testing"

	"github.com/golangci/plugin-module-register/register"

	_ "github.com/script-development/go-packages/analyzers/golangci"
)

func TestPlugins(t *testing.T) {
	for _, c := range []struct {
		name    string
		valid   map[string]any
		refused map[string]any
	}{
		{"actionshape", map[string]any{"packages": []any{"example.test/orchard/internal/steps"}}, map[string]any{"packages": []any{" "}}},
		{"dtoshape", map[string]any{"actions": []any{"example.test/orchard/internal/steps"}, "inputs": []any{"example.test/orchard/internal/baskets"}, "results": []any{"example.test/orchard/internal/yields"}, "forbid": []any{"example.test/orchard/internal/ledger"}, "rawjson": []any{"example.test/orchard/internal/baskets.Seed.Payload"}}, map[string]any{"actions": []any{"example.test/orchard/internal/steps"}, "inputs": []any{"example.test/orchard/internal/baskets"}, "results": []any{"example.test/orchard/internal/yields"}, "forbid": []any{" "}}},
		{"intenum", map[string]any{"packages": []any{"example.test/orchard/internal/grade"}}, map[string]any{}},
		{"rawsql", map[string]any{"allow": []any{"example.test/orchard/internal/vault"}}, map[string]any{"allow": []any{}}},
		{"txonly", map[string]any{"package": "example.test/orchard/internal/ledger/writes", "allow": []any{"example.test/orchard/internal/vault"}, "dbtx": "Handle", "queries": "Store", "new": "Open"}, map[string]any{"package": "a,b", "allow": []any{"example.test/orchard/internal/vault"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			newPlugin, err := register.GetPlugin(c.name)
			if err != nil {
				t.Fatal(err)
			}
			p, err := newPlugin(c.valid)
			if err != nil {
				t.Fatalf("valid settings: %v", err)
			}
			analyzers, err := p.BuildAnalyzers()
			if err != nil || len(analyzers) != 1 || analyzers[0].Name != c.name {
				t.Fatalf("BuildAnalyzers() = %v, %v: want the one analyzer named %s", analyzers, err, c.name)
			}
			if mode := p.GetLoadMode(); mode != register.LoadModeTypesInfo {
				t.Fatalf("load mode %q", mode)
			}

			if _, err := newPlugin(c.refused); err == nil {
				t.Error("settings the rule refuses were accepted")
			}
			unknown := map[string]any{"unknown": true}
			for k, v := range c.valid {
				unknown[k] = v
			}
			if _, err := newPlugin(unknown); err == nil {
				t.Error("an unknown setting was accepted")
			}
		})
	}
}
