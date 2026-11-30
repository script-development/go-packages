// Package phpjson writes JSON as PHP's json_encode does with no flags, which is what Eloquent's
// array cast stores in a json column and what Laravel's JsonResponse sends: "/" escaped, non-ASCII
// as \u escapes, and floats as serialize_precision=-1 writes them.
//
// The caller gives String valid UTF-8. json_encode refuses a string that isn't and returns false,
// where String writes each invalid byte as \ufffd, so the two agree only on valid UTF-8.
package phpjson

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

type Writer struct{ b strings.Builder }

var ErrInfinity = errors.New("phpjson: json_encode can't write INF or NAN")

func (j *Writer) Float(f float64) error {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return ErrInfinity
	}
	j.b.WriteString(Float(f))

	return nil
}

func (j *Writer) Int(n int64) { j.b.WriteString(strconv.FormatInt(n, 10)) }

func (j *Writer) Raw(s string) { j.b.WriteString(s) }

func (j *Writer) String(s string) {
	j.b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			j.b.WriteString(`\"`)
		case '\\':
			j.b.WriteString(`\\`)
		case '/':
			j.b.WriteString(`\/`)
		case '\b':
			j.b.WriteString(`\b`)
		case '\f':
			j.b.WriteString(`\f`)
		case '\n':
			j.b.WriteString(`\n`)
		case '\r':
			j.b.WriteString(`\r`)
		case '\t':
			j.b.WriteString(`\t`)
		default:
			switch {
			case r < 0x20:
				j.b.WriteString(`\u00` + hex2(r))
			case r < 0x80:
				j.b.WriteRune(r)
			default:
				for _, unit := range utf16.Encode([]rune{r}) {
					j.b.WriteString(`\u` + hex4(unit))
				}
			}
		}
	}
	j.b.WriteByte('"')
}

func hex2(r rune) string {
	s := strconv.FormatInt(int64(r), 16)

	return strings.Repeat("0", 2-len(s)) + s
}

func hex4(u uint16) string {
	s := strconv.FormatInt(int64(u), 16)

	return strings.Repeat("0", 4-len(s)) + s
}

// Float is zend_gcvt at 17 digits in its shortest mode: scientific when the exponent is below
// -4 or at least 17, with ".0" on a one-digit mantissa.
func Float(f float64) string {
	if f == 0 {
		if math.Signbit(f) {
			return "-0"
		}

		return "0"
	}

	s := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(s, "e")
	exp, _ := strconv.Atoi(exponent)
	digits := strings.Replace(mantissa, ".", "", 1)
	sign := ""
	if f < 0 {
		sign = "-"
	}

	if exp < -4 || exp >= 17 {
		m := digits[:1] + "." + digits[1:]
		if len(digits) == 1 {
			m += "0"
		}
		e := "+"
		if exp < 0 {
			e, exp = "-", -exp
		}

		return sign + m + "e" + e + strconv.Itoa(exp)
	}
	if exp < 0 {
		return sign + "0." + strings.Repeat("0", -exp-1) + digits
	}
	if len(digits) <= exp+1 {
		return sign + digits + strings.Repeat("0", exp+1-len(digits))
	}

	return sign + digits[:exp+1] + "." + digits[exp+1:]
}

func (j *Writer) Text() string { return j.b.String() }

// Number is how a JSON number comes back out of json_decode and json_encode: an integer that fits
// int64 as an integer, anything else as a float.
func Number(literal string) (string, error) {
	if !strings.ContainsAny(literal, ".eE") {
		if n, err := strconv.ParseInt(literal, 10, 64); err == nil {
			return strconv.FormatInt(n, 10), nil
		}
	}
	f, err := strconv.ParseFloat(literal, 64)
	if err != nil && !math.IsInf(f, 0) {
		return "", err
	}
	if math.IsInf(f, 0) {
		return "", ErrInfinity
	}

	return Float(f), nil
}
