package validation

import "math"

// instant is a date read by the part of PHP's timelib this package carries:
//
//	YYYY-M[M]-D[D] [ (T|t|space) hh:mm[:ss[.digits]] ] [ Z | z | ±hh | ±hh:mm | ±hhmm ]
//	@[-]digits, at most 11 of them
//
// A month of 0, a day of 0 to 31, hour 24 and second 60 roll over as timelib rolls them. Within
// this grammar strtotime, date_parse and Carbon::parse read what PHP reads; any other text is no
// date here, though PHP may read one (testdata/dates-divergent.json).
type instant struct {
	year, month, day int
	unix             int64 // whole seconds, as getTimestamp() gives them
	nsec             int32
	offset           int32 // seconds east of UTC
}

type scan struct {
	s string
	i int
}

func (c *scan) digit() bool { return c.i < len(c.s) && c.s[c.i] >= '0' && c.s[c.i] <= '9' }

// digits reads between min and max digits, and fails when more follow.
func (c *scan) digits(min, max int) (int, bool) {
	n, start := 0, c.i
	for c.digit() && c.i-start < max {
		n = n*10 + int(c.s[c.i]-'0')
		c.i++
	}

	return n, c.i-start >= min && !c.digit()
}

// exactly reads n digits, whatever follows them.
func (c *scan) exactly(n int) (int, bool) {
	v := 0
	for range n {
		if !c.digit() {
			return 0, false
		}
		v = v*10 + int(c.s[c.i]-'0')
		c.i++
	}

	return v, true
}

func (c *scan) take(b byte) bool {
	if c.i < len(c.s) && c.s[c.i] == b {
		c.i++

		return true
	}

	return false
}

func parseInstant(s string) (instant, bool) {
	if len(s) > 1 && s[0] == '@' {
		return parseTimestamp(s[1:])
	}
	c := scan{s: s}
	y, ok := c.digits(4, 4)
	if !ok || !c.take('-') {
		return instant{}, false
	}
	m, ok := c.digits(1, 2)
	if !ok || m > 12 || !c.take('-') {
		return instant{}, false
	}
	d, ok := c.digits(1, 2)
	if !ok || d > 31 {
		return instant{}, false
	}
	var secs int64
	var nsec int32
	if c.i < len(c.s) && (c.s[c.i] == 'T' || c.s[c.i] == 't' || c.s[c.i] == ' ') {
		c.i++
		if secs, nsec, ok = c.clock(); !ok {
			return instant{}, false
		}
	}
	var offset int32
	if c.i < len(c.s) {
		if offset, ok = c.offset(); !ok || c.i != len(c.s) {
			return instant{}, false
		}
	}

	return instant{
		year: y, month: m, day: d,
		unix: daysFromCivil(y, m, d)*86400 + secs - int64(offset),
		nsec: nsec, offset: offset,
	}, true
}

func (c *scan) clock() (int64, int32, bool) {
	h, ok := c.digits(2, 2)
	if !ok || h > 24 || !c.take(':') {
		return 0, 0, false
	}
	mi, ok := c.digits(2, 2)
	if !ok || mi > 59 {
		return 0, 0, false
	}
	sec := 0
	var nsec int32
	if c.take(':') {
		if sec, ok = c.digits(2, 2); !ok || sec > 60 {
			return 0, 0, false
		}
		if c.take('.') {
			start := c.i
			for c.digit() {
				if c.i-start < 9 {
					nsec = nsec*10 + int32(c.s[c.i]-'0')
				}
				c.i++
			}
			if c.i == start {
				return 0, 0, false
			}
			for n := c.i - start; n < 9; n++ {
				nsec *= 10
			}
		}
	}

	return int64(h*3600 + mi*60 + sec), nsec, true
}

func (c *scan) offset() (int32, bool) {
	if c.take('Z') || c.take('z') {
		return 0, true
	}
	sign := int32(1)
	switch {
	case c.take('-'):
		sign = -1
	case c.take('+'):
	default:
		return 0, false
	}
	h, ok := c.exactly(2)
	if !ok || h > 24 {
		return 0, false
	}
	mi := 0
	if c.take(':') || c.digit() {
		if mi, ok = c.exactly(2); !ok || mi > 59 {
			return 0, false
		}
	}

	return sign * int32(h*3600+mi*60), true
}

func parseTimestamp(s string) (instant, bool) {
	c := scan{s: s}
	neg := c.take('-')
	start := c.i
	var n int64
	for c.digit() {
		n = n*10 + int64(c.s[c.i]-'0')
		c.i++
		if c.i-start > 11 {
			return instant{}, false
		}
	}
	if c.i == start || c.i != len(c.s) {
		return instant{}, false
	}
	if neg {
		n = -n
	}

	return instant{year: 1970, month: 1, day: 1, unix: n}, true
}

// daysFromCivil counts days from 1970-01-01, rolling a month of 0 back into the year before and
// a day past the month's end into the next, as timelib does.
func daysFromCivil(y, m, d int) int64 {
	if m == 0 {
		y, m = y-1, 12
	}
	if m <= 2 {
		y--
	}
	era := y / 400
	if y < 0 && y%400 != 0 {
		era--
	}
	yoe := y - era*400
	mp := (m + 9) % 12
	doy := (153*mp+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy

	return int64(era)*146097 + int64(doe) - 719468
}

func leap(y int) bool { return y%4 == 0 && (y%100 != 0 || y%400 == 0) }

// checkdate is PHP's checkdate on what date_parse read, before any rollover.
func checkdate(y, m, d int) bool {
	if y < 1 || m < 1 || m > 12 || d < 1 {
		return false
	}
	days := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}[m-1]
	if m == 2 && leap(y) {
		days = 29
	}

	return d <= days
}

// isDate is the date rule: strtotime reads the value, and the date date_parse reads is on the
// calendar.
func isDate(v value) bool {
	if v.k != kString && !isNumeric(v) {
		return false
	}
	t, ok := parseInstant(phpString(v))

	return ok && checkdate(t.year, t.month, t.day)
}

// maxTimestampNumber bounds the numbers Carbon::parse reads as a Unix timestamp the way a reader
// would expect: past it, Carbon wraps the year or throws.
const maxTimestampNumber = 99999999999

// timestamp is getDateTimestamp: Carbon::parse($v)->getTimestamp(), or false where Laravel has
// null. A number is a Unix timestamp, floored.
func timestamp(v value) (int64, bool) {
	switch v.k {
	case kString:
		t, ok := parseInstant(v.s)

		return t.unix, ok
	case kInt:
		return v.i, v.i >= -maxTimestampNumber && v.i <= maxTimestampNumber
	case kFloat:
		f := math.Floor(v.f)

		return int64(f), f >= -maxTimestampNumber && f <= maxTimestampNumber
	}

	return 0, false
}

// isYMD is date_format:Y-m-d: DateTime::createFromFormat('!Y-m-d') reads the text, and format()
// writes it back the same. Only four ASCII digits, a real month and a real day of years 0000 to
// 9999 do, year 0 a leap year (testdata/stamp-dates.json).
func isYMD(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	c := scan{s: s}
	y, ok1 := c.exactly(4)
	c.i++
	m, ok2 := c.exactly(2)
	c.i++
	d, ok3 := c.exactly(2)
	if !ok1 || !ok2 || !ok3 || m < 1 || m > 12 || d < 1 {
		return false
	}
	days := [...]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}[m-1]
	if m == 2 && leap(y) {
		days = 29
	}

	return d <= days
}
