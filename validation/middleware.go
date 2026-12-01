package validation

import (
	"strings"
	"unicode/utf8"
)

// maxKeyBytes is the bound of Laravel's TransformsRequest: past 20 MiB of keys, each counted with
// its dotted prefix, the request is answered 413.
const maxKeyBytes = 20 * 1024 * 1024

// trimmed is the set Str::trim strips from both ends: PCRE's \s under /u, Laravel's invisible
// characters, and NUL. testdata/trim.json pins it as PHP computes it.
func trimmed(r rune) bool {
	switch {
	case r <= 0x20:
		return r == 0 || (r >= 0x09 && r <= 0x0D) || r == 0x20
	case r < 0x80:
		return false
	case r >= 0x2000 && r <= 0x200F, r >= 0x2060 && r <= 0x2065, r >= 0x206A && r <= 0x206F,
		r >= 0x1D173 && r <= 0x1D17A:
		return true
	}
	switch r {
	case 0x85, 0xA0, 0xAD, 0x34F, 0x61C, 0x115F, 0x1160, 0x1680, 0x17B4, 0x17B5, 0x180E,
		0x2028, 0x2029, 0x202F, 0x205F, 0x2800, 0x3000, 0x3164, 0xFEFF, 0xFFA0, 0x1D159, 0xE0020:
		return true
	}

	return false
}

func strTrim(s string) string {
	s = strings.TrimLeftFunc(s, trimmed)
	for s != "" {
		r, size := utf8.DecodeLastRuneInString(s)
		if !trimmed(r) {
			break
		}
		s = s[:len(s)-size]
	}

	return s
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
			if v.s = strTrim(v.s); v.s == "" {
				*v = value{}
			}
		}
	}

	return false
}
