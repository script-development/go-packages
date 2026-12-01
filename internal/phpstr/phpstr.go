// Package phpstr holds PHP and Laravel string behaviour that more than one package of this module
// ports.
package phpstr

import (
	"strings"
	"unicode/utf8"
)

// Trimmed is the set Str::trim strips from both ends: PCRE's \s under /u, Laravel's invisible
// characters, and NUL. validation's testdata/trim.json pins it as PHP computes it.
func Trimmed(r rune) bool {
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

// Trim is Laravel's Str::trim.
func Trim(s string) string {
	s = strings.TrimLeftFunc(s, Trimmed)
	for s != "" {
		r, size := utf8.DecodeLastRuneInString(s)
		if !Trimmed(r) {
			break
		}
		s = s[:len(s)-size]
	}

	return s
}
