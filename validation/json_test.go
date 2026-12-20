package validation

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDepth(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		body string
		want bool
	}{
		{strings.Repeat("[", 511) + strings.Repeat("]", 511), true},
		{strings.Repeat("[", 512) + strings.Repeat("]", 512), false},
		{strings.Repeat(`{"a":`, 511) + "1" + strings.Repeat("}", 511), true},
		{strings.Repeat(`{"a":`, 512) + "1" + strings.Repeat("}", 512), false},
		{strings.Repeat("[", 100000), false},
	} {
		p := parser{s: []byte(c.body)}
		if _, ok := p.value(0); ok != c.want {
			t.Errorf("%d bytes of nesting: parsed %v, want %v", len(c.body), ok, c.want)
		}
	}
}

// FuzzInput holds the parser to encoding/json on what both read: a document encoding/json takes,
// in valid UTF-8, without a surrogate escape and within json_decode's depth, parses to the same tree,
// numbers compared by their text; and nothing encoding/json refuses parses here.
func FuzzInput(f *testing.F) {
	for _, s := range []string{
		`{"kind":"sample","readings":[{"label":"a","value":1.5e3}]}`, `[1,"2",null,true,false,{}]`,
		`{"0":1,"1":2}`, `{"1":1,"0":2,"01":3,"-0":4}`, `{"a":1,"a":2}`, `"😀é\n"`, `-0`,
		`9223372036854775808`, `1e400`, ` {"a" : [ ] } `, `{"a":"\ud800"}`, "[\"\xff\"]", `{"a":}`, `[1,]`,
		strings.Repeat("[", 512) + strings.Repeat("]", 512), `{"":{"":[]}}`, `0.0`, `"\u0000"`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		p := parser{s: b}
		p.space()
		v, ok := p.value(0)
		p.space()
		ok = ok && p.i == len(p.s)
		valid := json.Valid(b)
		if ok && !valid {
			t.Fatalf("%q parses here, and encoding/json refuses it", b)
		}
		if !valid || !utf8.Valid(b) || surrogateEscape.Match(b) || tooDeep(b) {
			return
		}
		if !ok {
			t.Fatalf("%q doesn't parse here, and encoding/json takes it", b)
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		var want any
		if err := d.Decode(&want); err != nil {
			t.Fatal(err)
		}
		if !sameTree(v, want) {
			t.Fatalf("%q parses to a different tree", b)
		}
	})
}

// surrogateEscape finds a \uD800-\uDFFF escape, which encoding/json turns into U+FFFD where
// json_decode refuses a lone one.
var surrogateEscape = regexp.MustCompile(`\\u[dD][89a-fA-F]`)

func tooDeep(b []byte) bool {
	depth, max, inString := 0, 0, false
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case inString && c == '\\':
			i++
		case c == '"':
			inString = !inString
		case !inString && (c == '[' || c == '{'):
			depth++
			max = maxInt(max, depth)
		case !inString && (c == ']' || c == '}'):
			depth--
		}
	}

	return max > maxDepth
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}

	return b
}

func sameTree(v value, want any) bool {
	switch w := want.(type) {
	case nil:
		return v.k == kNull
	case bool:
		return v.k == kBool && v.b == w
	case string:
		return v.k == kString && v.s == w
	case json.Number:
		return (v.k == kInt || v.k == kFloat) && v.literal == string(w)
	case []any:
		if v.k != kArray || v.a.len() != len(w) || !v.a.isList() {
			return false
		}
		for n, item := range w {
			if !sameTree(v.a.vals[n], item) {
				return false
			}
		}

		return true
	case map[string]any:
		if v.k != kArray || v.a.len() != len(w) {
			return false
		}
		for k, item := range w {
			got, ok := v.a.get(phpKey(k))
			if !ok || !sameTree(got, item) {
				return false
			}
		}

		return true
	}

	return false
}

// FuzzDecode holds that no request body makes a Decoder panic or answer outside 200, 413, 422
// and the 500 of maxGrowth.
func FuzzDecode(f *testing.F) {
	for _, s := range []string{
		`{"kind":"sample","group":"g","weight":1,"readings":[{"label":"a","value":1}]}`,
		`{"kind":"probe","group":"g","mark":{"code":"c","level":"1e3"},"readings":{"a.b":{"label":":index.0"}}}`,
		`{"readings":{":ordinal-position.-9223372036854775808":{},":index.1e400":{}},"kind":"sample"}`,
		`{"owner_id":"1","round":true,"round_label":"r","opened_at":"2026-02-30T24:00:00.5+24:00","closed_at":-1.5}`,
		`{"opened_at":"@-99999999999","closed_at":99999999999.9}`, `[1]`, `"x"`, ``,
	} {
		f.Add([]byte(s))
	}
	entries, rounds := MustNew[Entry](Policy{MaxBytes: noBound}), MustNew[Round](Policy{MaxBytes: noBound})
	f.Fuzz(func(t *testing.T, b []byte) {
		for _, validate := range []func(*http.Request) (*array, *Refusal){entries.validate, rounds.validate} {
			req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			if _, refusal := validate(req); refusal != nil && refusal.Status != 422 && refusal.Status != 413 && refusal != serverError {
				t.Fatalf("%q answered %d", b, refusal.Status)
			}
		}
	})
}
