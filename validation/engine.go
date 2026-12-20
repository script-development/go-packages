package validation

import (
	"context"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type rule struct {
	name   string
	params []string
	app    *Rule
}

// attribute is one key the rules judge. path holds its segments; an attribute expanded from a
// wildcard holds the item's own key, which may itself contain a dot.
type attribute struct {
	path  []key
	rules []rule
	name  string
	enc   string // the key as Laravel holds it, see placeholderKey

	pattern string // the wildcard rule an expanded attribute comes from (items.*.code)
}

func newAttribute(path []key, rules []rule) *attribute {
	segs := make([]string, len(path))
	for i, k := range path {
		segs[i] = k.text()
	}

	return &attribute{path: path, rules: rules, name: strings.Join(segs, "."), enc: placeholderKey(segs)}
}

func (a *attribute) has(name string) bool {
	for _, r := range a.rules {
		if r.name == name {
			return true
		}
	}

	return false
}

// declared is a rule from a tag: a path whose segments may hold two "*".
type declared struct {
	path  []string
	rules []rule
	keys  []key // a path of the request's own keys, which no "*" in it expands
}

type validator struct {
	data   *array
	attrs  []*attribute
	errors *array // attribute key => list of messages, as MessageBag keeps them
	failed map[string]map[string]bool
	// implicit holds every expanded attribute as Laravel writes it with its dot placeholder, so
	// that only an item key without "." or "*" shows raw in a message, and each wildcard rule that
	// expanded to one, which in_array's :other shows raw.
	implicit     map[string]bool
	isoDates     bool
	dateOnly     bool
	firstFailure bool
	catalog      *catalog
	// grown counts what placeholders in the request's own keys added to messages, and scanned
	// what bail compared; exhausted is set once either passes its bound, maxGrowth or maxScan.
	grown     int
	scanned   int
	exhausted bool
	ctx       context.Context
	err       error // a CheckContext's, which ends the rules as an exception thrown in one does
	distincts map[string]*distinctSet
	others    map[string]map[string]bool
}

// maxGrowth bounds what replacing placeholders inside a request's keys may add to its messages:
// each ":index" in a key under a numeric segment of 19 digits adds 13 bytes. PHP builds the message
// until memory_limit stops the request with a 500; this answers 500 at 16 MiB.
const maxGrowth = 16 << 20

// maxScan bounds what bail compares when an item key holding "*" is read against every key with a
// message, which grows with the square of such keys. PHP compares until max_execution_time stops
// the request; this answers 500 past 1 GiB of pattern and key bytes.
const maxScan = 1 << 30

func newValidator(data *array, rules []declared, c *catalog) *validator {
	v := &validator{
		data: data, errors: newArray(), failed: map[string]map[string]bool{}, implicit: map[string]bool{}, catalog: c,
		distincts: map[string]*distinctSet{}, others: map[string]map[string]bool{},
	}
	var wildcards []declared
	for _, d := range rules {
		switch {
		case d.keys != nil:
			v.attrs = append(v.attrs, newAttribute(d.keys, d.rules))
		case indexOf(d.path, "*") >= 0:
			wildcards = append(wildcards, d)
		default:
			v.attrs = append(v.attrs, newAttribute(keysOf(d.path), d.rules))
		}
	}
	// ValidationRuleParser drops each wildcard rule from its place and appends what it expands to,
	// so every expanded attribute comes after every explicit one.
	for _, d := range wildcards {
		v.expand(d)
	}

	return v
}

func (v *validator) expand(d declared) {
	pattern := strings.Join(d.path, ".")
	var held []*attribute
	var walk func(node value, at []key, rest []string)
	walk = func(node value, at []key, rest []string) {
		star := indexOf(rest, "*")
		prefix := append(append([]key(nil), at...), keysOf(rest[:star])...)
		items, ok := lookup(node, keysOf(rest[:star]))
		if !ok || items.k != kArray {
			return
		}
		suffix := rest[star+1:]
		for n, k := range items.a.keys {
			path := append(append(make([]key, 0, len(prefix)+1+len(suffix)), prefix...), k)
			if indexOf(suffix, "*") >= 0 {
				walk(items.a.vals[n], path, suffix)

				continue
			}
			a := newAttribute(append(path, keysOf(suffix)...), d.rules)
			a.pattern = pattern
			v.implicit[a.enc] = true
			v.implicit[pattern] = true
			// Laravel fills a path that ends in a key with null before it reads the keys, but not one
			// that ends in "*": an item that is a non-empty array is found there only through its
			// own keys, and added after every other item.
			if item := items.a.vals[n]; len(suffix) == 0 && item.k == kArray && item.a.len() > 0 {
				held = append(held, a)

				continue
			}
			v.attrs = append(v.attrs, a)
		}
	}
	walk(v.root(), nil, d.path)
	v.attrs = append(v.attrs, held...)
}

// placeholderKey is the attribute as Laravel holds it, with each "." and "*" inside a key
// replaced: by a byte valid UTF-8 never holds, where Laravel uses a random hash.
func placeholderKey(path []string) string {
	parts := make([]string, len(path))
	for i, p := range path {
		parts[i] = p
		if strings.ContainsAny(p, ".*") {
			parts[i] = placeholders.Replace(p)
		}
	}

	return strings.Join(parts, ".")
}

var placeholders = strings.NewReplacer(".", "\xffd", "*", "\xffa")

func indexOf(path []string, s string) int {
	for i, p := range path {
		if p == s {
			return i
		}
	}

	return -1
}

func (v *validator) root() value { return value{k: kArray, a: v.data} }

func (v *validator) value(a *attribute) (value, bool) { return lookup(v.root(), a.path) }

// present is Arr::has: an empty input has nothing.
func (v *validator) present(a *attribute) bool {
	if v.data.len() == 0 {
		return false
	}
	_, ok := v.value(a)

	return ok
}

func (v *validator) passes() bool {
	for _, a := range v.attrs {
		if v.firstFailure && v.errors.len() > 0 {
			break
		}
		for _, r := range a.rules {
			v.validate(a, r)
			if v.exhausted || v.err != nil {
				return false
			}
			if v.stop(a) {
				break
			}
		}
	}

	return v.errors.len() == 0
}

func (v *validator) validate(a *attribute, r rule) {
	val, _ := v.value(a)
	if v.uploadFailed(a, val) {
		v.fail(a, rule{name: "uploaded"})

		return
	}
	if !v.validatable(a, r, val) {
		return
	}
	if !v.check(a, r, val) {
		v.fail(a, r)
	}
}

// implicit rules run on a value that is absent, null or blank; required is the only one here,
// as missing only ever judges a key the request holds.
func implicitRule(r rule) bool { return r.name == "required" }

func (v *validator) validatable(a *attribute, r rule, val value) bool {
	if val.k == kString && phpTrim(val.s) == "" {
		if !implicitRule(r) {
			return false
		}
	} else if !v.present(a) && !implicitRule(r) {
		return false
	}
	if a.has("sometimes") && !v.present(a) {
		return false
	}
	if !implicitRule(r) && a.has("nullable") && v.present(a) && val.k == kNull {
		return false
	}
	// Laravel asks the message bag under the attribute as it holds it, with a placeholder for
	// each "." and "*" inside a key, which no message is under.
	if r.presence() && a.name == a.enc {
		if _, ok := v.errors.get(phpKey(a.name)); ok {
			return false
		}
	}

	return true
}

// stop is shouldStopValidating: with bail, an attribute's rules end at its first message;
// without, once required has failed on it.
func (v *validator) stop(a *attribute) bool {
	if a.has("bail") {
		return v.hasMessages(a.name)
	}

	return a.has("required") && v.failed[a.name]["required"]
}

// uploadFailed is validateAttribute's first test: a file that didn't upload fails every rule of an
// attribute that has a size rule, a file rule or an implicit one. Laravel stops the attribute
// there; each rule after it would only add the same message again.
func (v *validator) uploadFailed(a *attribute, val value) bool {
	if val.k != kFile || val.b {
		return false
	}
	for _, r := range a.rules {
		switch r.name {
		case "min", "max", "between", "required", "missing":
			return true
		case "image", "mimes", "dimensions":
			if r.app.ByName {
				return true
			}
		}
	}

	return false
}

// hasMessages is MessageBag::has: the key's own messages, or for a key holding "*", any key it
// matches as Str::is matches.
func (v *validator) hasMessages(name string) bool {
	if _, ok := v.errors.get(phpKey(name)); ok || !strings.Contains(name, "*") {
		return ok
	}
	for _, k := range v.errors.keys {
		key := k.text()
		if v.scanned += len(name) + len(key); v.scanned > maxScan {
			v.exhausted = true

			return true
		}
		if strIs(name, key) {
			return true
		}
	}

	return false
}

// strIs is Str::is, whose only wildcard is "*", any text: the first literal is a prefix and the
// last a suffix, and each between is placed leftmost, in order.
func strIs(pattern, s string) bool {
	first, rest, starred := strings.Cut(pattern, "*")
	if !starred {
		return pattern == s
	}
	last := rest
	if i := strings.LastIndexByte(rest, '*'); i >= 0 {
		rest, last = rest[:i], rest[i+1:]
	} else {
		rest = ""
	}
	if len(s) < len(first)+len(last) || !strings.HasPrefix(s, first) || !strings.HasSuffix(s, last) {
		return false
	}
	s = s[len(first) : len(s)-len(last)]
	for rest != "" {
		var lit string
		lit, rest, _ = strings.Cut(rest, "*")
		i := strings.Index(s, lit)
		if i < 0 {
			return false
		}
		s = s[i+len(lit):]
	}

	return true
}

func (v *validator) check(a *attribute, r rule, val value) bool {
	if r.app != nil && r.app.CheckContext != nil {
		ok, err := r.app.CheckContext(v.ctx, Call{Attribute: a.name, Value: val.check(), Params: r.params, Data: Data{v.data}})
		if err != nil {
			v.err = err

			return true
		}

		return ok
	}
	if r.app != nil {
		return r.app.Check(a.name, val.check(), r.params)
	}
	switch r.name {
	case "required":
		switch val.k {
		case kNull:
			return false
		case kString:
			return phpTrim(val.s) != ""
		case kArray:
			return val.a.len() > 0
		}

		return true
	case "string":
		return val.k == kString
	case "integer":
		_, ok := filterInt(val)

		return ok
	case "numeric":
		return laravelNumeric(val)
	case "array":
		return val.k == kArray
	case "boolean":
		if len(r.params) == 1 {
			return val.k == kBool
		}
		_, ok := boolOf(val)

		return ok
	case "in":
		if val.k == kArray || val.k == kFile {
			return false
		}
		s := phpString(val)
		for _, p := range r.params {
			if p == s {
				return true
			}
		}

		return false
	case "min", "max":
		size, ok := v.size(a, val)
		if !ok {
			return false
		}
		limit, _ := parseDecimal(r.params[0])
		if r.name == "min" {
			return size.cmp(limit) >= 0
		}

		return size.cmp(limit) <= 0
	case "between":
		size, ok := v.size(a, val)
		low, _ := parseDecimal(r.params[0])
		high, _ := parseDecimal(r.params[1])

		return ok && size.cmp(low) >= 0 && size.cmp(high) <= 0
	case "uuid":
		return val.k == kString && isUUID(val.s)
	case "date_format":
		return val.k == kString && isYMD(val.s)
	case "distinct":
		return v.distinct(a, val)
	case "in_array":
		return v.inArray(r.params[0], val)
	case "date":
		if v.isoDates {
			return isISODate(val, v.dateOnly)
		}

		return isDate(val)
	case "missing":
		return !v.present(a)
	case "not_regex":
		return (val.k == kString || isNumeric(val)) && plain(phpString(val))
	case "after":
		return v.after(val, r.params[0])
	case "email":
		return val.k == kString && isEmail(val.s)
	case "confirmed":
		path := append(append([]key(nil), a.path[:len(a.path)-1]...), phpKey(a.path[len(a.path)-1].text()+"_confirmation"))
		if r.params != nil {
			path = keysOf(strings.Split(r.params[0], "."))
		}
		other, _ := lookup(v.root(), path)

		return identical(val, other)
	}

	return true // sometimes, nullable, bail
}

// size is getSize, as brick/math reads it: a number's value when the attribute is numeric, an
// array's count, or the code points of a string. ok is false where brick/math refuses the text,
// or where the exponent passes Laravel's ±1000, which fails the rule.
func (v *validator) size(a *attribute, val value) (decimal, bool) {
	if laravelNumeric(val) && (a.has("numeric") || a.has("integer")) {
		var s string
		if val.k == kString {
			s = phpTrim(val.s)
		} else {
			s = phpString(val)
		}
		if i := strings.IndexAny(s, "eE"); i >= 0 {
			if e, err := strconv.ParseInt(strings.TrimPrefix(s[i+1:], "+"), 10, 64); err != nil || e > 1000 || e < -1000 {
				return decimal{}, false
			}
		}

		return parseDecimal(s)
	}
	n := 0
	switch val.k {
	case kArray:
		n = val.a.len()
	case kFile:
		return parseDecimal(floatString(float64(val.i) / 1024))
	default:
		n = mbStrlen(phpString(val))
	}
	d, _ := parseDecimal(strconv.Itoa(n))

	return d, true
}

// after is compareDates with '>': each side's timestamp, where a missing one is PHP's null and
// compares as false does.
func (v *validator) after(val value, other string) bool {
	if val.k != kString && !isNumeric(val) {
		return false
	}
	first, firstOK := timestamp(val)
	o, _ := lookup(v.root(), keysOf(strings.Split(other, ".")))
	second, secondOK := timestamp(o)
	switch {
	case !firstOK:
		return false
	case !secondOK:
		return first != 0
	}

	return first > second
}

func (v *validator) fail(a *attribute, r rule) {
	v.addMessage(a.name, v.message(a, r))
	if v.failed[a.name] == nil {
		v.failed[a.name] = map[string]bool{}
	}
	v.failed[a.name][r.name] = true
}

// addMessage is MessageBag::add: a message already under the key isn't added twice.
func (v *validator) addMessage(name, msg string) {
	k := phpKey(name)
	list, ok := v.errors.get(k)
	if !ok {
		list = value{k: kArray, a: newArray()}
		v.errors.set(k, list)
	}
	for _, m := range list.a.vals {
		if m.s == msg {
			return
		}
	}
	list.a.set(key{isInt: true, i: int64(list.a.len())}, value{k: kString, s: msg})
}

var lines = map[string]string{
	"required":    "The :attribute field is required.",
	"string":      "The :attribute field must be a string.",
	"integer":     "The :attribute field must be an integer.",
	"numeric":     "The :attribute field must be a number.",
	"array":       "The :attribute field must be an array.",
	"boolean":     "The :attribute field must be true or false.",
	"in":          "The selected :attribute is invalid.",
	"date":        "The :attribute field must be a valid date.",
	"email":       "The :attribute field must be a valid email address.",
	"missing":     "The :attribute field must be missing.",
	"not_regex":   "The :attribute field format is invalid.",
	"regex":       "The :attribute field format is invalid.",
	"after":       "The :attribute field must be a date after :date.",
	"confirmed":   "The :attribute field confirmation does not match.",
	"uploaded":    "The :attribute failed to upload.",
	"uuid":        "The :attribute field must be a valid UUID.",
	"date_format": "The :attribute field must match the format :format.",
	"distinct":    "The :attribute field has a duplicate value.",
	"in_array":    "The :attribute field must exist in :other.",
	"exists":      "The selected :attribute is invalid.",
	"unique":      "The :attribute has already been taken.",

	"image":      "The :attribute field must be an image.",
	"mimes":      "The :attribute field must be a file of type: :values.",
	"dimensions": "The :attribute field has invalid image dimensions.",

	"min.numeric": "The :attribute field must be at least :min.",
	"min.array":   "The :attribute field must have at least :min items.",
	"min.string":  "The :attribute field must be at least :min characters.",
	"min.file":    "The :attribute field must be at least :min kilobytes.",
	"max.numeric": "The :attribute field must not be greater than :max.",
	"max.array":   "The :attribute field must not have more than :max items.",
	"max.string":  "The :attribute field must not be greater than :max characters.",
	"max.file":    "The :attribute field must not be greater than :max kilobytes.",

	"between.numeric": "The :attribute field must be between :min and :max.",
	"between.array":   "The :attribute field must have between :min and :max items.",
	"between.string":  "The :attribute field must be between :min and :max characters.",
	"between.file":    "The :attribute field must be between :min and :max kilobytes.",
}

// line is getMessage: the FormRequest's own message, then the catalog's custom line for the
// attribute and rule, typed first for a size rule, then the catalog's line for the rule, then
// Laravel 13's English one.
func (v *validator) line(a *attribute, r rule) string {
	if r.app != nil && !r.app.ByName {
		return r.app.line(v, a, r.params)
	}
	if t, ok := v.catalog.message(a.name, r.name); ok {
		return t
	}
	key := r.name
	if r.name == "min" || r.name == "max" || r.name == "between" {
		typ := "string"
		switch val, _ := v.value(a); {
		case a.has("numeric") || a.has("integer"):
			typ = "numeric"
		case a.has("array"):
			typ = "array"
		case val.k == kFile:
			typ = "file"
		}
		// Laravel types the custom key by the rules under the attribute's name, which an item
		// key holding "." or "*" keeps none of.
		custom := typ
		if a.name != a.enc {
			custom = "string"
		}
		if t, ok := v.catalog.customLine(a.name + "." + r.name + "." + custom); ok {
			return t
		}
		key += "." + typ
	}
	if t, ok := v.catalog.customLine(a.name + "." + r.name); ok {
		return t
	}
	if t, ok := v.catalog.lines[key]; ok {
		return t
	}

	return lines[key]
}

// message is makeReplacements over line: the attribute's placeholders and :input are held apart
// while the numbered placeholders and the rule's own are replaced, so that neither the displayable
// attribute nor the value is read for a placeholder again.
func (v *validator) message(a *attribute, r rule) string {
	line := v.line(a, r)
	key := a.name
	values := map[string]string{}
	// The expansion counts against maxGrowth once for each copy the line shows, and not at all for a
	// line that shows none, since no copy of it reaches the answer.
	if copies := strings.Count(line, ":attribute") + strings.Count(line, ":ATTRIBUTE") + strings.Count(line, ":Attribute"); copies > 0 {
		written := v.displayable(key)
		shown := v.indexPlaceholder("", written, key, "index", func(n int64) string { return strconv.FormatInt(n, 10) })
		shown = v.indexPlaceholder("", shown, key, "position", func(n int64) string { return strconv.FormatInt(n+1, 10) })
		shown = v.indexPlaceholder("", shown, key, "ordinal-position", func(n int64) string { return ordinal(n + 1) })
		if v.grown += (copies - 1) * (len(shown) - len(written)); v.grown > maxGrowth {
			v.exhausted = true
		}
		values[":attribute"], values[":ATTRIBUTE"], values[":Attribute"] = shown, strings.ToUpper(shown), ucfirst(shown)
	}
	if strings.Contains(line, ":input") {
		if val, _ := v.value(a); val.k != kArray && val.k != kFile {
			values[":input"] = displayableValue(val)
		}
	}
	parts, held := holdPlaceholders(line, values)
	for i, m := range parts {
		replace := func(m, old, repl string) string { return v.fill(parts[i], m, old, repl, strings.Index) }
		m = v.indexPlaceholder(parts[i], m, key, "index", func(n int64) string { return strconv.FormatInt(n, 10) })
		m = v.indexPlaceholder(parts[i], m, key, "position", func(n int64) string { return strconv.FormatInt(n+1, 10) })
		m = v.indexPlaceholder(parts[i], m, key, "ordinal-position", func(n int64) string { return ordinal(n + 1) })
		switch r.name {
		case "min":
			m = replace(m, ":min", r.params[0])
		case "max":
			m = replace(m, ":max", r.params[0])
		case "between":
			m = replace(m, ":min", r.params[0])
			m = replace(m, ":max", r.params[1])
		case "date_format":
			m = replace(m, ":format", r.params[0])
		case "in":
			joined := strings.Join(r.params, ", ")
			titled := make([]string, len(r.params))
			for j, p := range r.params {
				titled[j] = ucfirst(p)
			}
			m = strtr(m, map[string]string{":values": joined, ":VALUES": strings.ToUpper(joined), ":Values": strings.Join(titled, ", ")})
		case "after":
			m = replace(m, ":date", v.displayable(r.params[0]))
		case "in_array":
			other := v.displayable(r.params[0])
			m = strtr(m, map[string]string{":other": other, ":OTHER": strings.ToUpper(other), ":Other": ucfirst(other)})
		case "mimes":
			if r.app.ByName {
				m = replace(m, ":values", strings.Join(r.params, ", "))
			}
		case "dimensions":
			if r.app.ByName {
				for _, p := range namedParameters(r.params) {
					m = replace(m, ":"+p[0], p[1])
				}
			}
		}
		parts[i] = m
	}
	var b strings.Builder
	for i, p := range parts {
		b.WriteString(p)
		if i < len(held) {
			b.WriteString(held[i])
		}
	}

	return b.String()
}

// holdPlaceholders is the strtr that makeReplacements swaps each placeholder in values out with:
// the line's text between them, and the value of each, in order.
func holdPlaceholders(line string, values map[string]string) (parts, held []string) {
	last := 0
	for i := 0; i < len(line); {
		if line[i] != ':' {
			i++

			continue
		}
		match := ""
		for k := range values {
			if len(k) > len(match) && strings.HasPrefix(line[i:], k) {
				match = k
			}
		}
		if match == "" {
			i++

			continue
		}
		parts = append(parts, line[last:i])
		held = append(held, values[match])
		i += len(match)
		last = i
	}

	return append(parts, line[last:]), held
}

// namedParameters is parseNamedParameters: each parameter split at its first "=", a key given
// again keeping its first place and taking the later value, and a value without "=" null, which
// str_replace takes as "".
func namedParameters(params []string) [][2]string {
	var out [][2]string
	at := map[string]int{}
	for _, p := range params {
		k, val, _ := strings.Cut(p, "=")
		if i, ok := at[k]; ok {
			out[i][1] = val

			continue
		}
		at[k] = len(out)
		out = append(out, [2]string{k, val})
	}

	return out
}

// fill is str_replace, counting against maxGrowth only what it adds at matches in the request's
// text: each match the line itself holds is credited first.
func (v *validator) fill(line, m, old, repl string, index func(string, string) int) string {
	if d := len(repl) - len(old); d > 0 {
		own := line
		if index == nil {
			own = asciiLower(line)
		}
		v.grown -= d * strings.Count(own, old)
	}

	return v.replaceFunc(m, old, repl, index)
}

func (v *validator) replaceFunc(m, old, repl string, index func(string, string) int) string {
	if v.exhausted {
		return m
	}
	search := m
	if index == nil {
		search, index = asciiLower(m), strings.Index
	}
	var b strings.Builder
	last := 0
	for {
		i := index(search[last:], old)
		if i < 0 {
			break
		}
		if v.grown += len(repl) - len(old); v.grown > maxGrowth {
			v.exhausted = true

			return m
		}
		b.WriteString(m[last : last+i])
		b.WriteString(repl)
		last += i + len(old)
	}
	if last == 0 {
		return m
	}
	b.WriteString(m[last:])

	return b.String()
}

// displayable is getDisplayableAttribute: the catalog's name, else an expanded attribute as it is,
// and anything else snake-cased with "_" as a space.
func (v *validator) displayable(key string) string {
	if name, ok := v.catalog.attribute(key); ok {
		return name
	}
	if v.implicit[key] {
		return key
	}

	return strings.ReplaceAll(snake(key), "_", " ")
}

func displayableValue(val value) string {
	switch val.k {
	case kBool:
		if val.b {
			return "true"
		}

		return "false"
	case kNull:
		return "empty"
	}

	return phpString(val)
}

// snake is Str::snake: unchanged when every byte is a lower-case ASCII letter; otherwise words
// capitalised, PCRE's Unicode whitespace dropped, "_" put before each A-Z that follows a
// character, and the whole lower-cased.
func snake(s string) string {
	lower := s != ""
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			lower = false

			break
		}
	}
	if lower {
		return s
	}
	var b strings.Builder
	start := true
	for _, r := range s {
		if r < utf8.RuneSelf && start && r >= 'a' && r <= 'z' {
			r -= 'a' - 'A'
		}
		start = r == ' ' || (r >= '\t' && r <= '\r')
		if pcreSpace(r) {
			continue
		}
		if b.Len() > 0 && r >= 'A' && r <= 'Z' {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}

	return strings.Map(unicode.ToLower, b.String())
}

// pcreSpace is \s under PCRE2 10.42 with /u; testdata/trim.json pins it.
func pcreSpace(r rune) bool {
	switch {
	case r >= 0x09 && r <= 0x0D, r == 0x20, r == 0x85, r == 0xA0, r == 0x1680, r == 0x180E,
		r >= 0x2000 && r <= 0x200A, r == 0x2028, r == 0x2029, r == 0x202F, r == 0x205F, r == 0x3000:
		return true
	}

	return false
}

func ucfirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if size == 0 {
		return s
	}

	return string(unicode.ToTitle(r)) + s[size:]
}

var positionWords = []string{"first", "second", "third", "fourth", "fifth", "sixth", "seventh", "eighth", "ninth", "tenth"}

// indexPlaceholder is replaceIndexOrPositionPlaceholder: each numeric segment of the key, in
// turn, fills ":first-<name>", ":second-<name>" and so on, and the first also fills ":<name>",
// case-insensitively. From the eleventh on, every segment fills ":other-<name>", which only the
// eleventh can still find.
func (v *validator) indexPlaceholder(line, m, key, name string, format func(int64) string) string {
	lower := asciiLower(m)
	if !strings.Contains(lower, ":"+name) && !strings.Contains(lower, "-"+name) {
		return m
	}
	nth := 1
	for rest, more := key, true; more && nth <= len(positionWords)+1; {
		var seg string
		seg, rest, more = strings.Cut(rest, ".")
		if !numericString(seg) {
			continue
		}
		n := phpIntCast(seg)
		if nth == 1 {
			m = v.fill(line, m, ":"+name, format(n), nil)
		}
		word := "other"
		if nth <= len(positionWords) {
			word = positionWords[nth-1]
		}
		m = v.fill(line, m, ":"+word+"-"+name, format(n), nil)
		nth++
	}

	return m
}

// asciiLower is PHP 8's strtolower: A-Z only, so every byte keeps its place.
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}

	return string(b)
}

// phpIntCast is (int) on a numeric string: its integer part, saturated to int64.
func phpIntCast(s string) int64 {
	s = strings.TrimLeft(s, " \t\n\r\v\f")
	f, err := strconv.ParseFloat(strings.TrimRight(s, " \t\n\r\v\f"), 64)
	if err != nil && f == 0 {
		return 0
	}
	if n, err := strconv.ParseInt(strings.TrimRight(s, " \t\n\r\v\f"), 10, 64); err == nil {
		return n
	}
	switch {
	case f >= 9.2233720368547758e18:
		return 1<<63 - 1
	case f <= -9.2233720368547758e18:
		return -1 << 63
	}

	return int64(f)
}

// ordinal is NumberFormatter's English ordinal: grouped digits and st, nd, rd or th, and a minus
// sign (U+2212) on a negative.
func ordinal(n int64) string {
	digits := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(digits, "-")
	digits = strings.TrimPrefix(digits, "-")
	var b strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	suffix := "th"
	if m := abs(n) % 100; m < 11 || m > 13 {
		switch abs(n) % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	if neg {
		return "\u2212" + b.String() + suffix
	}

	return b.String() + suffix
}

func abs(n int64) int64 {
	if n < 0 {
		return -n
	}

	return n
}

// validated is Validator::validated() with unvalidated array keys excluded, Laravel's default:
// each attribute's value set at its path, except an array whose children have rules of their own.
func (v *validator) validated() *array {
	arrays, parents := map[string]bool{}, map[string]bool{}
	for _, a := range v.attrs {
		if a.has("array") {
			arrays[a.enc] = true
		}
	}
	for _, a := range v.attrs {
		for i := range len(a.enc) {
			if a.enc[i] == '.' && arrays[a.enc[:i]] {
				parents[a.enc[:i]] = true
			}
		}
	}
	results := newArray()
	for _, a := range v.attrs {
		val, ok := v.value(a)
		if !ok || (val.k != kNull && parents[a.enc]) {
			continue
		}
		set(results, a.path, val)
	}

	return results
}

// set is Arr::set: each step that isn't an array becomes an empty one.
func set(a *array, path []key, val value) {
	for _, k := range path[:len(path)-1] {
		next, ok := a.get(k)
		if !ok || next.k != kArray {
			next = value{k: kArray, a: newArray()}
			a.set(k, next)
		}
		a = next.a
	}
	a.set(path[len(path)-1], val)
}

// summary is ValidationException's message: the first error, and how many more there are.
func summary(errors *array, c *catalog) string {
	var all []string
	for _, list := range errors.vals {
		for _, m := range list.a.vals {
			all = append(all, m.s)
		}
	}
	if len(all) == 0 {
		return "The given data was invalid."
	}
	if n := len(all) - 1; n > 0 {
		return all[0] + " " + c.moreErrors(n)
	}

	return all[0]
}

// isUUID is Str::isUuid without a version: 8-4-4-4-12 ASCII hex digits.
func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F'):
			return false
		}
	}

	return true
}
