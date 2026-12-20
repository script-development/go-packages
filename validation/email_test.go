package validation

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// TestEmail holds every row of email.json, recorded with egulias/email-validator and ICU as
// pinned, to Laravel's answer.
func TestEmail(t *testing.T) {
	t.Parallel()

	f := loadFixture(t, "email.json")
	for k, v := range map[string]string{"egulias/email-validator": "4.0.5", "doctrine/lexer": "3.0.3", "icu": "74.2"} {
		if f.RecordedWith[k] != v {
			t.Fatalf("email.json was recorded with %s %q, not %q", k, f.RecordedWith[k], v)
		}
	}
	for _, b := range builds {
		for _, r := range f.Rows {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerWith(t, r, Policy{MaxBytes: noBound}, b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

// TestEmailChars holds pcreSymbolOrOther to the characters email-chars.json records as PCRE2's
// \p{S} and \p{C}, on every code point.
func TestEmailChars(t *testing.T) {
	t.Parallel()

	var f struct {
		PCRE2   string   `json:"pcre2"`
		Invalid []string `json:"invalid"`
	}
	read(t, "testdata/email-chars.json", &f)
	if f.PCRE2 != "10.42" {
		t.Fatalf("email-chars.json was recorded with PCRE2 %s", f.PCRE2)
	}
	in := make([]bool, 0x110000)
	for _, r := range f.Invalid {
		var lo, hi rune
		if _, err := fmt.Sscanf(r, "%X-%X", &lo, &hi); err != nil {
			t.Fatal(err)
		}
		for c := lo; c <= hi; c++ {
			in[c] = true
		}
	}
	for c := rune(0); c < 0x110000; c++ {
		if utf8.ValidRune(c) && pcreSymbolOrOther(c) != in[c] {
			t.Errorf("U+%04X: %v, PCRE2 %v", c, pcreSymbolOrOther(c), in[c])
		}
	}
}

// TestEmailAdversarialInputs times 254-byte inputs that drive each loop of the parser furthest.
func TestEmailAdversarialInputs(t *testing.T) {
	for _, s := range []string{
		`"` + strings.Repeat(`\"`, 123) + `a"@test`,
		strings.Repeat("(", 249) + "@test",
		"a@" + strings.Repeat("é", 126),
		`"` + strings.Repeat(`"`, 252) + "@",
		"a@[" + strings.Repeat(":", 250) + "]",
	} {
		if len(s) != 254 {
			t.Fatalf("%d bytes", len(s))
		}
		start := time.Now()
		for range 100 {
			isEmail(s)
		}
		if d := time.Since(start) / 100; d > 5*time.Millisecond {
			t.Errorf("%.20q… took %v", s, d)
		}
	}
}
