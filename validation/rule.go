package validation

import (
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
	// found as a built-in rule's is, and Key and Params stay empty. Held are regex, whose parameter
	// is the rest of the tag, commas included, and image, mimes and dimensions, whose parameters
	// are the tag's, split on commas, and which a file that failed to upload fails as "uploaded".
	ByName bool
	// Check reports whether value passes, given the attribute's dotted key and the tag's
	// parameters. value is nil, a bool, an int64, a float64, a string, an []any of an array's
	// values in order, or an Upload. It is called concurrently, and a panic in it isn't recovered.
	Check func(attribute string, value any, params []string) bool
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
	Bytes    []byte
}

var ruleName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

var heldByName = map[string]bool{"regex": true, "image": true, "mimes": true, "dimensions": true}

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
		case r.Check == nil:
			return nil, fmt.Errorf("validation: rule %q has no Check", r.Name)
		case r.ByName && !heldByName[r.Name]:
			return nil, fmt.Errorf("validation: rule %q: only regex, image, mimes and dimensions run by name", r.Name)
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
	case app.ByName && hasArgs && (args == "" || strings.Contains(args, `"`)):
		// Laravel reads these parameters with str_getcsv, which takes a quote as CSV's and an
		// empty list as one null.
		return r, fmt.Errorf("rule %q has a parameter list that is empty or holds a quote", part)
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
