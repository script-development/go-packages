package validation

import (
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

type kind uint8

const (
	kNull kind = iota
	kBool
	kInt
	kFloat
	kString
	kArray
	kFile
)

// value is one PHP value. A float keeps the JSON literal it came from, so a typed Number can be
// filled without the rounding PHP's float went through. A file is an uploaded form part: i holds
// its size, b whether it uploaded, s its client name, bytes what it uploaded and literal what PHP's
// == compares it by.
type value struct {
	k       kind
	b       bool
	i       int64
	f       float64
	s       string
	a       *array
	literal string
	bytes   *[]byte
}

// key is a PHP array key: an int, or a string that isn't a canonical decimal int.
type key struct {
	isInt bool
	i     int64
	s     string
}

func (k key) text() string {
	if k.isInt {
		return strconv.FormatInt(k.i, 10)
	}

	return k.s
}

// array is a PHP array: ordered, with each key once. Setting an existing key keeps its place.
type array struct {
	keys  []key
	vals  []value
	index map[key]int // built once the array passes smallArray keys
}

const smallArray = 8

func newArray() *array { return &array{} }

func (a *array) find(k key) (int, bool) {
	if k.isInt && k.i >= 0 && k.i < int64(len(a.keys)) && a.keys[k.i] == k {
		return int(k.i), true
	}
	if a.index != nil {
		i, ok := a.index[k]

		return i, ok
	}
	for i, x := range a.keys {
		if x == k {
			return i, true
		}
	}

	return 0, false
}

func (a *array) set(k key, v value) {
	if i, ok := a.find(k); ok {
		a.vals[i] = v

		return
	}
	a.keys = append(a.keys, k)
	a.vals = append(a.vals, v)
	switch {
	case a.index != nil:
		a.index[k] = len(a.keys) - 1
	case len(a.keys) > smallArray:
		a.index = make(map[key]int, len(a.keys))
		for i, x := range a.keys {
			a.index[x] = i
		}
	}
}

func (a *array) del(k key) {
	i, ok := a.find(k)
	if !ok {
		return
	}
	a.keys = append(a.keys[:i], a.keys[i+1:]...)
	a.vals = append(a.vals[:i], a.vals[i+1:]...)
	if a.index != nil {
		a.index = make(map[key]int, len(a.keys))
		for i, x := range a.keys {
			a.index[x] = i
		}
	}
}

func (a *array) get(k key) (value, bool) {
	i, ok := a.find(k)
	if !ok {
		return value{}, false
	}

	return a.vals[i], true
}

func (a *array) len() int { return len(a.keys) }

// isList is what json_encode asks before writing an array as a JSON list: keys 0 to n-1 in order.
func (a *array) isList() bool {
	for n, k := range a.keys {
		if !k.isInt || k.i != int64(n) {
			return false
		}
	}

	return true
}

func (a *array) keyTexts() []string {
	keys := make([]string, len(a.keys))
	for n, k := range a.keys {
		keys[n] = k.text()
	}

	return keys
}

// phpKey is the key PHP stores for a string: a canonical decimal int within int64 becomes an int.
func phpKey(s string) key {
	if canonicalInt(s) {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return key{isInt: true, i: n}
		}
	}

	return key{s: s}
}

func canonicalInt(s string) bool {
	d := strings.TrimPrefix(s, "-")
	if d == "" || len(d) > 19 || (d[0] == '0' && (len(d) > 1 || s[0] == '-')) {
		return false
	}
	for i := 0; i < len(d); i++ {
		if d[i] < '0' || d[i] > '9' {
			return false
		}
	}

	return true
}

func lookup(root value, path []key) (value, bool) {
	v := root
	for _, k := range path {
		if v.k != kArray {
			return value{}, false
		}
		next, ok := v.a.get(k)
		if !ok {
			return value{}, false
		}
		v = next
	}

	return v, true
}

func keysOf(path []string) []key {
	keys := make([]key, len(path))
	for i, seg := range path {
		keys[i] = phpKey(seg)
	}

	return keys
}

// identical is PHP's ===: the same type and value, and for arrays the same keys in the same
// order, each value identical.
func identical(a, b value) bool {
	if a.k != b.k {
		return false
	}
	switch a.k {
	case kBool:
		return a.b == b.b
	case kInt:
		return a.i == b.i
	case kFloat:
		return a.f == b.f
	case kString:
		return a.s == b.s
	case kArray:
		if a.a.len() != b.a.len() {
			return false
		}
		for n, k := range a.a.keys {
			if b.a.keys[n] != k || !identical(a.a.vals[n], b.a.vals[n]) {
				return false
			}
		}
	}

	return true
}

// phpString is PHP's (string) cast of a scalar.
func phpString(v value) string {
	switch v.k {
	case kBool:
		if v.b {
			return "1"
		}

		return ""
	case kInt:
		return strconv.FormatInt(v.i, 10)
	case kFloat:
		return floatString(v.f)
	case kString:
		return v.s
	case kArray:
		return "Array"
	}

	return ""
}

// floatString is PHP's (string) cast of a float: zend_gcvt at precision 14, exponential when the
// decimal point would fall before -3 or after the 14th digit, with ".0" on a one-digit mantissa.
func floatString(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NAN"
	case math.IsInf(f, 1):
		return "INF"
	case math.IsInf(f, -1):
		return "-INF"
	case f == 0:
		if math.Signbit(f) {
			return "-0"
		}

		return "0"
	}
	sign := ""
	if f < 0 {
		sign, f = "-", -f
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', 13, 64), "e")
	digits := strings.TrimRight(strings.Replace(mantissa, ".", "", 1), "0")
	exp, _ := strconv.Atoi(exponent)
	decpt := exp + 1
	if decpt < -3 || decpt > 14 {
		m := digits[:1] + "." + digits[1:]
		if len(digits) == 1 {
			m += "0"
		}
		e := "+"
		if exp < 0 {
			e, exp = "-", -exp
		}

		return sign + m + "E" + e + strconv.Itoa(exp)
	}
	if decpt <= 0 {
		return sign + "0." + strings.Repeat("0", -decpt) + digits
	}
	if len(digits) <= decpt {
		return sign + digits + strings.Repeat("0", decpt-len(digits))
	}

	return sign + digits[:decpt] + "." + digits[decpt:]
}

// isNumeric is PHP's is_numeric.
func isNumeric(v value) bool {
	switch v.k {
	case kInt, kFloat:
		return true
	case kString:
		return numericString(v.s)
	}

	return false
}

// laravelNumeric is ValidatesAttributes::isNumeric, which the numeric rule and getSize use in
// place of is_numeric: it refuses a string holding a vertical tab or a form feed.
func laravelNumeric(v value) bool {
	return isNumeric(v) && (v.k != kString || !strings.ContainsAny(v.s, "\v\f"))
}

func isPHPSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f'
}

// numericString is is_numeric on a string: whitespace around, a sign, digits with at most one
// point and at least one digit, and an exponent.
func numericString(s string) bool {
	i, n := 0, len(s)
	for i < n && isPHPSpace(s[i]) {
		i++
	}
	if i < n && (s[i] == '+' || s[i] == '-') {
		i++
	}
	digits := 0
	for i < n && s[i] >= '0' && s[i] <= '9' {
		i++
		digits++
	}
	if i < n && s[i] == '.' {
		i++
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < n && (s[j] == '+' || s[j] == '-') {
			j++
		}
		k := j
		for k < n && s[k] >= '0' && s[k] <= '9' {
			k++
		}
		if k > j {
			i = k
		}
	}
	for i < n && isPHPSpace(s[i]) {
		i++
	}

	return i == n
}

// filterInt is filter_var($v, FILTER_VALIDATE_INT) with no flags.
func filterInt(v value) (int64, bool) {
	switch v.k {
	case kInt:
		return v.i, true
	case kArray, kNull:
		return 0, false
	}
	s := strings.Trim(phpString(v), " \t\r\v\n")
	neg := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		neg = s[0] == '-'
		s = s[1:]
	}
	if s == "" || (s[0] == '0' && len(s) > 1) {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	if neg {
		s = "-" + s
	}
	n, err := strconv.ParseInt(s, 10, 64)

	return n, err == nil
}

// boolOf is what the boolean rule takes, strict in_array against [true, false, 0, 1, '0', '1'],
// and PHP's (bool) of it.
func boolOf(v value) (bool, bool) {
	switch {
	case v.k == kBool:
		return v.b, true
	case v.k == kInt && (v.i == 0 || v.i == 1):
		return v.i == 1, true
	case v.k == kString && (v.s == "0" || v.s == "1"):
		return v.s == "1", true
	}

	return false, false
}

// phpTrim is PHP's trim() with its default characters.
func phpTrim(s string) string { return strings.Trim(s, " \t\n\r\x00\v") }

// mbStrlen is mb_strlen: code points, where each maximal ill-formed subsequence of the bytes, as
// Unicode defines it, counts as one.
func mbStrlen(s string) int {
	n := 0
	for i := 0; i < len(s); n++ {
		if r, size := utf8.DecodeRuneInString(s[i:]); r != utf8.RuneError || size > 1 {
			i += size

			continue
		}
		lo, hi, more := byte(0x80), byte(0xBF), 0
		switch c := s[i]; {
		case c >= 0xC2 && c <= 0xDF:
			more = 1
		case c == 0xE0:
			lo, more = 0xA0, 2
		case c == 0xED:
			hi, more = 0x9F, 2
		case c >= 0xE1 && c <= 0xEF:
			more = 2
		case c == 0xF0:
			lo, more = 0x90, 3
		case c == 0xF4:
			hi, more = 0x8F, 3
		case c >= 0xF1 && c <= 0xF3:
			more = 3
		}
		i++
		for ; more > 0 && i < len(s) && s[i] >= lo && s[i] <= hi; more-- {
			i++
			lo, hi = 0x80, 0xBF
		}
	}

	return n
}

// decimal is a number as brick/math parses it: sign, digits and a power of ten, held as text.
type decimal struct {
	neg    bool
	digits string // no leading zeros; empty for zero
	exp    int64  // the value is 0.digits × 10^exp
}

// parseDecimal is BigNumber::of on a string: [+-]? digits? (. digits?)? ([eE][+-]?digits)?, with
// at least one digit before or after the point.
func parseDecimal(s string) (decimal, bool) {
	i, n := 0, len(s)
	neg := false
	if i < n && (s[i] == '+' || s[i] == '-') {
		neg = s[i] == '-'
		i++
	}
	intStart := i
	for i < n && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	integral := s[intStart:i]
	fractional := ""
	if i < n && s[i] == '.' {
		i++
		fs := i
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		fractional = s[fs:i]
	}
	if integral == "" && fractional == "" {
		return decimal{}, false
	}
	var exp int64
	if i < n && (s[i] == 'e' || s[i] == 'E') {
		i++
		eneg := false
		if i < n && (s[i] == '+' || s[i] == '-') {
			eneg = s[i] == '-'
			i++
		}
		es := i
		for i < n && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		if i == es {
			return decimal{}, false
		}
		e, err := strconv.ParseInt("0"+strings.TrimLeft(s[es:i], "0"), 10, 64)
		if err != nil || e > 1<<40 {
			return decimal{}, false
		}
		exp = e
		if eneg {
			exp = -exp
		}
	}
	if i != n {
		return decimal{}, false
	}
	all := integral + fractional
	lead := 0
	for lead < len(all) && all[lead] == '0' {
		lead++
	}
	digits := strings.TrimRight(all[lead:], "0")
	if digits == "" {
		return decimal{}, true
	}

	return decimal{neg: neg, digits: digits, exp: int64(len(integral)) - int64(lead) + exp}, true
}

func (d decimal) cmp(o decimal) int {
	ds, os := d.sign(), o.sign()
	if ds != os {
		if ds < os {
			return -1
		}

		return 1
	}
	if ds == 0 {
		return 0
	}
	m := d.cmpAbs(o)
	if ds < 0 {
		return -m
	}

	return m
}

func (d decimal) sign() int {
	switch {
	case d.digits == "":
		return 0
	case d.neg:
		return -1
	}

	return 1
}

func (d decimal) cmpAbs(o decimal) int {
	if d.exp != o.exp {
		if d.exp < o.exp {
			return -1
		}

		return 1
	}
	if c := strings.Compare(d.digits, o.digits); c != 0 {
		return c
	}

	return 0
}
