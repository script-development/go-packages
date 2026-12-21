package validation

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Rule is an app's own rule, named in tags beside the built-in ones and run at its place among
// them. It answers as Laravel answers for a class implementing ValidationRule that fails with
// $fail('validation.<Key>')->translate([...]), or, with ByName, for the rule Laravel holds by
// that name in a rule string.
type Rule struct {
	// Name is the rule's name in a tag: the snake case of the class's basename (MaxBytes is
	// max_bytes), under which a FormRequest's messages() is read.
	Name string
	// Params names the rule's parameters, which a tag gives after a colon, comma-separated, as
	// many as it names: max_bytes:72 with Params {"max"}. Each fills :max, :Max and :MAX in the
	// rule's line, as translate() fills them.
	Params []string
	// Key is the rule's line in validation.php; empty, it is Name.
	Key string
	// ByName runs the rule as the one Laravel holds by Name in a rule string, with its message
	// found as a built-in rule's is, and Key and Params stay empty. regex's parameter is the rest
	// of the tag, commas included. exists and unique take the tag's comma-separated parameters, of
	// which there must be one or more, and are skipped on an attribute that already has a message.
	// image, mimes and dimensions take the tag's comma-separated parameters, and a file that failed
	// to upload fails them as "uploaded".
	ByName bool
	// Check reports whether value passes, given the attribute's dotted key and the tag's
	// parameters. value is nil, a bool, an int64, a float64, a string, an []any of an array's
	// values in order, or an Upload. It is called concurrently, and a panic in it isn't recovered.
	Check func(attribute string, value any, params []string) bool
	// CheckContext, given in place of Check, also gets the request's context and the rest of the
	// input. An error stops the rules, and Decode answers 500 with it in the Refusal's Err.
	CheckContext func(ctx context.Context, c Call) (bool, error)
}

// Call is what a Rule's CheckContext judges: Check's arguments, and the input the rules judge.
type Call struct {
	Attribute string
	Value     any
	Params    []string
	Data      Data
}

// Data is the input as the rules judge it, as a DataAwareRule's setData is given it.
type Data struct{ a *array }

// Get returns the value at a dotted key (items.0.code), as a Check's value is given, and false
// where the input holds none. A segment holding "*" finds nothing, as Laravel's data holds such a
// key under a placeholder.
func (d Data) Get(key string) (any, bool) {
	segs := strings.Split(key, ".")
	for _, s := range segs {
		if strings.Contains(s, "*") {
			return nil, false
		}
	}
	v, ok := lookup(value{k: kArray, a: d.a}, keysOf(segs))
	if !ok {
		return nil, false
	}

	return v.check(), true
}

// List returns the values of a list at a dotted key, an array whose keys are 0 to n-1 in order,
// as PHP's array_is_list asks, and false for anything else.
func (d Data) List(key string) ([]any, bool) {
	v, ok := d.Get(key)
	items, list := v.([]any)
	if !ok || !list {
		return nil, false
	}
	at, _ := lookup(value{k: kArray, a: d.a}, keysOf(strings.Split(key, ".")))
	if !at.a.isList() {
		return nil, false
	}

	return items, true
}

// Keys returns the keys of the array at a dotted key, read as Get reads it, in order: an int key
// as its decimal text, a string key as the request wrote it. Item finds each item under its key.
func (d Data) Keys(key string) ([]string, bool) {
	a, ok := d.array(key)
	if !ok {
		return nil, false
	}

	return a.keyTexts(), true
}

// Item returns the array under the key k of the array at a dotted key, k read as PHP reads an
// array key whatever it holds, dots and "*" included, and false where there is no array.
func (d Data) Item(key, k string) (Data, bool) {
	a, ok := d.array(key)
	if !ok {
		return Data{}, false
	}
	v, ok := a.get(phpKey(k))
	if !ok || v.k != kArray {
		return Data{}, false
	}

	return Data{v.a}, true
}

func (d Data) array(key string) (*array, bool) {
	segs := strings.Split(key, ".")
	for _, s := range segs {
		if strings.Contains(s, "*") {
			return nil, false
		}
	}
	v, ok := lookup(value{k: kArray, a: d.a}, keysOf(segs))

	return v.a, ok && v.k == kArray
}

// Upload is a file a form sent, as a Rule's Check sees it: its size in bytes, whether it uploaded,
// the name the client gave it after its last "/" or "\", as getClientOriginalName gives it, and
// the bytes it uploaded, none when it didn't. Bytes is the request body's own memory, capped at
// its length: keeping it keeps the body, and a change to it is seen by every later Check and by
// the filled field.
type Upload struct {
	Size     int64
	Uploaded bool
	Name     string
	Bytes    []byte `json:"-"`
}

var ruleName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

var byName = map[string]bool{"regex": true, "exists": true, "unique": true, "image": true, "mimes": true, "dimensions": true}

// presence reports whether r is one Laravel skips on an attribute that already has a message.
func (r rule) presence() bool {
	return r.app != nil && r.app.ByName && (r.name == "exists" || r.name == "unique")
}

// compileRules copies the rules and their Params, so that the app's slices can't change a
// Decoder.
func compileRules(rules []Rule, c *catalog) (map[string]*Rule, error) {
	out := map[string]*Rule{}
	for _, r := range rules {
		r.Params = slices.Clone(r.Params)
		_, builtIn := params[r.Name]
		switch {
		case !ruleName.MatchString(r.Name):
			return nil, fmt.Errorf("validation: rule name %q isn't snake case", r.Name)
		case builtIn || r.Name == "missing" || r.Name == "not_regex" || r.Name == "uploaded":
			return nil, fmt.Errorf("validation: rule %q is the package's own", r.Name)
		case out[r.Name] != nil:
			return nil, fmt.Errorf("validation: rule %q is given twice", r.Name)
		case (r.Check == nil) == (r.CheckContext == nil):
			return nil, fmt.Errorf("validation: rule %q needs one of Check and CheckContext", r.Name)
		case r.ByName && !byName[r.Name]:
			return nil, fmt.Errorf("validation: rule %q: only regex, exists, unique, image, mimes and dimensions run by name", r.Name)
		case r.ByName && (r.Key != "" || r.Params != nil):
			return nil, fmt.Errorf("validation: rule %q runs by name, without Key or Params", r.Name)
		}
		seen := map[string]bool{}
		for _, p := range r.Params {
			if !ruleName.MatchString(p) || seen[p] {
				return nil, fmt.Errorf("validation: rule %q: parameter name %q isn't snake case, or is given twice", r.Name, p)
			}
			seen[p] = true
		}
		key := r.lineKey()
		switch key {
		case "between", "gt", "gte", "lt", "lte", "max", "min", "password", "size", "custom", "attributes":
			return nil, fmt.Errorf("validation: rule %q: Laravel's line %q is an array", r.Name, key)
		}
		for k := range c.lines {
			if strings.HasPrefix(k, key+".") {
				return nil, fmt.Errorf("validation: rule %q: the Catalog holds lines under %q", r.Name, key)
			}
		}
		out[r.Name] = &r
	}

	return out, nil
}

func (r *Rule) lineKey() string {
	if r.Key == "" {
		return r.Name
	}

	return r.Key
}

// parseRule refuses a parameter that isn't ASCII, where Str::upper and Go's case mappings differ.
func parseRule(app *Rule, part, args string, hasArgs bool) (rule, error) {
	r := rule{name: app.Name, app: app}
	switch {
	case app.ByName && app.Name == "regex" && (!hasArgs || args == ""):
		return r, fmt.Errorf("rule %q needs a pattern", part)
	case app.ByName && app.Name == "regex":
		r.params = []string{args}

		return r, nil
	case app.ByName && (app.Name == "exists" || app.Name == "unique") && (!hasArgs || args == ""):
		return r, fmt.Errorf("rule %q needs a table", part)
	case app.ByName && hasArgs && args == "":
		return r, fmt.Errorf("rule %q has nothing after its colon, which Laravel's str_getcsv reads as one null", part)
	case app.ByName && strings.ContainsAny(args, `"\`):
		return r, fmt.Errorf("rule %q holds a quote or a backslash, which Laravel's str_getcsv takes away", part)
	case app.ByName && app.Name == "unique" && strings.Contains(args, "*"):
		return r, fmt.Errorf("rule %q holds a *, which Laravel fills with the item's keys", part)
	case app.ByName:
		if hasArgs {
			r.params = strings.Split(args, ",")
		}

		return r, nil
	case hasArgs:
		r.params = strings.Split(args, ",")
	}
	if len(r.params) != len(app.Params) {
		return r, fmt.Errorf("rule %q has the wrong parameters", part)
	}
	for _, p := range r.params {
		for i := 0; i < len(p); i++ {
			if p[i] >= 0x80 {
				return r, fmt.Errorf("rule %q has a parameter that isn't ASCII", part)
			}
		}
	}

	return r, nil
}

// line is validateUsingCustomRule's message before makeReplacements: the FormRequest's message,
// read under the attribute and then "<attribute>.<Name>", which Laravel skips for a file, as it
// is; else the rule's line, else "validation.<Key>", with the parameters filled as translate()
// fills them. Laravel types the attribute by its dotted name, which an item key holding "." or
// "*" doesn't lead back to.
func (r *Rule) line(v *validator, a *attribute, params []string) string {
	keys := []string{a.name}
	typed := a.name == a.enc && (a.has("numeric") || a.has("integer") || a.has("array"))
	if val, _ := lookup(v.root(), keysOf(strings.Split(a.name, "."))); typed || val.k != kFile {
		keys = append(keys, a.name+"."+r.Name)
	}
	if t, ok := v.catalog.messageAt(keys...); ok {
		return t
	}
	key := r.lineKey()
	line, ok := v.catalog.lines[key]
	if !ok {
		if line, ok = lines[key]; !ok {
			line = "validation." + key
		}
	}
	return strtr(line, replacements(r.Params, params))
}

// replacements are translate()'s: each parameter under its name, as Str::ucfirst and as
// Str::upper, where a later one takes a key an earlier one made.
func replacements(names, params []string) map[string]string {
	pairs := map[string]string{}
	for i, name := range names {
		pairs[":"+asciiUpperFirst(name)] = asciiUpperFirst(params[i])
		pairs[":"+strings.ToUpper(name)] = strings.ToUpper(params[i])
		pairs[":"+name] = params[i]
	}

	return pairs
}

// strtr is PHP's strtr with an array: at each place the longest key that matches is replaced,
// and the replaced text isn't read again.
func strtr(s string, pairs map[string]string) string {
	if len(pairs) == 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		match := ""
		for k := range pairs {
			if len(k) > len(match) && strings.HasPrefix(s[i:], k) {
				match = k
			}
		}
		if match == "" {
			b.WriteByte(s[i])
			i++

			continue
		}
		b.WriteString(pairs[match])
		i += len(match)
	}

	return b.String()
}

func asciiUpperFirst(s string) string {
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		return string(s[0]-'a'+'A') + s[1:]
	}

	return s
}

func (v value) check() any {
	switch v.k {
	case kNull:
		return nil
	case kBool:
		return v.b
	case kInt:
		return v.i
	case kFloat:
		return v.f
	case kString:
		return v.s
	case kFile:
		u := Upload{Size: v.i, Uploaded: v.b, Name: v.s}
		if v.bytes != nil {
			u.Bytes = *v.bytes
		}

		return u
	}
	items := make([]any, len(v.a.vals))
	for i, item := range v.a.vals {
		items[i] = item.check()
	}

	return items
}
