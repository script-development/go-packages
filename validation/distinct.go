package validation

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// leaf is one entry of Arr::dot over the input: a value that isn't an array, or an empty array,
// under its dotted key as Laravel holds it, with each "." and "*" inside a key replaced. utf8 is
// whether each key on its path is UTF-8.
type leaf struct {
	key  string
	utf8 bool
	v    value
}

func leaves(v value, prefix string, valid bool, out []leaf) []leaf {
	if v.k != kArray || v.a.len() == 0 {
		return append(out, leaf{prefix, valid, v})
	}
	for n, k := range v.a.keys {
		t := k.text()
		out = leaves(v.a.vals[n], prefix+"."+placeholderKey([]string{t}), valid && utf8.ValidString(t), out)
	}

	return out
}

// inArray is in_array:other, strict as 13.46.0's validateInArray: the value is === one of the
// values Arr::dot holds under other's leading explicit path at a key Str::is matches to other.
func (v *validator) inArray(other string, val value) bool {
	set, ok := v.others[other]
	if !ok {
		set = map[string]bool{}
		lead := strings.TrimRight(other[:strings.IndexByte(other, '*')], ".")
		if root, found := lookup(v.root(), keysOf(strings.Split(lead, "."))); found {
			for _, l := range leaves(root, placeholderKey(strings.Split(lead, ".")), true, nil) {
				// Str::is matches with /u, so a key that isn't UTF-8 matches nothing.
				if l.utf8 && strIs(other, l.key) {
					if id, ok := strictIdentity(l.v); ok {
						set[id] = true
					}
				}
			}
		}
		v.others[other] = set
	}
	id, ok := strictIdentity(val)

	return ok && set[id]
}

// strictIdentity keys a value so that two keys are equal where PHP's === holds. A file and an
// array with items have none: no other value is === to them.
func strictIdentity(v value) (string, bool) {
	switch v.k {
	case kNull:
		return "N", true
	case kBool:
		return "b" + strconv.FormatBool(v.b), true
	case kInt:
		return "i" + strconv.FormatInt(v.i, 10), true
	case kFloat:
		return "f" + strconv.FormatUint(math.Float64bits(v.f+0), 10), true
	case kString:
		return "s" + v.s, true
	case kArray:
		return "a", v.a.len() == 0
	}

	return "", false
}

// distinctSet is what 13.46.0's distinct reads for one wildcard rule: every value Arr::dot holds
// at a key the rule's path matches, each "*" one key, grouped as getLooseDistinctValueGroups
// groups them, so that a value is compared only with those that may equal it.
type distinctSet struct {
	keys    []string
	vals    []value
	groups  map[string][]int
	equalTo map[string][]int
}

func (v *validator) distinct(a *attribute, val value) bool {
	set, ok := v.distincts[a.pattern]
	if !ok {
		set = v.distinctSet(a)
		v.distincts[a.pattern] = set
	}
	_, compare := distinctGroups(val)
	for _, g := range compare {
		candidates := set.groups[g]
		if id, isEqualTo := strings.CutPrefix(g, "equal-to:"); isEqualTo {
			equal, ok := set.equalTo[id]
			if !ok {
				for n := range set.vals {
					if looseEqual(set.vals[n], val) {
						equal = append(equal, n)
					}
				}
				set.equalTo[id] = equal
			}
			candidates = equal
		}
		for _, n := range candidates {
			if set.keys[n] != a.enc && looseEqual(set.vals[n], val) {
				return false
			}
		}
	}

	return true
}

func (v *validator) distinctSet(a *attribute) *distinctSet {
	set := &distinctSet{groups: map[string][]int{}, equalTo: map[string][]int{}}
	counts := map[string]map[string]int{}
	var walk func(node value, rest, at []string)
	walk = func(node value, rest, at []string) {
		if len(rest) == 0 {
			if node.k == kArray && node.a.len() > 0 {
				return
			}
			set.keys = append(set.keys, placeholderKey(at))
			set.vals = append(set.vals, node)
			own, _ := distinctGroups(node)
			for g, id := range own {
				if counts[g] == nil {
					counts[g] = map[string]int{}
				}
				if counts[g][id]++; counts[g][id] <= 2 {
					set.groups[g] = append(set.groups[g], len(set.vals)-1)
				}
			}

			return
		}
		if node.k != kArray {
			return
		}
		if rest[0] != "*" {
			if child, ok := node.a.get(keysOf(rest[:1])[0]); ok {
				walk(child, rest[1:], append(at[:len(at):len(at)], rest[0]))
			}

			return
		}
		for n, k := range node.a.keys {
			walk(node.a.vals[n], rest[1:], append(at[:len(at):len(at)], k.text()))
		}
	}
	walk(v.root(), strings.Split(a.pattern, "."), nil)

	return set
}

// distinctGroups is getLooseDistinctValueGroups: the groups a value belongs to, each with the
// identity it is counted under, and the groups whose values it is compared with. A number below
// 2^53 is grouped as a larger one is, where Laravel puts it in one group by its float: both
// compare it with the same values.
func distinctGroups(v value) (own map[string]string, compare []string) {
	var f float64
	switch v.k {
	case kString:
		n, ok := phpNumber(v.s)
		if !ok {
			return map[string]string{"string:" + v.s: ""}, []string{"string:" + v.s, "any"}
		}
		f = n.f
	case kInt:
		f = float64(v.i)
	case kFloat:
		if math.IsInf(v.f, 0) {
			return distinctIdentity(v)
		}
		f = v.f
	default:
		return distinctIdentity(v)
	}
	fk := strconv.FormatUint(math.Float64bits(f+0), 10)
	var typ string
	var exact []string
	switch {
	case v.k == kInt:
		typ, exact = "int", []string{"exact:integer:" + strconv.FormatInt(v.i, 10)}
	case v.k == kFloat:
		typ = "float"
	default:
		n, _ := phpNumber(v.s)
		switch {
		case n.isInt:
			typ, exact = "integer-string", []string{"exact:integer:" + strconv.FormatInt(n.i, 10)}
		case math.IsInf(n.f, 0) || integerText(v.s):
			typ, exact = "overflowing-string", []string{"exact:string:" + v.s}
		default:
			typ = "float"
		}
	}
	asFloats := map[string][]string{
		"int":                {"float", "overflowing-string"},
		"integer-string":     {"float"},
		"overflowing-string": {"float", "int"},
		"float":              {"float", "int", "integer-string", "overflowing-string"},
	}[typ]
	own = map[string]string{typ + ":" + fk: ""}
	for _, e := range exact {
		own[e] = ""
	}
	compare = append([]string(nil), exact...)
	for _, t := range asFloats {
		compare = append(compare, t+":"+fk)
	}

	return own, append(compare, "any")
}

// distinctIdentity is the group of a value that is neither text, a whole number nor a finite
// float: it is counted under its identity among "any", and compared with what equals it.
func distinctIdentity(v value) (map[string]string, []string) {
	var id string
	switch v.k {
	case kNull:
		id = "N;"
	case kBool:
		id = "b:" + map[bool]string{false: "0", true: "1"}[v.b] + ";"
	case kArray:
		id = "array"
		if v.a.len() == 0 {
			id = "array:empty"
		}
	case kFloat:
		id = "d:" + floatString(v.f) + ";"
	case kFile:
		id = "file:" + v.literal
	}

	return map[string]string{"any": id}, []string{"equal-to:" + id}
}

// integerText is /^\s*[+-]?\d+\s*\z/ without /u.
func integerText(s string) bool {
	s = strings.TrimRight(strings.TrimLeft(s, " \t\n\v\f\r"), " \t\n\v\f\r")
	s = strings.TrimLeft(s[:min(1, len(s))], "+-") + s[min(1, len(s)):]
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}

	return true
}

// number is what is_numeric_string reads from a numeric string: an int, or a float, with past
// set for a text whose whole part is past int64, which it reads from 20 digits as a float.
type number struct {
	isInt bool
	i     int64
	f     float64
	past  bool
}

func phpNumber(s string) (number, bool) {
	if !numericString(s) {
		return number{}, false
	}
	t := strings.TrimRight(strings.TrimLeft(s, " \t\n\v\f\r"), " \t\n\v\f\r")
	f, _ := strconv.ParseFloat(t, 64)
	whole := strings.TrimLeft(strings.TrimLeft(t, "+-"), "0")
	digits := len(whole) - len(strings.TrimLeft(whole, "0123456789"))
	if integerText(t) {
		if i, err := strconv.ParseInt(t, 10, 64); err == nil {
			return number{isInt: true, i: i, f: float64(i)}, true
		}

		return number{f: f, past: true}, true
	}
	if digits >= 20 {
		return number{f: f, past: true}, true
	}

	return number{f: f}, true
}

// looseEqual is PHP 8's == between two values distinct's groups compare. An array with items is
// only ever beside values that aren't, so two arrays are equal only when both are empty. A file is
// only ever beside text, null and arrays, as a form sends them, and equals none of them.
func looseEqual(a, b value) bool {
	switch {
	case a.k == kFile || b.k == kFile:
		return a.k == b.k && a.literal == b.literal
	case a.k == kBool || b.k == kBool:
		return truthy(a) == truthy(b)
	case a.k == kNull && b.k == kNull:
		return true
	case a.k == kNull:
		return nullEqual(b)
	case b.k == kNull:
		return nullEqual(a)
	case a.k == kArray || b.k == kArray:
		return a.k == b.k && a.a.len() == 0 && b.a.len() == 0
	case a.k == kString && b.k == kString:
		return stringsEqual(a.s, b.s)
	case a.k == kString:
		return numberEqualsString(b, a.s)
	case b.k == kString:
		return numberEqualsString(a, b.s)
	}

	return floatOf(a) == floatOf(b)
}

func floatOf(v value) float64 {
	if v.k == kInt {
		return float64(v.i)
	}

	return v.f
}

func truthy(v value) bool {
	switch v.k {
	case kBool:
		return v.b
	case kInt:
		return v.i != 0
	case kFloat:
		return v.f != 0
	case kString:
		return v.s != "" && v.s != "0"
	case kArray:
		return v.a.len() > 0
	}

	return false
}

// nullEqual is null == v: a string compares with "", anything else as a bool.
func nullEqual(v value) bool {
	if v.k == kString {
		return v.s == ""
	}

	return !truthy(v)
}

// numberEqualsString is compare_longs_to_string and compare_doubles_to_string: a numeric string
// compares as a number, any other with the number's text.
func numberEqualsString(v value, s string) bool {
	n, ok := phpNumber(s)
	switch {
	case !ok:
		return phpString(v) == s
	}

	return floatOf(v) == n.f
}

// stringsEqual is zendi_smart_str_equals: two numeric strings compare as numbers, except two
// past int64 at the same float, which compare as text.
func stringsEqual(s1, s2 string) bool {
	n1, ok1 := phpNumber(s1)
	n2, ok2 := phpNumber(s2)
	switch {
	case !ok1 || !ok2:
		return s1 == s2
	case n1.past && n2.past && n1.f == n2.f:
		return s1 == s2
	}

	return n1.f == n2.f
}
