package validation

import (
	"unicode/utf8"

	"github.com/script-development/go-packages/internal/phpstr"
)

// maxKeyBytes is the bound of Laravel's TransformsRequest: past 20 MiB of keys, each counted with
// its dotted prefix, the request is answered 413.
const maxKeyBytes = 20 * 1024 * 1024

func trimmed(r rune) bool {
	return phpstr.Trimmed(r)
}

// middleware runs the skeleton's TrimStrings and ConvertEmptyStringsToNull over the query, when
// read, and the input, in place, and reports whether their keys together pass maxKeyBytes.
func middleware(query, a *array) (tooLarge bool) {
	var bytes int
	if query != nil && clean(query, "", &bytes) {
		return true
	}

	return clean(a, "", &bytes)
}

func clean(a *array, prefix string, bytes *int) bool {
	for n, k := range a.keys {
		name := k.text()
		*bytes += len(prefix) + len(name)
		if *bytes > maxKeyBytes {
			return true
		}
		v := &a.vals[n]
		switch v.k {
		case kArray:
			if clean(v.a, prefix+name+".", bytes) {
				return true
			}
		case kString:
			// Str::trim falls back to PHP's trim() where its /u pattern can't read the bytes.
			if utf8.ValidString(v.s) {
				v.s = phpstr.Trim(v.s)
			} else {
				v.s = phpTrim(v.s)
			}
			if v.s == "" {
				*v = value{}
			}
		}
	}

	return false
}
