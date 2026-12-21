package validation

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

type fieldKind uint8

const (
	kindString fieldKind = iota
	kindInt
	kindNumber
	kindDate
	kindObject
	kindList
	kindBool
	kindFile
)

type field struct {
	index int
	key   string
	kind  fieldKind
	elem  *schema   // the struct of an object, or of a list's items
	item  fieldKind // the kind of a list's items when they aren't structs
}

type schema struct {
	fields []field
	// confirms holds the keys beside the fields that a confirmed rule reads: declared, never filled.
	confirms []string
}

type compiled struct {
	root     *schema
	params   []string // route parameters, merged over the body as prepareForValidation merges them
	selector string
	base     []declared
	sets     map[string][]declared
	apps     map[string]*Rule
	chosen   map[string][]declared // the sets Options.Sets names, which RulesFor chooses
	slots    bool                  // whether a rule holds a {name} parameter
}

// rulesFor is what the FormRequest's rules() returns for this input: the base rules, then the set
// the selector names, when it is a string that is exactly one of the selector's values (a file
// never is: rules() reads input(), which holds no files), then each set ch chooses, in its order.
// A chosen set's rules for a path already given go after that path's own, at its place. Each
// {name} parameter is then ch's value for it.
func (c *compiled) rulesFor(data *array, ch Choice) ([]declared, error) {
	rules := c.base
	if c.selector != "" {
		if v, ok := data.get(phpKey(c.selector)); ok && v.k == kString {
			if set, ok := c.sets[v.s]; ok {
				rules = append(append([]declared(nil), c.base...), set...)
			}
		}
	}
	if len(ch.Sets) == 0 && !c.slots {
		return rules, nil
	}
	rules = slices.Clone(rules)
	seen := map[string]bool{}
	for _, name := range ch.Sets {
		set, ok := c.chosen[name]
		if !ok {
			return nil, fmt.Errorf("validation: RulesFor chose the set %q, which Options.Sets doesn't name", name)
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		for _, d := range set {
			if i := slices.IndexFunc(rules, func(r declared) bool { return slices.Equal(r.path, d.path) }); i >= 0 {
				rules[i].rules = append(slices.Clip(rules[i].rules), d.rules...)
			} else {
				rules = append(rules, d)
			}
		}
	}
	if !c.slots {
		return rules, nil
	}
	for i := range rules {
		rules[i].rules = slices.Clone(rules[i].rules)
		for j := range rules[i].rules {
			r := &rules[i].rules[j]
			if r.name != "min" && r.name != "max" && !r.presence() {
				continue
			}
			r.params = slices.Clone(r.params)
			for k, p := range r.params {
				if name, ok := slot(p); ok {
					n, ok := ch.Values[name]
					if !ok {
						return nil, fmt.Errorf("validation: RulesFor gave no value for {%s}", name)
					}
					r.params[k] = strconv.FormatInt(n, 10)
				}
			}
		}
	}

	return rules, nil
}

// slot reads a parameter that is a {name} placeholder.
func slot(p string) (string, bool) {
	if len(p) > 2 && p[0] == '{' && p[len(p)-1] == '}' && ruleName.MatchString(p[1:len(p)-1]) {
		return p[1 : len(p)-1], true
	}

	return "", false
}

func isSlot(p string) bool {
	_, ok := slot(p)

	return ok
}

var (
	fillerType = reflect.TypeFor[filler]()
	numberType = reflect.TypeFor[Number]()
	dateType   = reflect.TypeFor[Date]()
	int64Type  = reflect.TypeFor[int64]()
	stringType = reflect.TypeFor[string]()
	boolType   = reflect.TypeFor[bool]()
	uploadType = reflect.TypeFor[Upload]()
)

// compile reads t's tags, where a rules.<name> or items.<name> tag for each of sets holds the
// rules of a set the app chooses per request.
func compile(t reflect.Type, apps map[string]*Rule, sets ...string) (*compiled, error) {
	if t.Kind() != reflect.Struct {
		return nil, fmt.Errorf("validation: %s is not a struct", t)
	}
	c := &compiled{sets: map[string][]declared{}, apps: apps, chosen: map[string][]declared{}}
	for _, name := range sets {
		if !ruleName.MatchString(name) || c.chosen[name] != nil {
			return nil, fmt.Errorf("validation: the set %q isn't snake case, or is given twice", name)
		}
		c.chosen[name] = []declared{}
	}
	setRules := map[string][]declared{}
	var err error
	if c.root, err = c.walk(t, nil, setRules); err != nil {
		return nil, err
	}
	for name := range c.chosen {
		if _, ok := c.sets[name]; ok {
			return nil, fmt.Errorf("validation: %q is a select value and a set of Options.Sets", name)
		}
	}
	for name, rules := range setRules {
		if c.chosen[name] != nil {
			c.chosen[name] = rules

			continue
		}
		if _, ok := c.sets[name]; !ok {
			return nil, fmt.Errorf("validation: rules.%s names no value of a select tag, nor a set of Options.Sets", name)
		}
		c.sets[name] = rules
	}
	known := map[string]bool{}
	for _, d := range c.all() {
		known[strings.Join(d.path, ".")] = true
	}
	for _, d := range c.all() {
		for _, r := range d.rules {
			if r.name == "min" || r.name == "max" || r.presence() {
				c.slots = c.slots || slices.ContainsFunc(r.params, isSlot)
			}
			if r.name == "after" && (!known[r.params[0]] || strings.Contains(r.params[0], "*")) {
				return nil, fmt.Errorf("validation: after:%s names no field of %s", r.params[0], t)
			}
			if r.name == "confirmed" && r.params != nil {
				other := r.params[0]
				if other == "" || strings.ContainsAny(other, "*%") || (!known[other] && strings.Contains(other, ".")) {
					return nil, fmt.Errorf("validation: confirmed:%s names no field of %s, nor a key at its top", other, t)
				}
				if !known[other] {
					c.root.confirm(other)
				}
			}
			if r.name == "distinct" && indexOf(d.path, "*") < 0 {
				return nil, fmt.Errorf("validation: distinct on %s needs a list's items", strings.Join(d.path, "."))
			}
			if r.name == "in_array" && (!known[r.params[0]] || !strings.Contains(r.params[0], "*")) {
				return nil, fmt.Errorf("validation: in_array:%s names no list items of %s", r.params[0], t)
			}
		}
	}

	return c, nil
}

func (c *compiled) all() []declared {
	all := append([]declared(nil), c.base...)
	for _, set := range c.sets {
		all = append(all, set...)
	}
	for _, set := range c.chosen {
		all = append(all, set...)
	}

	return all
}

func (c *compiled) walk(t reflect.Type, prefix []string, setRules map[string][]declared) (*schema, error) {
	s := &schema{}
	seen := map[string]bool{}
	for i := range t.NumField() {
		sf := t.Field(i)
		where := t.String() + "." + sf.Name
		if !sf.IsExported() || !reflect.PointerTo(sf.Type).Implements(fillerType) {
			return nil, fmt.Errorf("validation: %s is not an exported validation.Field", where)
		}
		tags, err := parseTag(sf.Tag)
		if err != nil {
			return nil, fmt.Errorf("validation: %s: %w", where, err)
		}
		key, inPath := tags["json"], false
		if p, ok := tags["path"]; ok {
			if _, both := tags["json"]; both || prefix != nil {
				return nil, fmt.Errorf("validation: %s: a path tag is for a top-level field without a json tag", where)
			}
			key, inPath = p, true
		}
		if key == "" || strings.ContainsAny(key, ".*,") || seen[key] {
			return nil, fmt.Errorf("validation: %s needs a json or path key of its own, without . * or ,", where)
		}
		seen[key] = true
		path := append(append([]string(nil), prefix...), key)

		var base []rule
		sets, chosen, chosenItems := map[string][]rule{}, map[string][]rule{}, map[string][]rule{}
		for name, text := range tags {
			switch {
			case name == "rules":
				if base, err = parseRules(text, c.apps); err != nil {
					return nil, fmt.Errorf("validation: %s: %w", where, err)
				}
			case strings.HasPrefix(name, "rules."):
				into := sets
				if c.chosen[name[len("rules."):]] != nil {
					into = chosen
				}
				if into[name[len("rules."):]], err = parseRules(text, c.apps); err != nil {
					return nil, fmt.Errorf("validation: %s: %w", where, err)
				}
			case strings.HasPrefix(name, "items."):
				if c.chosen[name[len("items."):]] == nil {
					return nil, fmt.Errorf("validation: %s: %s names no set of Options.Sets", where, name)
				}
				if chosenItems[name[len("items."):]], err = parseRules(text, c.apps); err != nil {
					return nil, fmt.Errorf("validation: %s: %w", where, err)
				}
			}
		}
		if base != nil && len(sets) > 0 {
			return nil, fmt.Errorf("validation: %s has rules and rules.<value> tags: give it one or the other", where)
		}
		if values, ok := tags["select"]; ok {
			if prefix != nil || inPath || c.selector != "" || values == "" {
				return nil, fmt.Errorf("validation: %s: one top-level json field may carry select, with values", where)
			}
			c.selector = key
			for _, v := range strings.Split(values, ",") {
				if v == "" {
					return nil, fmt.Errorf("validation: %s: an empty select value", where)
				}
				c.sets[v] = nil
			}
		}

		f := field{index: i, key: key}
		elem := reflect.New(sf.Type).Interface().(filler).elem()
		groups := tagged(base, sets)
		typed := len(groups)
		groups = append(groups, tagged(nil, chosen)...)
		if len(groups) == 0 {
			return nil, fmt.Errorf("validation: %s has no rules tag", where)
		}
		fixed := ""
		for n, g := range groups {
			for _, r := range g.rules {
				if r.name == "confirmed" && r.params == nil {
					s.confirm(key + "_confirmation")
				}
			}
			// A chosen set holds beside the field's other tags, so one that fixes no type adds
			// to theirs; the last tag still needs one fixed.
			if n >= typed && (fixed != "" || n < len(groups)-1) && len(kinds(g.rules)) == 0 {
				continue
			}
			k, err := kindOf(g.rules, elem)
			if err != nil {
				return nil, fmt.Errorf("validation: %s: %s: %w", where, g.tag, err)
			}
			if fixed != "" && k != f.kind {
				return nil, fmt.Errorf("validation: %s: %s fixes another type than %s", where, g.tag, fixed)
			}
			f.kind, fixed = k, g.tag
		}
		if base != nil {
			c.base = append(c.base, declared{path: path, rules: base})
		}
		for _, name := range sortedKeys(sets) {
			setRules[name] = append(setRules[name], declared{path: path, rules: sets[name]})
		}
		for _, name := range sortedKeys(chosen) {
			setRules[name] = append(setRules[name], declared{path: path, rules: chosen[name]})
		}
		items, hasItems := tags["items"]
		scalars := f.kind == kindList && elem.Elem().Kind() != reflect.Struct
		if (hasItems || len(chosenItems) > 0) != scalars || scalars && len(sets) > 0 {
			return nil, fmt.Errorf("validation: %s: a Field[[]string] or Field[[]int64] takes an items tag beside rules, and nothing else does", where)
		}
		switch {
		case f.kind == kindList && strings.Count(strings.Join(prefix, "."), "*") > 1:
			return nil, fmt.Errorf("validation: %s is a list inside a list inside a list's items", where)
		case scalars:
			if f.item, err = c.items(items, hasItems, chosenItems, elem.Elem(), path, setRules); err != nil {
				return nil, fmt.Errorf("validation: %s: items: %w", where, err)
			}
		case f.kind == kindObject:
			f.elem, err = c.walk(elem, path, setRules)
		case f.kind == kindList:
			f.elem, err = c.walk(elem.Elem(), append(path, "*"), setRules)
		}
		if err != nil {
			return nil, err
		}
		if inPath {
			c.params = append(c.params, key)
		}
		s.fields = append(s.fields, f)
	}

	return s, nil
}

// items declares a list's items rules at <path>.*, right after the list's own, and each chosen
// set's items.<name> rules there, and returns the kind they fix. Without a base items tag that
// fixes a kind, every set fixes it, so an item is either judged by a type rule or by none.
func (c *compiled) items(text string, hasBase bool, chosen map[string][]rule, t reflect.Type, path []string, setRules map[string][]declared) (fieldKind, error) {
	var rules []rule
	if hasBase {
		var err error
		if rules, err = parseRules(text, c.apps); err != nil {
			return 0, err
		}
	}
	for _, set := range append([][]rule{rules}, slices.Collect(maps.Values(chosen))...) {
		for _, r := range set {
			if r.name == "nullable" {
				return 0, errors.New("nullable has no form in a Go slice")
			}
		}
	}
	at := append(append([]string(nil), path...), "*")
	if hasBase {
		c.base = append(c.base, declared{path: at, rules: rules})
	}
	typed := hasBase && (len(kinds(rules)) > 0 || len(chosen) == 0)
	var k fieldKind
	if typed {
		var err error
		if k, err = kindOf(rules, t); err != nil {
			return 0, err
		}
	}
	for _, name := range sortedKeys(chosen) {
		if !typed || len(kinds(chosen[name])) > 0 {
			sk, err := kindOf(chosen[name], t)
			if err != nil {
				return 0, fmt.Errorf("items.%s: %w", name, err)
			}
			k = sk
		}
		setRules[name] = append(setRules[name], declared{path: at, rules: chosen[name]})
	}

	return k, nil
}

func (s *schema) confirm(k string) {
	if indexOf(s.confirms, k) < 0 {
		s.confirms = append(s.confirms, k)
	}
}

// tagRules is one rules tag of a field. Each fixes the field's type on its own, as a set the
// selector chooses holds only its own rules.
type tagRules struct {
	tag   string
	rules []rule
}

func tagged(base []rule, sets map[string][]rule) []tagRules {
	var groups []tagRules
	if base != nil {
		groups = append(groups, tagRules{"rules", base})
	}
	for _, name := range sortedKeys(sets) {
		groups = append(groups, tagRules{"rules." + name, sets[name]})
	}

	return groups
}

func sortedKeys(m map[string][]rule) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}

	return keys
}

// kinds are the types rules fix: one, for a field's rules to hold.
func kinds(rules []rule) map[fieldKind]bool {
	kinds := map[fieldKind]bool{}
	for _, r := range rules {
		switch r.name {
		case "integer":
			kinds[kindInt] = true
		case "numeric":
			kinds[kindNumber] = true
		case "string":
			kinds[kindString] = true
		case "boolean":
			kinds[kindBool] = true
		case "in":
			if onlyText(r.params) {
				kinds[kindString] = true
			}
		case "email", "uuid", "date_format":
			kinds[kindString] = true
		case "date":
			kinds[kindDate] = true
		case "array":
			kinds[kindObject] = true
		}
	}

	return kinds
}

func kindOf(rules []rule, elem reflect.Type) (fieldKind, error) {
	kinds := kinds(rules)
	hasDate := kinds[kindDate]
	for _, r := range rules {
		if r.name == "after" && !hasDate {
			return 0, errors.New("after needs the date rule beside it")
		}
	}
	if kinds[kindInt] {
		delete(kinds, kindNumber)
	}
	if len(kinds) == 0 && elem == uploadType {
		return kindFile, nil
	}
	if len(kinds) != 1 {
		return 0, errors.New("its rules need exactly one of integer, numeric, string, boolean, date, array, or in whose values no number or bool casts to, where integer may stand beside numeric, or none for a Field[Upload]")
	}
	for k := range kinds {
		want, ok := map[fieldKind]reflect.Type{kindInt: int64Type, kindNumber: numberType, kindString: stringType, kindBool: boolType, kindDate: dateType}[k]
		switch {
		case ok && elem == want:
			return k, nil
		case k == kindObject && elem.Kind() == reflect.Struct && elem != numberType && elem != dateType:
			return kindObject, nil
		case k == kindObject && elem.Kind() == reflect.Slice && elem.Elem().Kind() == reflect.Struct,
			k == kindObject && (elem == reflect.TypeFor[[]string]() || elem == reflect.TypeFor[[]int64]()):
			return kindList, nil
		}
	}

	return 0, fmt.Errorf("its rules don't fit a Field[%s]", elem)
}

// onlyText reports whether in's values can match only a string: in compares (string) $value,
// and a number or a bool casts to a numeric text, "", INF, -INF or NAN.
func onlyText(values []string) bool {
	for _, v := range values {
		if v == "" || v == "INF" || v == "-INF" || v == "NAN" || numericString(v) {
			return false
		}
	}

	return true
}

// params is how many parameters each rule takes, where -1 is one or more, 2 is none or one, and
// -2 is exactly two.
var params = map[string]int{
	"required": 0, "sometimes": 0, "nullable": 0, "string": 0, "integer": 0, "numeric": 0,
	"array": 0, "date": 0, "in": -1, "min": 1, "max": 1, "after": 1, "boolean": 0, "confirmed": 2, "email": 2,
	"bail": 0, "uuid": 0, "date_format": 1, "between": -2, "distinct": 0, "in_array": 1,
}

func parseRules(text string, apps map[string]*Rule) ([]rule, error) {
	if text == "" {
		return nil, errors.New("an empty rules tag")
	}
	var rules []rule
	for _, part := range strings.Split(text, "|") {
		name, args, hasArgs := strings.Cut(part, ":")
		if app, ok := apps[name]; ok {
			r, err := parseRule(app, part, args, hasArgs)
			if err != nil {
				return nil, err
			}
			rules = append(rules, r)

			continue
		}
		want, ok := params[name]
		if !ok {
			return nil, fmt.Errorf("rule %q isn't carried", name)
		}
		if name == "boolean" && args == "strict" {
			want = 1
		}
		if name == "distinct" && hasArgs {
			return nil, fmt.Errorf("rule %q isn't carried: only distinct is, without strict or ignore_case", part)
		}
		r := rule{name: name}
		if hasArgs {
			r.params = strings.Split(args, ",")
		}
		switch {
		case want == 0 && hasArgs, want == 1 && len(r.params) != 1, want == -1 && !hasArgs,
			want == 2 && hasArgs && len(r.params) != 1, want == -2 && len(r.params) != 2:
			return nil, fmt.Errorf("rule %q has the wrong parameters", part)
		}
		if name == "email" && hasArgs && args != "rfc" {
			return nil, fmt.Errorf("rule %q isn't carried: only email and email:rfc are", part)
		}
		if name == "date_format" && args != "Y-m-d" {
			return nil, fmt.Errorf("rule %q isn't carried: only date_format:Y-m-d is", part)
		}
		if name == "min" || name == "max" || name == "between" {
			for _, p := range r.params {
				if _, ok := parseDecimal(p); !ok && (name == "between" || !isSlot(p)) {
					return nil, fmt.Errorf("rule %q needs a number", part)
				}
			}
		}
		rules = append(rules, r)
	}

	return rules, nil
}

// parseTag reads every key:"value" pair of a struct tag, as reflect.StructTag.Lookup reads one.
func parseTag(tag reflect.StructTag) (map[string]string, error) {
	tags := map[string]string{}
	s := string(tag)
	for {
		s = strings.TrimLeft(s, " ")
		if s == "" {
			return tags, nil
		}
		i := 0
		for i < len(s) && s[i] > ' ' && s[i] != ':' && s[i] != '"' && s[i] != 0x7f {
			i++
		}
		if i == 0 || i+1 >= len(s) || s[i] != ':' || s[i+1] != '"' {
			return nil, fmt.Errorf("a malformed tag %q", s)
		}
		name := s[:i]
		s = s[i+1:]
		i = 1
		for i < len(s) && s[i] != '"' {
			if s[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(s) {
			return nil, fmt.Errorf("a malformed tag %q", s)
		}
		v, err := strconv.Unquote(s[:i+1])
		if err != nil {
			return nil, fmt.Errorf("a malformed tag %q", s)
		}
		if _, dup := tags[name]; dup {
			return nil, fmt.Errorf("the tag %s is given twice", name)
		}
		tags[name] = v
		s = s[i+1:]
	}
}

// fill sets each field of dst from the validated input, whose dotted keys start with prefix. A
// value that doesn't fit the field's Go type, which only an item no rule judged can hold, leaves
// the field absent, unless convert refuses it.
func fill(dst reflect.Value, s *schema, node value, prefix string) error {
	for _, f := range s.fields {
		v, ok := node.a.get(phpKey(f.key))
		if !ok {
			continue
		}
		into := dst.Field(f.index).Addr().Interface().(filler)
		if v.k == kNull {
			into.setNull()

			continue
		}
		x, ok, err := convert(f, into.elem(), v, prefix+f.key)
		if err != nil {
			return err
		}
		if ok {
			into.set(x)
		}
		if ok && f.kind == kindList && f.elem == nil {
			into.setKeys(v.a.keyTexts(), v.a.isList())
		}
	}

	return nil
}

// convert is v as t, where at is v's dotted key. An item of a list of strings or int64s that t
// can't hold is an error: no rule judged it, and a Go slice has no absent item.
func convert(f field, t reflect.Type, v value, at string) (reflect.Value, bool, error) {
	switch {
	case f.kind == kindObject && v.k == kArray:
		x := reflect.New(t).Elem()

		return x, true, fill(x, f.elem, v, at+".")
	case f.kind == kindList && v.k == kArray:
		x := reflect.MakeSlice(t, v.a.len(), v.a.len())
		for n, item := range v.a.vals {
			switch {
			case f.elem == nil:
				y, ok := scalar(field{kind: f.item}, item)
				if !ok {
					return reflect.Value{}, false, fmt.Errorf("validation: %s.%s holds %s, which no rule judged and a %s can't hold",
						at, v.a.keys[n].text(), phpType(item), t)
				}
				x.Index(n).Set(y)
			case item.k == kArray:
				if err := fill(x.Index(n), f.elem, item, at+"."+v.a.keys[n].text()+"."); err != nil {
					return reflect.Value{}, false, err
				}
			}
		}

		return x, true, nil
	}
	x, ok := scalar(f, v)

	return x, ok, nil
}

func scalar(f field, v value) (reflect.Value, bool) {
	switch f.kind {
	case kindString:
		return reflect.ValueOf(v.s), v.k == kString
	case kindInt:
		n, ok := filterInt(v)

		return reflect.ValueOf(n), ok
	case kindBool:
		b, ok := boolOf(v)

		return reflect.ValueOf(b), ok
	case kindNumber:
		switch v.k {
		case kInt, kFloat:
			return reflect.ValueOf(Number{text: v.literal}), true
		case kString:
			return reflect.ValueOf(Number{text: v.s}), isNumeric(v)
		}
	case kindDate:
		if t, ok := parseInstant(v.s); ok && v.k == kString {
			return reflect.ValueOf(Date{text: v.s, unix: t.unix, nsec: t.nsec, offset: t.offset}), true
		}
	case kindFile:
		if v.k == kFile {
			return reflect.ValueOf(v.check()), true
		}
	}

	return reflect.Value{}, false
}

func phpType(v value) string {
	return [...]string{kNull: "null", kBool: "a bool", kInt: "an int", kFloat: "a float", kString: "a string", kArray: "an array", kFile: "a file"}[v.k]
}
