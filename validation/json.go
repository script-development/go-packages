package validation

import (
	"math"
	"strconv"
	"unicode/utf16"
	"unicode/utf8"
)

// maxDepth is how deep json_decode's default depth of 512 lets arrays and objects nest: it counts
// the values inside the innermost one too, so 511 nest and 512 don't.
const maxDepth = 511

// input is the request data as Laravel's Request::json() builds it: an array cast of json_decode
// on the body, or an empty array when the body trims to nothing. A body json_decode refuses, for
// invalid UTF-8, a lone surrogate, too deep a nesting or bad syntax, is an empty input, and a
// top-level scalar becomes [0 => scalar].
func input(body []byte) *array {
	if phpTrim(string(body)) == "" {
		return newArray()
	}
	p := parser{s: body}
	p.space()
	v, ok := p.value(0)
	p.space()
	if !ok || p.i != len(p.s) {
		return newArray()
	}
	switch v.k {
	case kArray:
		return v.a
	case kNull:
		return newArray()
	}
	a := newArray()
	a.set(key{isInt: true}, v)

	return a
}

type parser struct {
	s []byte
	i int
}

func (p *parser) space() {
	for p.i < len(p.s) {
		switch p.s[p.i] {
		case ' ', '\t', '\n', '\r':
			p.i++
		default:
			return
		}
	}
}

func (p *parser) literal(word string) bool {
	if len(p.s)-p.i < len(word) || string(p.s[p.i:p.i+len(word)]) != word {
		return false
	}
	p.i += len(word)

	return true
}

// value parses one JSON value. depth counts the arrays and objects around it, and an array or
// object past maxDepth is refused before it is entered.
func (p *parser) value(depth int) (value, bool) {
	if p.i >= len(p.s) {
		return value{}, false
	}
	switch c := p.s[p.i]; {
	case c == '{' || c == '[':
		if depth >= maxDepth {
			return value{}, false
		}
		if c == '{' {
			return p.object(depth + 1)
		}

		return p.list(depth + 1)
	case c == '"':
		s, ok := p.str()

		return value{k: kString, s: s}, ok
	case c == 't':
		return value{k: kBool, b: true}, p.literal("true")
	case c == 'f':
		return value{k: kBool}, p.literal("false")
	case c == 'n':
		return value{}, p.literal("null")
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	}

	return value{}, false
}

func (p *parser) object(depth int) (value, bool) {
	p.i++
	a := newArray()
	p.space()
	if p.i < len(p.s) && p.s[p.i] == '}' {
		p.i++

		return value{k: kArray, a: a}, true
	}
	for {
		p.space()
		if p.i >= len(p.s) || p.s[p.i] != '"' {
			return value{}, false
		}
		k, ok := p.str()
		if !ok {
			return value{}, false
		}
		p.space()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			return value{}, false
		}
		p.i++
		p.space()
		v, ok := p.value(depth)
		if !ok {
			return value{}, false
		}
		a.set(phpKey(k), v)
		p.space()
		if p.i >= len(p.s) {
			return value{}, false
		}
		switch p.s[p.i] {
		case ',':
			p.i++
		case '}':
			p.i++

			return value{k: kArray, a: a}, true
		default:
			return value{}, false
		}
	}
}

func (p *parser) list(depth int) (value, bool) {
	p.i++
	a := newArray()
	p.space()
	if p.i < len(p.s) && p.s[p.i] == ']' {
		p.i++

		return value{k: kArray, a: a}, true
	}
	for n := int64(0); ; n++ {
		p.space()
		v, ok := p.value(depth)
		if !ok {
			return value{}, false
		}
		a.set(key{isInt: true, i: n}, v)
		p.space()
		if p.i >= len(p.s) {
			return value{}, false
		}
		switch p.s[p.i] {
		case ',':
			p.i++
		case ']':
			p.i++

			return value{k: kArray, a: a}, true
		default:
			return value{}, false
		}
	}
}

func (p *parser) digits() int {
	start := p.i
	for p.i < len(p.s) && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
	}

	return p.i - start
}

// number keeps an integer that fits int64 as an int, and parses anything else as a float, which
// overflows to INF as zend_strtod does.
func (p *parser) number() (value, bool) {
	start := p.i
	if p.s[p.i] == '-' {
		p.i++
	}
	if p.i >= len(p.s) {
		return value{}, false
	}
	if p.s[p.i] == '0' {
		p.i++
	} else if p.digits() == 0 {
		return value{}, false
	}
	isFloat := false
	if p.i < len(p.s) && p.s[p.i] == '.' {
		p.i++
		if p.digits() == 0 {
			return value{}, false
		}
		isFloat = true
	}
	if p.i < len(p.s) && (p.s[p.i] == 'e' || p.s[p.i] == 'E') {
		p.i++
		if p.i < len(p.s) && (p.s[p.i] == '+' || p.s[p.i] == '-') {
			p.i++
		}
		if p.digits() == 0 {
			return value{}, false
		}
		isFloat = true
	}
	lit := string(p.s[start:p.i])
	if !isFloat {
		if n, err := strconv.ParseInt(lit, 10, 64); err == nil {
			return value{k: kInt, i: n, literal: lit}, true
		}
	}
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil && !math.IsInf(f, 0) {
		return value{}, false
	}

	return value{k: kFloat, f: f, literal: lit}, true
}

func hex4(b []byte) (rune, bool) {
	if len(b) < 4 {
		return 0, false
	}
	var r rune
	for _, c := range b[:4] {
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}

	return r, true
}

// str parses a string as PHP's scanner does: valid UTF-8 only, no raw control characters, and a
// \u surrogate only as half of a pair.
func (p *parser) str() (string, bool) {
	p.i++
	var out []byte
	start := p.i
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch {
		case c == '"':
			out = append(out, p.s[start:p.i]...)
			p.i++

			return string(out), true
		case c < 0x20:
			return "", false
		case c == '\\':
			out = append(out, p.s[start:p.i]...)
			p.i++
			if p.i >= len(p.s) {
				return "", false
			}
			esc := p.s[p.i]
			p.i++
			switch esc {
			case '"', '\\', '/':
				out = append(out, esc)
			case 'b':
				out = append(out, '\b')
			case 'f':
				out = append(out, '\f')
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case 'u':
				r, ok := hex4(p.s[p.i:])
				if !ok {
					return "", false
				}
				p.i += 4
				if utf16.IsSurrogate(r) {
					if r >= 0xDC00 || p.i+1 >= len(p.s) || p.s[p.i] != '\\' || p.s[p.i+1] != 'u' {
						return "", false
					}
					lo, ok := hex4(p.s[p.i+2:])
					if !ok || lo < 0xDC00 || lo > 0xDFFF {
						return "", false
					}
					p.i += 6
					r = utf16.DecodeRune(r, lo)
				}
				out = utf8.AppendRune(out, r)
			default:
				return "", false
			}
			start = p.i
		case c < utf8.RuneSelf:
			p.i++
		default:
			r, size := utf8.DecodeRune(p.s[p.i:])
			if r == utf8.RuneError && size <= 1 {
				return "", false
			}
			p.i += size
		}
	}

	return "", false
}
