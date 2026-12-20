package validation

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/script-development/go-packages/internal/phpstr"
)

// TestCharacterSetsArePHPs holds phpstr.Trimmed and pcreSpace to the sets recorder/tables.php computes
// over every code point.
func TestCharacterSetsArePHPs(t *testing.T) {
	t.Parallel()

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
	}{{"phpstr.Trimmed", sets.Trimmed, phpstr.Trimmed}, {"pcreSpace", sets.Spaces, pcreSpace}} {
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

// TestNeverTrimMatchesStrIs holds each pattern to Str::is's answer for the key, as Laravel 13.44.1
// gives it.
func TestNeverTrimMatchesStrIs(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		pattern, key string
		want         bool
	}{
		{"password", "password", true},
		{"password", "x.password", false},
		{"password", "Password", false},
		{"password", "password ", false},
		{"*.password", "x.password", true},
		{"*.password", "items.0.password", true},
		{"*.password", ".password", true},
		{"*.password", "password", false},
		{"items.*.password", "items.0.box.password", true},
		{"items.*.password", "items.password", false},
		{"a*", "a", true},
		{"a*", "a\nb", true},
		{"*a", "b\na", true},
		{"*", "", true},
		{"", "", true},
		{"", "x", false},
		{"a.b", "axb", false},
		{"a*a", "a", false},
		{"a*a", "aa", true},
		{"ab*ba", "aba", false},
		{"ab*ba", "abba", true},
		{"*a*b*c", "xaybzc", true},
		{"*a*b*c", "xbyazc", false},
		{"a**b", "ab", true},
		{"*é*", "café", true},
		{"p*", "p\xff", false},
		{"*", "\xff", true},
		{"*ss*", "pass\xff", false},
		{"*", "password", true},
	} {
		n, err := compileNeverTrim([]string{c.pattern})
		if err != nil {
			t.Fatal(err)
		}
		if got := n.match(c.key); got != c.want {
			t.Errorf("%q against %q matched %v, Str::is %v", c.pattern, c.key, got, c.want)
		}
	}
}

func TestNeverTrimRefused(t *testing.T) {
	t.Parallel()

	defer func() {
		r := recover()
		if err, _ := r.(error); err == nil || !strings.Contains(err.Error(), "isn't UTF-8") {
			t.Errorf("panicked with %v", r)
		}
	}()
	MustNewWith[NeverTrimAccount](Policy{MaxBytes: noBound}, Options{NeverTrim: []string{"password", "pass\xff*"}})
}
