package validation

import (
	"regexp"
	"unicode"
	"unicode/utf8"
)

func plainText(rules []declared) []declared {
	out := make([]declared, len(rules))
	for i, d := range rules {
		out[i] = d
		for _, r := range d.rules {
			if r.name == "string" {
				out[i].rules = append(append([]rule(nil), d.rules...), rule{name: "not_regex"})

				break
			}
		}
	}

	return out
}

// plain is not_regex's verdict on s: no character of Unicode's C, Zl or Zp, where Go's C, as
// PCRE's, takes in the unassigned code points. Like preg_match, it refuses text that isn't UTF-8.
func plain(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.In(r, unicode.C, unicode.Zl, unicode.Zp) {
			return false
		}
	}

	return true
}

var isoDate = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})?$`)

var isoDay = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// isISODate takes an offset of at most 23:59.
func isISODate(v value, dateOnly bool) bool {
	if v.k != kString {
		return false
	}
	if dateOnly && isoDay.MatchString(v.s) {
		t, ok := parseInstant(v.s)

		return ok && checkdate(t.year, t.month, t.day)
	}
	if !isoDate.MatchString(v.s) {
		return false
	}
	t, ok := parseInstant(v.s)
	h, mi, sec := atoi2(v.s[11:13]), atoi2(v.s[14:16]), atoi2(v.s[17:19])
	off := v.s[19:]
	if i := len(off) - 6; i >= 0 && (off[i] == '+' || off[i] == '-') && (atoi2(off[i+1:i+3]) > 23 || atoi2(off[i+4:]) > 59) {
		return false
	}

	return ok && checkdate(t.year, t.month, t.day) && h < 24 && mi < 60 && sec < 60
}

func atoi2(s string) int { return int(s[0]-'0')*10 + int(s[1]-'0') }

// unknown is what KnownFields adds: missing on each key of the input that the Input type
// declares in none of its rule sets, read depth first. A key the type doesn't know is refused
// whole; one it knows is read into only when the type declares keys inside it.
func (c *compiled) unknown(data *array) []declared {
	var out []declared
	var walk func(a *array, s *schema, path []key)
	walk = func(a *array, s *schema, path []key) {
		for n, k := range a.keys {
			at := append(append([]key(nil), path...), k)
			f := s.field(k)
			if f == nil && indexOf(s.confirms, k.text()) >= 0 {
				continue
			}
			if f == nil {
				out = append(out, declared{keys: at, rules: []rule{{name: "missing"}}})

				continue
			}
			v := a.vals[n]
			if v.k != kArray {
				continue
			}
			switch f.kind {
			case kindObject:
				walk(v.a, f.elem, at)
			case kindList:
				for i, item := range v.a.vals {
					if item.k == kArray && f.elem != nil {
						walk(item.a, f.elem, append(append([]key(nil), at...), v.a.keys[i]))
					}
				}
			}
		}
	}
	walk(data, c.root, nil)

	return out
}

func (s *schema) field(k key) *field {
	for i := range s.fields {
		if phpKey(s.fields[i].key) == k {
			return &s.fields[i]
		}
	}

	return nil
}
