package validation

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/script-development/go-packages/internal/phpstr"
)

// maxKeyBytes is the bound of Laravel's TransformsRequest: past 20 MiB of keys, each counted with
// its dotted prefix, the request is answered 413.
const maxKeyBytes = 20 * 1024 * 1024

func trimmed(r rune) bool {
	return phpstr.Trimmed(r)
}

// neverTrim is TrimStrings' except list: the patterns whose keys keep their strings untrimmed.
type neverTrim struct {
	all   bool
	exact map[string]bool
	stars []string
}

// compileNeverTrim refuses a pattern that isn't UTF-8, which PHP warns on against every other key.
func compileNeverTrim(patterns []string) (*neverTrim, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	n := &neverTrim{exact: map[string]bool{}}
	for _, p := range patterns {
		switch {
		case !utf8.ValidString(p):
			return nil, errors.New("validation: NeverTrim holds a pattern that isn't UTF-8")
		case p == "*":
			n.all = true
		case strings.Contains(p, "*"):
			n.stars = append(n.stars, p)
		default:
			n.exact[p] = true
		}
	}

	return n, nil
}

// match is Str::is on the dotted key: a pattern equal to the key, or "*", matches whatever its
// bytes, and the rest only a key its /u pattern can read.
func (n *neverTrim) match(key string) bool {
	if n.all || n.exact[key] {
		return true
	}
	if !utf8.ValidString(key) {
		return false
	}
	for _, p := range n.stars {
		if starMatch(p, key) {
			return true
		}
	}

	return false
}

// starMatch is Str::is on UTF-8 text for a pattern holding "*".
func starMatch(pattern, s string) bool {
	first, rest, _ := strings.Cut(pattern, "*")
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

// middleware runs the skeleton's TrimStrings and ConvertEmptyStringsToNull over the query, when
// read, and the input, in place, and reports whether their keys together pass maxKeyBytes.
func middleware(query, a *array, keep *neverTrim) (tooLarge bool) {
	var bytes int
	if query != nil && clean(query, "", keep, &bytes) {
		return true
	}

	return clean(a, "", keep, &bytes)
}

func clean(a *array, prefix string, keep *neverTrim, bytes *int) bool {
	for n, k := range a.keys {
		name := k.text()
		*bytes += len(prefix) + len(name)
		if *bytes > maxKeyBytes {
			return true
		}
		v := &a.vals[n]
		switch v.k {
		case kArray:
			if clean(v.a, prefix+name+".", keep, bytes) {
				return true
			}
		case kString:
			if keep == nil || !keep.match(prefix+name) {
				// Str::trim falls back to PHP's trim() where its /u pattern can't read the bytes.
				if utf8.ValidString(v.s) {
					v.s = phpstr.Trim(v.s)
				} else {
					v.s = phpTrim(v.s)
				}
			}
			if v.s == "" {
				*v = value{}
			}
		}
	}

	return false
}
