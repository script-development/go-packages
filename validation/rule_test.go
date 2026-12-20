package validation

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/script-development/go-packages/phpjson"
)

type Ruled struct {
	Note            Field[string]      `json:"note" rules:"required|string|max_bytes:8|max:6"`
	Title           Field[string]      `json:"title" rules:"sometimes|string|max:6|max_bytes:8"`
	Text            Field[string]      `json:"text" rules:"sometimes|string|utf8"`
	Loose           Field[string]      `json:"loose" rules:"string|utf8"`
	Memo            Field[string]      `json:"memo" rules:"sometimes|nullable|string|utf8"`
	Password        Field[string]      `json:"password" rules:"sometimes|string|max_bytes:1"`
	Code            Field[string]      `json:"code" rules:"bail|sometimes|string|max_bytes:4|max:2"`
	Brief           Field[string]      `json:"brief" rules:"sometimes|string|max_bytes:2"`
	Blurb           Field[string]      `json:"blurb" rules:"sometimes|string|max_bytes:2"`
	Blob            Field[string]      `json:"blob" rules:"sometimes|string|utf8"`
	Phone           Field[string]      `json:"phone" rules:"sometimes|string|regex:/^[0-9 ]+$/"`
	Label           Field[string]      `json:"label" rules:"sometimes|string|regex:/./u"`
	CurrentPassword Field[string]      `json:"current_password" rules:"sometimes|string|regex:/^x$/"`
	Pair            Field[string]      `json:"pair" rules:"sometimes|string|regex:/^a,b$/"`
	Tag             Field[string]      `json:"tag" rules:"bail|sometimes|string|regex:/^[a-z]+$/|max:3"`
	Count           Field[int64]       `json:"count" rules:"sometimes|integer|utf8"`
	Amount          Field[Number]      `json:"amount" rules:"sometimes|numeric|utf8"`
	Bag             Field[RuledFile]   `json:"bag" rules:"sometimes|array|utf8"`
	Sizes           Field[[]RuledSize] `json:"sizes" rules:"sometimes|array"`
	Files           Field[[]RuledFile] `json:"files" rules:"sometimes|array"`
	Items           Field[[]RuledItem] `json:"items" rules:"sometimes|array"`
}

type RuledFile struct {
	Blob Field[string] `json:"blob" rules:"sometimes|string|utf8"`
}

type RuledSize struct {
	N Field[int64] `json:"n" rules:"sometimes|integer|utf8"`
}

type RuledItem struct {
	Label Field[string] `json:"label" rules:"required|string|max_bytes:3"`
}

// patterns are the recorder's regex rules as Go reads them; /./u also refuses text that isn't
// UTF-8, as preg_match does.
var patterns = map[string]*regexp.Regexp{
	"/^[0-9 ]+$/": regexp.MustCompile(`^[0-9 ]+\z`),
	"/./u":        regexp.MustCompile(`.`),
	"/^x$/":       regexp.MustCompile(`^x\z`),
	"/^a,b$/":     regexp.MustCompile(`^a,b\z`),
	"/^[a-z]+$/":  regexp.MustCompile(`^[a-z]+\z`),
}

// appRules are the recorder's MaxBytes and Utf8 classes and its regex rules.
func appRules() []Rule {
	return []Rule{
		{Name: "max_bytes", Params: []string{"max"}, Check: func(_ string, v any, params []string) bool {
			s, ok := v.(string)

			n, err := strconv.Atoi(params[0])

			return err == nil && (!ok || len(s) <= n)
		}},
		{Name: "utf8", Check: func(_ string, v any, _ []string) bool {
			s, ok := v.(string)

			return ok && utf8.ValidString(s)
		}},
		{Name: "regex", ByName: true, Check: func(_ string, v any, params []string) bool {
			s, ok := v.(string)

			p, known := patterns[params[0]]

			return known && ok && utf8.ValidString(s) && p.MatchString(s)
		}},
	}
}

// loadRuleCatalog reads the catalog the recorder's fr locale is built from.
func loadRuleCatalog(t *testing.T) Catalog {
	t.Helper()
	var src struct {
		Lines      map[string]string
		Attributes [][2]string
		Custom     [][2]string
	}
	read(t, "testdata/app-rules-catalog.json", &src)
	c := Catalog{Lines: src.Lines}
	for _, l := range src.Attributes {
		c.Attributes = append(c.Attributes, Line{l[0], l[1]})
	}
	for _, l := range src.Custom {
		c.Custom = append(c.Custom, Line{l[0], l[1]})
	}

	return c
}

// answerRule serves one row as the recorder's rule routes do: /api/fr with the fr locale, and
// /api/first with #[StopOnFirstFailure].
func answerRule(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	var src [][2]string
	read(t, "testdata/app-rules-messages.json", &src)
	o := Options{Forms: true, NeverTrim: []string{"current_password", "password", "password_confirmation"}, Rules: appRules()}
	for _, l := range src {
		o.Messages = append(o.Messages, Line{l[0], l[1]})
	}
	fr, first := o, o
	fr.Catalog = loadRuleCatalog(t)
	first.StopOnFirstFailure = true
	mux := http.NewServeMux()
	for pattern, opts := range map[string]Options{"POST /api/rules": o, "POST /api/fr/rules": fr, "POST /api/first/rules": first} {
		validate := MustNewWith[Ruled](Policy{MaxBytes: noBound}, opts).validate
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			valid, refusal := validate(req)
			if refusal != nil {
				refusal.Write(w)

				return
			}
			var j phpjson.Writer
			if err := encode(&j, value{k: kArray, a: valid}); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"valid":` + j.Text() + "}"))
		})
	}
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	req.Header.Set("Content-Type", *r.ContentType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// TestRuleRows holds each row of app-rules.json, recorded through PHP's own server, to
// Laravel's answer.
func TestRuleRows(t *testing.T) {
	t.Parallel()

	for _, r := range loadRecorded(t, "app-rules.json", "0").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerRule(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestRuleSees holds what a Check is given: the dotted attribute, the value as PHP holds it, and
// the tag's parameters.
func TestRuleSees(t *testing.T) {
	t.Parallel()

	type Item struct {
		V Field[string] `json:"v" rules:"sometimes|string|seen:a,b"`
	}
	type Input struct {
		Items Field[[]Item] `json:"items" rules:"sometimes|array"`
		Blob  Field[string] `json:"blob" rules:"sometimes|string|seen:c,d"`
	}
	var got []string
	var values []any
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Forms: true, Rules: []Rule{{Name: "seen", Params: []string{"x", "y"}, Check: func(a string, v any, p []string) bool {
		got = append(got, a+" "+strings.Join(p, ","))
		values = append(values, v)

		return true
	}}}})
	for _, body := range []string{
		`{"items":[{"v":null},{"v":true},{"v":7},{"v":1.5},{"v":"s"},{"v":[1,{"k":"x"}]}]}`,
	} {
		serveBody(t, d.validate, []byte(body))
	}
	form := "--b\r\nContent-Disposition: form-data; name=\"blob\"; filename=\"f\"\r\n\r\nhello\r\n--b--\r\n"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	d.validate(req)
	wantAttrs := []string{"items.0.v a,b", "items.1.v a,b", "items.2.v a,b", "items.3.v a,b", "items.4.v a,b", "items.5.v a,b", "blob c,d"}
	wantValues := []any{nil, true, int64(7), 1.5, "s", []any{int64(1), []any{"x"}}, Upload{Size: 5, Uploaded: true, Name: "f", Bytes: []byte("hello")}}
	if !reflect.DeepEqual(got, wantAttrs) || !reflect.DeepEqual(values, wantValues) {
		t.Errorf("got %q %#v\nwant %q %#v", got, values, wantAttrs, wantValues)
	}
}

// TestRuleCopied holds a Decoder to the rules it was built with, whatever the app's slices hold
// afterwards.
func TestRuleCopied(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[string] `json:"a" rules:"string|never:5"`
	}
	rules := []Rule{{Name: "never", Params: []string{"max"}, Check: func(string, any, []string) bool { return false }}}
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Rules: rules, Catalog: Catalog{Lines: map[string]string{"never": "At most :max."}}})
	rules[0].Check = func(string, any, []string) bool { return true }
	rules[0].Params[0] = "min"
	if status, body := serveBody(t, d.validate, []byte(`{"a":"x"}`)); status != http.StatusUnprocessableEntity || !strings.Contains(body, `"a":["At most 5."]`) {
		t.Errorf("got %d %s: the Decoder took a change to the app's slices", status, body)
	}
}

// TestRuleCheckPanic holds that a Check's panic reaches the caller of Decode.
func TestRuleCheckPanic(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[string] `json:"a" rules:"string|boom"`
	}
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "boom", Check: func(string, any, []string) bool { panic("boom") }}}})
	defer func() {
		if recover() != "boom" {
			t.Error("the panic didn't reach Decode's caller")
		}
	}()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	d.Decode(req)
	t.Error("Decode returned")
}

// TestRuleStrtr holds the line's parameters to translate()'s strtr: the longest key at each
// place, one pass, :Max and :MAX as Str::ucfirst and Str::upper make them.
func TestRuleStrtr(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		names, params []string
		line, want    string
	}{
		{[]string{"max", "max_len"}, []string{"ab", "z"}, ":max :Max :MAX :maxi :mAx :max_len", "ab Ab AB abi :mAx z"},
		{[]string{"max_len", "max"}, []string{"z", "ab"}, ":max_len :max", "z ab"},
		{[]string{"x"}, []string{"ab"}, ":x :X", "ab AB"},
		{nil, nil, "no placeholder", "no placeholder"},
	} {
		if got := strtr(c.line, replacements(c.names, c.params)); got != c.want {
			t.Errorf("%q: got %q, want %q", c.line, got, c.want)
		}
	}
}

// TestRuleKey holds an app rule's line to its Key: the Catalog's, else Laravel's English one.
func TestRuleKey(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[string] `json:"a" rules:"string|plain"`
	}
	never := func(string, any, []string) bool { return false }
	for _, c := range []struct {
		catalog Catalog
		want    string
	}{
		{Catalog{}, "The a field must be a string."},
		{Catalog{Lines: map[string]string{"string": ":Attribute ist kein Text."}}, "A ist kein Text."},
	} {
		d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Catalog: c.catalog, Rules: []Rule{{Name: "plain", Key: "string", Check: never}}})
		if _, body := serveBody(t, d.validate, []byte(`{"a":"x"}`)); !strings.Contains(body, `"a":["`+c.want+`"]`) {
			t.Errorf("got %s, want %q", body, c.want)
		}
	}
}

func TestRuleMustNew(t *testing.T) {
	t.Parallel()

	check := func(string, any, []string) bool { return true }
	type One struct {
		A Field[string] `json:"a" rules:"string|max_bytes:8"`
	}
	type Regex struct {
		A Field[string] `json:"a" rules:"string|regex:"`
	}
	type Bare struct {
		A Field[string] `json:"a" rules:"string|max_bytes"`
	}
	type Accented struct {
		A Field[string] `json:"a" rules:"string|max_bytes:é"`
	}
	type Only struct {
		A Field[string] `json:"a" rules:"required|max_bytes:8"`
	}
	maxBytes := Rule{Name: "max_bytes", Params: []string{"max"}, Check: check}
	for _, c := range []struct {
		name string
		f    func()
		want string
	}{
		{"an unregistered rule", func() { MustNew[One](Policy{MaxBytes: noBound}) }, `rule "max_bytes" isn't carried`},
		{"a name that isn't snake case", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "MaxBytes", Check: check}}})
		}, "isn't snake case"},
		{"a built-in's name", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max", Check: check}}})
		}, "the package's own"},
		{"bail's name", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "bail", Check: check}}})
		}, "the package's own"},
		{"missing's name", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "missing", Check: check}}})
		}, "the package's own"},
		{"not_regex's name", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "not_regex", Check: check}}})
		}, "the package's own"},
		{"uploaded's name", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "uploaded", Check: check}}})
		}, "the package's own"},
		{"a rule twice", func() { MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{maxBytes, maxBytes}}) }, "given twice"},
		{"no Check", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max_bytes", Params: []string{"max"}}}})
		}, "needs one of Check and CheckContext"},
		{"a parameter name that isn't snake case", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max_bytes", Params: []string{"Max"}, Check: check}}})
		}, `parameter name "Max"`},
		{"a parameter name twice", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max_bytes", Params: []string{"max", "max"}, Check: check}}})
		}, `parameter name "max"`},
		{"too few parameters", func() { MustNewWith[Bare](Policy{MaxBytes: noBound}, Options{Rules: []Rule{maxBytes}}) }, "has the wrong parameters"},
		{"too many parameters", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max_bytes", Check: check}}})
		}, "has the wrong parameters"},
		{"a parameter that isn't ASCII", func() { MustNewWith[Accented](Policy{MaxBytes: noBound}, Options{Rules: []Rule{maxBytes}}) }, "isn't ASCII"},
		{"a Key whose line is an array", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max_bytes", Params: []string{"max"}, Key: "size", Check: check}}})
		}, `line "size" is an array`},
		{"a Key the Catalog nests lines under", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{maxBytes}, Catalog: Catalog{Lines: map[string]string{"max_bytes.string": "x"}}})
		}, `the Catalog holds lines under "max_bytes"`},
		{"another rule by name", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "max_bytes", ByName: true, Check: check}}})
		}, "only regex, exists, unique, image, mimes and dimensions run by name"},
		{"regex by name with Params", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "regex", ByName: true, Params: []string{"p"}, Check: check}}})
		}, "without Key or Params"},
		{"regex by name with a Key", func() {
			MustNewWith[One](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "regex", ByName: true, Key: "x", Check: check}}})
		}, "without Key or Params"},
		{"an empty pattern", func() {
			MustNewWith[Regex](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "regex", ByName: true, Check: check}}})
		}, `rule "regex:" needs a pattern`},
		{"a field whose only typed rule is an app rule", func() { MustNewWith[Only](Policy{MaxBytes: noBound}, Options{Rules: []Rule{maxBytes}}) }, "exactly one of"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				err, _ := recover().(error)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("got %v, want %q", err, c.want)
				}
			}()
			c.f()
		})
	}
}
