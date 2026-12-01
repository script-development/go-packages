package validation

import (
	"github.com/script-development/go-packages/internal/phpstr"
)

// maxKeyBytes is the bound of Laravel's TransformsRequest: past 20 MiB of keys, each counted with
// its dotted prefix, the request is answered 413.
const maxKeyBytes = 20 * 1024 * 1024

func trimmed(r rune) bool {
	return phpstr.Trimmed(r)
}

// middleware runs the skeleton's TrimStrings and ConvertEmptyStringsToNull over the input, in
// place, and reports whether its keys pass maxKeyBytes.
func middleware(a *array) (tooLarge bool) {
	var bytes int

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
			if v.s = phpstr.Trim(v.s); v.s == "" {
				*v = value{}
			}
		}
	}

	return false
}
