// This file ports the RFC validation of egulias/email-validator 4.0.5, and the lexer of
// doctrine/lexer 3.0.3 it reads its tokens with, under their licenses:
//
// Copyright (c) 2013-2023 Eduardo Gulias Davis
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is furnished
// to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.
//
// Copyright (c) 2006-2018 Doctrine Project
//
// Permission is hereby granted, free of charge, to any person obtaining a copy of
// this software and associated documentation files (the "Software"), to deal in
// the Software without restriction, including without limitation the rights to
// use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies
// of the Software, and to permit persons to whom the Software is furnished to do
// so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package validation

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// isEmail is validateEmail with RFCValidation: a string of at most 254 bytes, without CR or LF,
// that egulias parses. Text that isn't UTF-8 fails there, as preg_split leaves it one token.
// egulias's branches for CR and LF, its warnings and the checks only a longer address reaches
// aren't ported.
func isEmail(s string) bool {
	if len(s) > 254 {
		return false
	}
	if strings.ContainsAny(s, "\r\n") {
		return false
	}
	if !utf8.ValidString(s) {
		return false
	}
	l := scanEmail(s)
	if l.invalid {
		return false
	}
	l.moveNext()
	l.moveNext()
	if l.current.typ == tAt {
		return false
	}

	return l.localPart() && l.domainPart()
}

// Token types, numbered as EmailLexer numbers them; every other ASCII character it names has its
// own code as its type.
const (
	tEmpty        = -1
	tNul          = 0
	tHTab         = '\t'
	tSP           = ' '
	tDQuote       = '"'
	tOpenParen    = '('
	tCloseParen   = ')'
	tComma        = ','
	tHyphen       = '-'
	tDot          = '.'
	tColon        = ':'
	tSemicolon    = ';'
	tLower        = '<'
	tGreater      = '>'
	tAt           = '@'
	tOpenBracket  = '['
	tBackslash    = '\\'
	tCloseBracket = ']'
	tGeneric      = 300
	tInvalid      = 302
)

type emailToken struct {
	value string
	typ   int
}

var nullToken = emailToken{typ: tEmpty}

type emailLexer struct {
	tokens            []emailToken
	position          int
	lookahead         *emailToken
	current, previous emailToken
	invalid           bool
}

// scanEmail splits s as EmailLexer's pattern does under /iu: a run of letters with an optional 4
// or 6 after it, "\r\n", "::", or one character. PCRE also reads a run of digits as one token;
// here each digit is one, which no check tells apart.
func scanEmail(s string) *emailLexer {
	l := &emailLexer{current: nullToken, previous: nullToken}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		j := i + size
		switch {
		case emailLetter(r):
			for j < len(s) {
				r, size := utf8.DecodeRuneInString(s[j:])
				if !emailLetter(r) {
					break
				}
				j += size
			}
			if j < len(s) && (s[j] == '4' || s[j] == '6') {
				j++
			}
		case strings.HasPrefix(s[i:], "\r\n"), strings.HasPrefix(s[i:], "::"):
			j = i + 2
		}
		t := emailToken{value: s[i:j], typ: emailType(s[i:j])}
		l.invalid = l.invalid || t.typ == tInvalid
		l.tokens = append(l.tokens, t)
		i = j
	}

	return l
}

// emailLetter is [a-zA-Z] under PCRE2's caseless UTF matching, which takes the long s and the
// Kelvin sign as s and k.
func emailLetter(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '\u017f' || r == '\u212a'
}

// emailType is EmailLexer::getType.
func emailType(v string) int {
	switch v {
	case "::":
		return 5858
	case "\r\n":
		return 1310
	case "IPv6":
		return 301
	case "¿":
		return 168
	case "¡":
		return 173
	case "\x00":
		return tNul
	}
	if len(v) == 1 && strings.Contains("{}()<>[]:;@\\/,.'`\"- \t\r\n*!&^$%~|_=+?#", v) {
		return int(v[0])
	}
	if r, size := utf8.DecodeRuneInString(v); size == len(v) && pcreSymbolOrOther(r) {
		return tInvalid
	}

	return tGeneric
}

// pcreSymbolOrOther is \p{S} or \p{C} under PCRE2 10.42, whose Unicode is 14.0.0: Go's 17.0.0
// tables, with the code points assigned since then taken as unassigned.
func pcreSymbolOrOther(r rune) bool {
	return !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.P, unicode.Z) || unicode.Is(assignedSinceUnicode14, r)
}

var assignedSinceUnicode14 = &unicode.RangeTable{
	R16: []unicode.Range16{
		{0x088f, 0x088f, 1}, {0x0897, 0x0897, 1}, {0x0c5c, 0x0c5c, 1}, {0x0cdc, 0x0cdc, 1},
		{0x0cf3, 0x0cf3, 1}, {0x0ece, 0x0ece, 1}, {0x1acf, 0x1add, 1}, {0x1ae0, 0x1aeb, 1},
		{0x1b4e, 0x1b4f, 1}, {0x1b7f, 0x1b7f, 1}, {0x1c89, 0x1c8a, 1}, {0xa7cb, 0xa7cf, 1},
		{0xa7d2, 0xa7d2, 1}, {0xa7d4, 0xa7d4, 1}, {0xa7da, 0xa7dc, 1}, {0xa7f1, 0xa7f1, 1},
	},
	R32: []unicode.Range32{
		{0x105c0, 0x105f3, 1}, {0x10940, 0x10959, 1}, {0x10d40, 0x10d65, 1}, {0x10d69, 0x10d85, 1},
		{0x10ec2, 0x10ec7, 1}, {0x10ed0, 0x10ed0, 1}, {0x10efa, 0x10eff, 1}, {0x1123f, 0x11241, 1},
		{0x11380, 0x11389, 1}, {0x1138b, 0x1138b, 1}, {0x1138e, 0x1138e, 1}, {0x11390, 0x113b5, 1},
		{0x113b7, 0x113c0, 1}, {0x113c2, 0x113c2, 1}, {0x113c5, 0x113c5, 1}, {0x113c7, 0x113ca, 1},
		{0x113cc, 0x113d5, 1}, {0x113d7, 0x113d8, 1}, {0x113e1, 0x113e2, 1}, {0x116d0, 0x116e3, 1},
		{0x11b00, 0x11b09, 1}, {0x11b60, 0x11b67, 1}, {0x11bc0, 0x11be1, 1}, {0x11bf0, 0x11bf9, 1},
		{0x11db0, 0x11ddb, 1}, {0x11de0, 0x11de9, 1}, {0x11f00, 0x11f10, 1}, {0x11f12, 0x11f3a, 1},
		{0x11f3e, 0x11f5a, 1}, {0x1342f, 0x1342f, 1}, {0x13440, 0x13455, 1}, {0x13460, 0x143fa, 1},
		{0x16100, 0x16139, 1}, {0x16d40, 0x16d79, 1}, {0x16ea0, 0x16eb8, 1}, {0x16ebb, 0x16ed3, 1},
		{0x16ff2, 0x16ff6, 1}, {0x187f8, 0x187ff, 1}, {0x18cff, 0x18cff, 1}, {0x18d09, 0x18d1e, 1},
		{0x18d80, 0x18df2, 1}, {0x1b132, 0x1b132, 1}, {0x1b155, 0x1b155, 1}, {0x1ccf0, 0x1ccf9, 1},
		{0x1d2c0, 0x1d2d3, 1}, {0x1df25, 0x1df2a, 1}, {0x1e030, 0x1e06d, 1}, {0x1e08f, 0x1e08f, 1},
		{0x1e4d0, 0x1e4f9, 1}, {0x1e5d0, 0x1e5fa, 1}, {0x1e5ff, 0x1e5ff, 1}, {0x1e6c0, 0x1e6de, 1},
		{0x1e6e0, 0x1e6f5, 1}, {0x1e6fe, 0x1e6ff, 1}, {0x2b739, 0x2b73f, 1}, {0x2cea2, 0x2cead, 1},
		{0x2ebf0, 0x2ee5d, 1}, {0x31350, 0x33479, 1},
	},
}

// moveNext is EmailLexer::moveNext over AbstractLexer::moveNext: past the last token, current is
// the null token, and it reports whether a token is still ahead.
func (l *emailLexer) moveNext() bool {
	l.previous = l.current
	l.current = nullToken
	if l.lookahead != nil {
		l.current = *l.lookahead
	}
	l.lookahead = nil
	if l.position < len(l.tokens) {
		l.lookahead = &l.tokens[l.position]
		l.position++
	}

	return l.lookahead != nil
}

func (l *emailLexer) isNext(typ int) bool { return l.lookahead != nil && l.lookahead.typ == typ }

// find is EmailLexer::find: whether a token of typ lies ahead, the lookahead included.
func (l *emailLexer) find(typ int) bool {
	if l.lookahead == nil {
		return false
	}
	for _, t := range l.tokens[l.position-1:] {
		if t.typ == typ {
			return true
		}
	}

	return false
}

func (l *emailLexer) escaped() bool {
	return l.previous.typ == tBackslash && l.current.typ != tGeneric
}

// fws is FoldingWhiteSpace::parse on a space or a tab in the local part.
func (l *emailLexer) fws() bool {
	if l.escaped() || (l.current.typ != tSP && l.current.typ != tHTab) {
		return true
	}

	return !l.isNext(tGeneric)
}

func (l *emailLexer) localPart() bool {
	for l.current.typ != tAt && l.current.typ != tEmpty {
		if l.current.typ == tDot && l.previous.typ == tEmpty {
			return false
		}
		if l.current.typ == tDQuote && !l.doubleQuote() {
			return false
		}
		if (l.current.typ == tOpenParen || l.current.typ == tCloseParen) && !l.comment(false) {
			return false
		}
		if l.current.typ == tDot && l.isNext(tDot) {
			return false
		}
		if l.current.typ == tDot && l.isNext(tAt) {
			return false
		}
		if l.current.typ == tBackslash && l.isNext(tGeneric) {
			return false
		}
		switch l.current.typ {
		case tComma, tCloseBracket, tOpenBracket, tGreater, tLower, tColon, tSemicolon:
			return false
		}
		if !l.fws() {
			return false
		}
		l.moveNext()
	}

	return true
}

// doubleQuote is DoubleQuote::parse. Its checks for a closing quote and for a backslash before
// the end aren't ported: such a quote takes in the rest of the input, so the domain is missing.
func (l *emailLexer) doubleQuote() bool {
	if l.isNext(tGeneric) && l.previous.typ == tGeneric {
		return false
	}
	l.moveNext()
	for l.current.typ != tDQuote && l.current.typ != tEmpty {
		if l.current.typ == tBackslash && l.isNext(tDQuote) {
			l.moveNext()
		}
		l.moveNext()
		if !l.escaped() && (l.current.typ == tNul || l.current.typ == tHTab) {
			return false
		}
	}

	return l.isNext(tAt)
}

// comment is Comment::parse, with LocalComment in the local part and DomainComment in the domain.
// An unclosed comment fails as its count of parentheses stays open.
func (l *emailLexer) comment(domain bool) bool {
	opened := 0
	if l.current.typ == tOpenParen {
		opened++
	}
	if l.current.typ == tCloseParen {
		return false
	}
	end := int(tAt)
	if domain {
		end = tDot
	}
	for more := true; more && !(l.isNext(end) && (!domain || opened == 0)); {
		if l.isNext(tOpenParen) {
			opened++
		}
		if l.isNext(tCloseParen) {
			opened--
		}
		more = l.moveNext()
	}
	if opened != 0 {
		return false
	}

	return l.isNext(end)
}

// domainPart is DomainPart::parse. Its checks for a missing domain, a second @, a backslash, a
// slash and white space aren't ported: domainLabels refuses each of those tokens.
func (l *emailLexer) domainPart() bool {
	l.moveNext()
	if l.current.typ == tDot || l.current.typ == tHyphen {
		return false
	}
	if !l.domainLabels() {
		return false
	}

	return l.previous.typ != tDot && l.previous.typ != tHyphen
}

// domainLabels is DomainPart::doParseDomainPart.
func (l *emailLexer) domainLabels() bool {
	label := ""
	for {
		if (l.current.typ == tOpenParen || l.current.typ == tCloseParen) && !l.comment(true) {
			return false
		}
		if l.current.typ == tDot && l.isNext(tDot) {
			return false
		}
		if l.current.typ == tOpenBracket {
			if !l.find(tCloseBracket) || !l.domainLiteral() {
				return false
			}
			l.moveNext()

			return l.current.typ == tEmpty
		}
		// The label is checked at each dot, and takes the dot in: past the first, a label holds
		// one character less.
		if l.current.typ == tDot {
			if labelTooLong(label) {
				return false
			}
			label = ""
		}
		label += l.current.value
		if l.current.typ == tHyphen && l.isNext(tDot) {
			return false
		}
		switch l.current.typ {
		case tGeneric, tHyphen, tDot, tOpenParen, tCloseParen:
		default:
			return false
		}
		l.moveNext()
		if l.current.typ == tEmpty {
			return !labelTooLong(label)
		}
	}
}

// domainLiteral is DomainLiteral::parse, whose checks of the address are warnings only.
func (l *emailLexer) domainLiteral() bool {
	for {
		if l.current.typ == tNul || l.isNext(tOpenBracket) || l.current.typ == tBackslash {
			return false
		}
		if l.current.typ == tCloseBracket || !l.moveNext() {
			return true
		}
	}
}

// labelTooLong holds a label to 63 bytes, or, with a character that isn't ASCII, its Punycode
// form with "xn--" to 63, as idn_to_ascii reports it. The label is taken as written: UTS #46's
// mapping, normalization and errors aren't applied.
func labelTooLong(label string) bool {
	for i := 0; i < len(label); i++ {
		if label[i] >= utf8.RuneSelf {
			return 4+punycodeLen([]rune(strings.TrimPrefix(label, "."))) > 63
		}
	}

	return len(label) > 63
}

// punycodeLen is the length of RFC 3492's encoding of rs.
func punycodeLen(rs []rune) int {
	const base, tmin, tmax = 36, 1, 26
	n, bias, delta := rune(0x80), 72, 0
	b := 0
	for _, r := range rs {
		if r < 0x80 {
			b++
		}
	}
	out := b
	if b > 0 {
		out++
	}
	for h := b; h < len(rs); {
		m := rune(unicode.MaxRune + 1)
		for _, r := range rs {
			if r >= n && r < m {
				m = r
			}
		}
		delta += int(m-n) * (h + 1)
		n = m
		for _, r := range rs {
			if r < n {
				delta++
			}
			if r != n {
				continue
			}
			q := delta
			for k := base; ; k += base {
				t := min(max(k-bias, tmin), tmax)
				if q < t {
					break
				}
				out++
				q = (q - t) / (base - t)
			}
			out++
			bias = adaptBias(delta, h+1, h == b)
			delta = 0
			h++
		}
		delta++
		n++
	}

	return out
}

func adaptBias(delta, points int, first bool) int {
	const base, tmin, tmax, damp, skew = 36, 1, 26, 700, 38
	if first {
		delta /= damp
	} else {
		delta /= 2
	}
	delta += delta / points
	k := 0
	for delta > (base-tmin)*tmax/2 {
		delta /= base - tmin
		k += base
	}

	return k + (base-tmin+1)*delta/(delta+skew)
}
