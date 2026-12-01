package validation

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"unicode/utf8"
)

// TestCharacterSetsArePHPs holds trimmed and pcreSpace to the sets recorder/tables.php computes
// over every code point.
func TestCharacterSetsArePHPs(t *testing.T) {
	var sets struct {
		PHP     string   `json:"php"`
		PCRE2   string   `json:"pcre2"`
		Trimmed []string `json:"trimmed"`
		Spaces  []string `json:"spaces"`
	}
	b, err := os.ReadFile("testdata/trim.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &sets); err != nil {
		t.Fatal(err)
	}
	if sets.PHP != "8.5.12" || sets.PCRE2 != "10.42" {
		t.Fatalf("trim.json was computed by PHP %s with PCRE2 %s", sets.PHP, sets.PCRE2)
	}
	for _, c := range []struct {
		name string
		want []string
		in   func(rune) bool
	}{{"trimmed", sets.Trimmed, trimmed}, {"pcreSpace", sets.Spaces, pcreSpace}} {
		want := map[string]bool{}
		for _, s := range c.want {
			want[s] = true
		}
		for r := rune(0); r <= utf8.MaxRune; r++ {
			if r >= 0xD800 && r <= 0xDFFF {
				continue
			}
			if c.in(r) != want[fmt.Sprintf("%04X", r)] {
				t.Errorf("%s(U+%04X) = %v, PHP's set says %v", c.name, r, c.in(r), !c.in(r))
			}
		}
	}
}
