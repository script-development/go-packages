package validation

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestMustNewRefuses(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		new  func()
		want string
	}{
		{"not a struct", func() { MustNew[int](Policy{MaxBytes: noBound}) }, "is not a struct"},
		{"a plain field", func() {
			MustNew[struct {
				A string `json:"a" rules:"required|string"`
			}](Policy{MaxBytes: noBound})
		}, "is not an exported validation.Field"},
		{"an unexported field", func() {
			MustNew[struct {
				a Field[int64] `path:"a" rules:"required|integer"`
			}](Policy{MaxBytes: noBound})
		}, "is not an exported validation.Field"},
		{"no key", func() {
			MustNew[struct {
				A Field[string] `rules:"required|string"`
			}](Policy{MaxBytes: noBound})
		}, "needs a json or path key"},
		{"a dotted key", func() {
			MustNew[struct {
				A Field[string] `json:"a.b" rules:"required|string"`
			}](Policy{MaxBytes: noBound})
		}, "needs a json or path key"},
		{"a json option", func() {
			MustNew[struct {
				A Field[string] `json:"a,omitempty" rules:"required|string"`
			}](Policy{MaxBytes: noBound})
		}, "needs a json or path key"},
		{"a key twice", func() {
			MustNew[struct {
				A Field[int64] `json:"a" rules:"required|integer"`
				B Field[int64] `path:"a" rules:"required|integer"`
			}](Policy{MaxBytes: noBound})
		}, "needs a json or path key"},
		{"json and path", func() {
			MustNew[struct {
				A Field[int64] `json:"a" path:"a" rules:"required|integer"`
			}](Policy{MaxBytes: noBound})
		}, "a path tag is for a top-level field"},
		{"a nested path", func() {
			MustNew[struct {
				A Field[struct {
					B Field[int64] `path:"b" rules:"required|integer"`
				}] `json:"a" rules:"required|array"`
			}](Policy{MaxBytes: noBound})
		}, "a path tag is for a top-level field"},
		{"an unknown rule", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"required|url"`
			}](Policy{MaxBytes: noBound})
		}, `rule "url" isn't carried`},
		{"an empty rules tag", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:""`
			}](Policy{MaxBytes: noBound})
		}, "an empty rules tag"},
		{"a parameter on integer", func() {
			MustNew[struct {
				A Field[int64] `json:"a" rules:"integer:strict"`
			}](Policy{MaxBytes: noBound})
		}, "has the wrong parameters"},
		{"max without a number", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string|max:x"`
			}](Policy{MaxBytes: noBound})
		}, "needs a number"},
		{"in without values", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"in"`
			}](Policy{MaxBytes: noBound})
		}, "has the wrong parameters"},
		{"no type", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"required"`
			}](Policy{MaxBytes: noBound})
		}, "need exactly one of"},
		{"two types", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string|integer"`
			}](Policy{MaxBytes: noBound})
		}, "need exactly one of"},
		{"the wrong Go type", func() {
			MustNew[struct {
				A Field[int] `json:"a" rules:"integer"`
			}](Policy{MaxBytes: noBound})
		}, "don't fit a Field[int]"},
		{"a list of scalars", func() {
			MustNew[struct {
				A Field[[]string] `json:"a" rules:"array"`
			}](Policy{MaxBytes: noBound})
		}, "takes an items tag beside rules"},
		{"a list in a list", func() {
			MustNew[struct {
				A Field[[]struct {
					B Field[[]struct {
						C Field[string] `json:"c" rules:"string"`
					}] `json:"b" rules:"array"`
				}] `json:"a" rules:"array"`
			}](Policy{MaxBytes: noBound})
		}, "is a list inside a list's items"},
		{"rules and a set", func() {
			MustNew[struct {
				K Field[string] `json:"k" select:"x" rules:"string"`
				A Field[string] `json:"a" rules:"string" rules.x:"required"`
			}](Policy{MaxBytes: noBound})
		}, "has rules and rules.<value> tags"},
		{"a set no selector names", func() {
			MustNew[struct {
				K Field[string] `json:"k" select:"x" rules:"string"`
				A Field[string] `json:"a" rules.y:"string"`
			}](Policy{MaxBytes: noBound})
		}, "rules.y names no value of a select tag"},
		{"two selectors", func() {
			MustNew[struct {
				K Field[string] `json:"k" select:"x" rules:"string"`
				L Field[string] `json:"l" select:"y" rules:"string"`
			}](Policy{MaxBytes: noBound})
		}, "one top-level json field may carry select"},
		{"an empty select value", func() {
			MustNew[struct {
				K Field[string] `json:"k" select:"x,,y" rules:"string"`
			}](Policy{MaxBytes: noBound})
		}, "an empty select value"},
		{"no rules", func() {
			MustNew[struct {
				A Field[string] `json:"a"`
			}](Policy{MaxBytes: noBound})
		}, "has no rules tag"},
		{"a set whose rules fix no type", func() {
			MustNew[struct {
				K Field[string] `json:"k" select:"a,b" rules:"required|in:a,b"`
				X Field[int64]  `json:"x" rules.a:"required|integer" rules.b:"required"`
			}](Policy{MaxBytes: noBound})
		}, "rules.b: its rules need exactly one of"},
		{"sets fixing different types", func() {
			MustNew[struct {
				K Field[string] `json:"k" select:"a,b" rules:"required|in:a,b"`
				X Field[string] `json:"x" rules.a:"string" rules.b:"in:x,y"`
				Y Field[int64]  `json:"y" rules.a:"integer" rules.b:"string"`
			}](Policy{MaxBytes: noBound})
		}, "rules.b: its rules don't fit a Field[int64]"},
		{"in with a numeric value", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"required|in:a,1"`
			}](Policy{MaxBytes: noBound})
		}, "rules: its rules need exactly one of"},
		{"in with an empty value", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"in:,x"`
			}](Policy{MaxBytes: noBound})
		}, "rules: its rules need exactly one of"},
		{"in with INF", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"in:INF,x"`
			}](Policy{MaxBytes: noBound})
		}, "rules: its rules need exactly one of"},
		{"after without date", func() {
			MustNew[struct {
				A Field[Date] `json:"a" rules:"date"`
				B Field[Date] `json:"b" rules:"after:a"`
			}](Policy{MaxBytes: noBound})
		}, "after needs the date rule"},
		{"after naming no field", func() {
			MustNew[struct {
				B Field[Date] `json:"b" rules:"date|after:a"`
			}](Policy{MaxBytes: noBound})
		}, "after:a names no field"},
		{"confirmed with two parameters", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string|confirmed:b,c"`
			}](Policy{MaxBytes: noBound})
		}, `rule "confirmed:b,c" has the wrong parameters`},
		{"confirmed naming an empty key", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string|confirmed:"`
			}](Policy{MaxBytes: noBound})
		}, "confirmed: names no field"},
		{"confirmed naming a wildcard", func() {
			MustNew[struct {
				A Field[[]struct {
					B Field[string] `json:"b" rules:"string"`
				}] `json:"a" rules:"array"`
				C Field[string] `json:"c" rules:"string|confirmed:a.*.b"`
			}](Policy{MaxBytes: noBound})
		}, "confirmed:a.*.b names no field"},
		{"confirmed naming a key with a percent sign", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string|confirmed:a%s"`
			}](Policy{MaxBytes: noBound})
		}, "confirmed:a%s names no field"},
		{"confirmed naming no nested field", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string|confirmed:m.x"`
			}](Policy{MaxBytes: noBound})
		}, "confirmed:m.x names no field"},
		{"a malformed tag", func() { mustCompile(`json:"a" rules:"string`) }, "a malformed tag"},
		{"a tag twice", func() { mustCompile(`json:"a" json:"b" rules:"string"`) }, "the tag json is given twice"},
		{"AllowDateOnly without ISODates", func() { MustNew[Round](Policy{AllowDateOnly: true, MaxBytes: noBound}) }, "AllowDateOnly needs ISODates"},
		{"MaxBytes 0", func() { MustNew[Round](Policy{}) }, "MustNew needs MaxBytes above 0"},
		{"MaxBytes -1", func() { MustNew[Round](Policy{MaxBytes: -1}) }, "MustNew needs MaxBytes above 0"},
		{"MaxUploadBytes -1", func() { MustNewWith[Round](Policy{MaxBytes: noBound}, Options{MaxUploadBytes: -1}) }, "MaxUploadBytes is below 0"},
		{"Forms with MaxBytes 0", func() { MustNewWith[Round](Policy{}, Options{Forms: true}) }, "MustNew needs MaxBytes above 0"},
		{"Forms with MaxBytes -1", func() { MustNewWith[Round](Policy{MaxBytes: -1}, Options{Forms: true}) }, "MustNew needs MaxBytes above 0"},
		{"email:strict", func() { mustCompile(`json:"a" rules:"email:strict"`) }, `rule "email:strict" `},
		{"email:dns", func() { mustCompile(`json:"a" rules:"email:dns"`) }, `rule "email:dns" `},
		{"email:spoof", func() { mustCompile(`json:"a" rules:"email:spoof"`) }, `rule "email:spoof" `},
		{"email:filter", func() { mustCompile(`json:"a" rules:"email:filter"`) }, `rule "email:filter" `},
		{"email:filter_unicode", func() { mustCompile(`json:"a" rules:"email:filter_unicode"`) }, `rule "email:filter_unicode" `},
		{"email:rfc,strict", func() { mustCompile(`json:"a" rules:"email:rfc,strict"`) }, `rule "email:rfc,strict" `},
		{"email:unknown", func() { mustCompile(`json:"a" rules:"email:unknown"`) }, `rule "email:unknown" `},
		{"email beside integer", func() {
			MustNew[struct {
				A Field[int64] `json:"a" rules:"integer|email"`
			}](Policy{MaxBytes: noBound})
		}, "exactly one of"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				got, _ := recover().(error)
				if got == nil || !strings.Contains(got.Error(), c.want) {
					t.Errorf("panicked with %v, want %q", got, c.want)
				}
			}()
			c.new()
		})
	}
}

// TestMaxBytesBuilds holds the builds beside the MaxBytes panic: MaxBytes 1, with Forms and
// without.
func TestMaxBytesBuilds(t *testing.T) {
	t.Parallel()

	MustNewWith[Round](Policy{MaxBytes: 1}, Options{Forms: true})
	MustNewWith[Round](Policy{MaxBytes: 1}, Options{})
}

// TestTypedControls holds the tags the type rules leave open: a field whose every set fixes its
// type, in whose values only a string matches, and in beside the rule that fixes the type.
func TestTypedControls(t *testing.T) {
	t.Parallel()

	sample := decode[Entry](t, "/x/1", `{"kind":"sample","group":"g","weight":"7","readings":[{"label":"a","value":1}]}`)
	probe := decode[Entry](t, "/x/1", `{"kind":"probe","group":"g","weight":0,"mark":{"code":"c","level":1}}`)
	if w, ok := sample.Weight.Get(); !ok || w != 7 {
		t.Errorf("sample weight %d %v", w, ok)
	}
	if w, ok := probe.Weight.Get(); !ok || w != 0 {
		t.Errorf("probe weight %d %v", w, ok)
	}
	if k, ok := probe.Kind.Get(); !ok || k != "probe" {
		t.Errorf("kind %q %v", k, ok)
	}
	type besideType struct {
		A Field[string] `json:"a" rules:"string|in:1,2"`
		B Field[int64]  `json:"b" rules:"integer|in:1,2"`
		C Field[Number] `json:"c" rules:"numeric|in:-0,1.5,INF"`
	}
	in := decode[besideType](t, "/x/1", `{"a":"1","b":2,"c":"1.5"}`)
	if a, ok := in.A.Get(); !ok || a != "1" {
		t.Errorf("a %q %v", a, ok)
	}
	if b, ok := in.B.Get(); !ok || b != 2 {
		t.Errorf("b %d %v", b, ok)
	}
	if c, ok := in.C.Get(); !ok || c.Text() != "1.5" {
		t.Errorf("c %q %v", c.Text(), ok)
	}
}

// mustCompile compiles a struct of one Field[string] with the tag given, which vet would refuse
// in source.
func mustCompile(tag string) {
	t := reflect.StructOf([]reflect.StructField{{Name: "A", Type: reflect.TypeFor[Field[string]](), Tag: reflect.StructTag(tag)}})
	if _, err := compile(t, nil); err != nil {
		panic(err)
	}
}

func decode[T any](t *testing.T, path, body string) T {
	t.Helper()
	mux := http.NewServeMux()
	var in T
	mux.HandleFunc("POST /x/{crate}", func(w http.ResponseWriter, r *http.Request) {
		var refusal *Refusal
		if in, refusal = MustNew[T](Policy{MaxBytes: noBound}).Decode(r); refusal != nil {
			t.Fatalf("refused: %d %s", refusal.Status, refusal.Body)
		}
	})
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(httptest.NewRecorder(), req)

	return in
}

func TestFill(t *testing.T) {
	t.Parallel()

	e := decode[Entry](t, "/x/1", `{"kind":" sample ","group":"g","bay":"","weight":"+7","mark":{"code":"c"},
		"readings":[{"label":"a","value":"1e3"},{"label":"b","value":-0.50}]}`)
	if k, _ := e.Kind.Get(); k != "sample" {
		t.Errorf("kind %q", k)
	}
	if !e.Bay.Null() || e.Bay.Absent() {
		t.Errorf("bay isn't null")
	}
	if w, ok := e.Weight.Get(); !ok || w != 7 {
		t.Errorf("weight %d %v", w, ok)
	}
	if !e.Mark.Absent() {
		t.Errorf("mark isn't absent, and the sample set has no rule for it")
	}
	readings, _ := e.Readings.Get()
	if len(readings) != 2 {
		t.Fatalf("%d readings", len(readings))
	}
	if v, _ := readings[1].Value.Get(); v.Text() != "-0.50" || v.Float64() != -0.5 {
		t.Errorf("value %q %v", v.Text(), v.Float64())
	}
	if v, _ := readings[0].Value.Get(); v.Text() != "1e3" || v.Float64() != 1000 {
		t.Errorf("value %q %v", v.Text(), v.Float64())
	}

	p := decode[Entry](t, "/x/1", `{"kind":"probe","group":"g","weight":true,"mark":{"code":"c","level":2},
		"readings":[5,{"label":[],"value":"x"},{"label":"l"}]}`)
	if w, _ := p.Weight.Get(); w != 1 {
		t.Errorf("weight true is %d, not PHP's 1", w)
	}
	readings, _ = p.Readings.Get()
	if len(readings) != 3 || !readings[0].Label.Absent() || !readings[1].Label.Absent() || !readings[1].Value.Absent() {
		t.Errorf("items no rule judged: %+v", readings)
	}
	if l, _ := readings[2].Label.Get(); l != "l" {
		t.Errorf("label %q", l)
	}
	if m, _ := p.Mark.Get(); func() bool { l, _ := m.Level.Get(); return l.Text() != "2" }() {
		t.Errorf("mark %+v", m)
	}

	r := decode[Round](t, "/x/1", `{"owner_id":1,"round":2,"round_label":"r","opened_at":"2026-01-01T24:00:00.25+02:00",
		"closed_at":"2026-03-01"}`)
	opened, _ := r.OpenedAt.Get()
	if want := time.Date(2026, 1, 1, 22, 0, 0, 250000000, time.UTC); !opened.Time().Equal(want) || opened.Text() != "2026-01-01T24:00:00.25+02:00" {
		t.Errorf("opened %v %q", opened.Time(), opened.Text())
	}
	if _, off := opened.Time().Zone(); off != 7200 {
		t.Errorf("offset %d", off)
	}
	if closed, _ := r.ClosedAt.Get(); closed.Time().Location() == time.Local || !closed.Time().Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("closed %v", closed.Time())
	}

	c := decode[Crate](t, "/x/%2012", `{"crate":5}`)
	if n, _ := c.Crate.Get(); n != 12 {
		t.Errorf("crate %d", n)
	}
}

func TestUnreadableBody(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/", iotest.ErrReader(errors.New("gone")))
	req.Header.Set("Content-Type", "application/json")
	_, refusal := MustNew[Entry](Policy{MaxBytes: noBound}).Decode(req)
	if refusal == nil || refusal.Status != http.StatusBadRequest {
		t.Fatalf("refusal %+v", refusal)
	}
	rec := httptest.NewRecorder()
	refusal.Write(rec)
	if rec.Code != http.StatusBadRequest || rec.Header().Get("Content-Type") != "application/json" || rec.Body.String() != string(refusal.Body) {
		t.Errorf("wrote %d %q %s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
}

func TestNoBody(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Body = nil
	req.Header.Set("Content-Type", "application/json")
	_, refusal := MustNew[Entry](Policy{MaxBytes: noBound}).Decode(req)
	if refusal == nil || !strings.Contains(string(refusal.Body), `"kind":["The kind field is required."]`) {
		t.Fatalf("refusal %+v", refusal)
	}
}

// TestFieldHoldsNoInterface keeps Field, Number and Date plain data, so an Input of them holds no
// interface at any depth.
func TestFieldHoldsNoInterface(t *testing.T) {
	t.Parallel()

	var walk func(reflect.Type, map[reflect.Type]bool)
	walk = func(t2 reflect.Type, seen map[reflect.Type]bool) {
		if seen[t2] {
			return
		}
		seen[t2] = true
		switch t2.Kind() {
		case reflect.Interface:
			t.Errorf("%s holds an interface", t2)
		case reflect.Struct:
			for i := range t2.NumField() {
				walk(t2.Field(i).Type, seen)
			}
		case reflect.Slice, reflect.Array, reflect.Pointer:
			walk(t2.Elem(), seen)
		case reflect.Map:
			walk(t2.Key(), seen)
			walk(t2.Elem(), seen)
		}
	}
	for _, typ := range []reflect.Type{reflect.TypeFor[Entry](), reflect.TypeFor[Round](), reflect.TypeFor[Field[Date]]()} {
		walk(typ, map[reflect.Type]bool{})
	}
}

// TestPlaceholderGrowth holds what keys' own placeholders add to messages to maxGrowth: an item key
// that holds ":index" n times, under a numeric segment of 19 digits, makes a message of about three
// times the key, once for each :attribute in the line and not at all for a line without one, and
// past the bound the answer is the 500 PHP gives once memory_limit stops it.
func TestPlaceholderGrowth(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		repeat int
		line   string
		status int
	}{
		{1000, "", http.StatusUnprocessableEntity},
		{1_300_000, "", http.StatusInternalServerError},
		{1_000_000, ":attribute.", http.StatusUnprocessableEntity},
		{1_000_000, ":attribute, :attribute.", http.StatusInternalServerError},
		{1_300_000, "Invalid input.", http.StatusUnprocessableEntity},
		{1_300_000, "Invalid :attribute.", http.StatusInternalServerError},
	} {
		key := strings.Repeat(":index", c.repeat)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"kind":"sample","group":"g","weight":1,"readings":{"9223372036854775807":{"label":"a","value":1,"`+key+`":1}}}`))
		req.Header.Set("Content-Type", "application/json")
		var o Options
		if c.line != "" {
			o.Catalog = Catalog{Lines: map[string]string{"missing": c.line}}
		}
		_, refusal := MustNewWith[Entry](Policy{KnownFields: true, MaxBytes: noBound}, o).Decode(req)
		if refusal == nil || refusal.Status != c.status {
			status := http.StatusOK
			if refusal != nil {
				status = refusal.Status
			}
			t.Fatalf("%d placeholders, line %q: answered %d", c.repeat, c.line, status)
		}
		if c.line == "" && c.status == http.StatusUnprocessableEntity && strings.Count(string(refusal.Body), "9223372036854775807") != 2*c.repeat+3 {
			t.Errorf("the key's placeholders weren't filled: %.300s", refusal.Body)
		}
	}
}

// TestRuleTwiceOneMessage holds MessageBag's rule that a key never carries the same message twice.
func TestRuleTwiceOneMessage(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":5}`))
	req.Header.Set("Content-Type", "application/json")
	_, refusal := MustNew[struct {
		A Field[string] `json:"a" rules:"string|max:0|string"`
	}](Policy{MaxBytes: noBound}).Decode(req)
	want := `{"message":"The a field must be a string. (and 1 more error)","errors":{"a":["The a field must be a string.","The a field must not be greater than 0 characters."]}}`
	if refusal == nil || string(refusal.Body) != want {
		t.Fatalf("refusal %+v", refusal)
	}
}

// TestNumberedPlaceholdersStop holds indexPlaceholder to the segments that can still fill a
// placeholder: a key of many numeric segments is read up to its eleventh.
func TestNumberedPlaceholdersStop(t *testing.T) {
	key := strings.Repeat("1.", 200_000) + ":other-index"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"kind":"sample","group":"g","weight":1,"readings":{"`+key+`":{"value":1}}}`))
	req.Header.Set("Content-Type", "application/json")
	start := time.Now()
	_, refusal := MustNew[Entry](Policy{MaxBytes: noBound}).Decode(req)
	if refusal == nil || !strings.Contains(string(refusal.Body), ".1.1.label field is required.") {
		t.Fatalf("refusal %.300s", refusal.Body)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("took %v", elapsed)
	}
}

func TestNumericRulesOnALongString(t *testing.T) {
	long := strings.Repeat("0", 4<<20) + "5"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"`+long+`"}`))
	req.Header.Set("Content-Type", "application/json")
	type input struct {
		A Field[Number] `json:"a" rules:"numeric|min:1|max:9999999999"`
	}
	var got input
	var refusal *Refusal
	done := make(chan struct{})
	go func() {
		got, refusal = MustNew[input](Policy{MaxBytes: noBound}).Decode(req)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("took over 10s")
	}
	if n, ok := got.A.Get(); refusal != nil || !ok || n.Text() != long {
		t.Fatalf("refusal %+v, %d bytes", refusal, len(n.Text()))
	}
}
