package validation

import (
	"bytes"
	"net/http"
	"strconv"
	"strings"
)

// PHP's defaults for the limits on a form body, which the port holds fixed but for
// upload_max_filesize, which Options.MaxUploadBytes sets.
const (
	maxInputVars      = 1000
	maxInputNesting   = 64
	maxFileUploads    = 20
	uploadMaxFilesize = 2 << 20
	maxMultipartParts = maxInputVars + maxFileUploads
	multipartFillUnit = 5 * 1024
	formURLEncoded    = "application/x-www-form-urlencoded"
	formMultipart     = "multipart/form-data"
)

// formInput is a form body as Laravel's Request reads it: what PHP parsed into $_POST, and the
// files of $_FILES, which mergeFiles adds once the middleware has run. ok is false when the body
// isn't a form: its Content-Type, as PHP matches it, names neither form type.
func formInput(r *http.Request, body []byte, maxUpload int64) (post, files *array, ok bool) {
	ct := r.Header.Get("Content-Type")
	media := ct
	if i := strings.IndexAny(ct, ";, "); i >= 0 {
		media = ct[:i]
	}
	media = strings.ToLower(media)
	if media != formURLEncoded && media != formMultipart {
		return nil, nil, false
	}
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, "QUERY":
	default:
		return newArray(), newArray(), true
	}
	if media == formURLEncoded {
		return urlencoded(body), newArray(), true
	}
	post, files, failed := multipart(body, ct, maxUpload)
	// Symfony reads any other method's body through request_parse_body(), which throws where PHP
	// would warn, and then keeps the empty $_POST.
	if failed && r.Method != http.MethodPost {
		return newArray(), newArray(), true
	}

	return post, files, true
}

// formVars is a PHP array being filled as php_register_variable_ex fills $_POST or $_FILES, with
// each array's next free integer key.
type formVars struct {
	root *array
	next map[*array]int64
}

func newFormVars() *formVars { return &formVars{root: newArray(), next: map[*array]int64{}} }

func (f *formVars) setKey(a *array, k key, v value) {
	a.set(k, v)
	if !k.isInt {
		return
	}
	if next, ok := f.next[a]; !ok || k.i >= next {
		f.next[a] = k.i
		if k.i < 1<<63-1 {
			f.next[a] = k.i + 1
		}
	}
}

// push is zend_hash_next_index_insert, which fails once the next key is taken.
func (f *formVars) push(a *array, v value) bool {
	k := key{isInt: true, i: f.next[a]}
	if _, taken := a.get(k); taken {
		return false
	}
	f.setKey(a, k, v)

	return true
}

// forbidden is php_is_forbidden_variable_name: a key that starts with __Host- or __Secure- where
// the name as sent doesn't.
func forbidden(index, name string) bool {
	for _, p := range []string{"__Host-", "__Secure-"} {
		if strings.HasPrefix(index, p) && !strings.HasPrefix(name, p) {
			return true
		}
	}

	return false
}

func cSpace(c byte) bool { return c == ' ' || (c >= '\t' && c <= '\r') }

// register is php_register_variable_ex: the name cut at a NUL and stripped of leading spaces, "."
// and " " made "_" before the first "[", each "[key]" a level and "[]" the next index, text after
// a "]" that isn't "[" dropped, an unclosed "[" turned to "_" with the rest of a top-level name.
// Past maxInputNesting levels the whole top-level name is deleted.
func (f *formVars) register(name string, v value) {
	if i := strings.IndexByte(name, 0); i >= 0 {
		name = name[:i]
	}
	name = strings.TrimLeft(name, " ")
	buf := []byte(name)
	p, isArray := 0, false
	for ; p < len(buf); p++ {
		if buf[p] == ' ' || buf[p] == '.' {
			buf[p] = '_'
		} else if buf[p] == '[' {
			isArray = true

			break
		}
	}
	top := string(buf[:p])
	if top == "" {
		return
	}
	table, index, hasIndex := f.root, top, true
	for level, ip := 1, p; isArray; level++ {
		if level > maxInputNesting {
			f.root.del(phpKey(top))

			return
		}
		ip++
		start, c := ip, ip
		if c < len(buf) && cSpace(buf[c]) {
			c++
		}
		next, nextHas := "", false
		if c < len(buf) && buf[c] == ']' {
			ip = c
		} else {
			end := bytes.IndexByte(buf[c:], ']')
			if end < 0 {
				if level == 1 {
					rest := buf[start:]
					for i, b := range rest {
						if b == ' ' || b == '.' || b == '[' {
							rest[i] = '_'
						}
					}
					index = top + "_" + string(rest)
				}

				break
			}
			ip = c + end
			next, nextHas = string(buf[start:ip]), true
		}
		var elem *array
		if !hasIndex {
			elem = newArray()
			if !f.push(table, value{k: kArray, a: elem}) {
				return
			}
		} else {
			if forbidden(index, name) {
				return
			}
			k := phpKey(index)
			if cur, ok := table.get(k); ok && cur.k == kArray {
				elem = cur.a
			} else {
				elem = newArray()
				f.setKey(table, k, value{k: kArray, a: elem})
			}
		}
		table, index, hasIndex = elem, next, nextHas
		ip++
		isArray = ip < len(buf) && buf[ip] == '['
	}
	if !hasIndex {
		f.push(table, v)

		return
	}
	if forbidden(index, name) {
		return
	}
	f.setKey(table, phpKey(index), v)
}

// urlDecode is php_url_decode: "+" is a space and "%" with two hex digits a byte.
func urlDecode(b []byte) string {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '+':
			out = append(out, ' ')
		case c == '%' && i+2 < len(b) && isHex(b[i+1]) && isHex(b[i+2]):
			n, _ := strconv.ParseUint(string(b[i+1:i+3]), 16, 8)
			out = append(out, byte(n))
			i += 2
		default:
			out = append(out, c)
		}
	}

	return string(out)
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// urlencoded is $_POST as php_std_post_handler fills it: pieces split on "&", each name and value
// split on the first "=" and decoded. PHP counts a piece once it is registered, so the 1001st is
// kept before it stops.
func urlencoded(body []byte) *array {
	f := newFormVars()
	for n := 1; len(body) > 0; n++ {
		piece := body
		if i := bytes.IndexByte(body, '&'); i >= 0 {
			piece, body = body[:i], body[i+1:]
		} else {
			body = nil
		}
		name, val, _ := bytes.Cut(piece, []byte("="))
		f.register(urlDecode(name), value{k: kString, s: urlDecode(val)})
		if n > maxInputVars {
			break
		}
	}

	return f.root
}

// multipartBuffer is rfc1867.c's multipart_buffer, reading the body through a window of its size,
// on which where a line or a boundary falls depends.
type multipartBuffer struct {
	src      []byte
	buf      []byte
	begin, n int
	boundary string
	next     []byte
}

func (m *multipartBuffer) fill() int {
	if m.n > 0 && m.begin != 0 {
		copy(m.buf, m.buf[m.begin:m.begin+m.n])
	}
	m.begin = 0
	read := copy(m.buf[m.n:len(m.buf)-1], m.src)
	m.src = m.src[read:]
	m.n += read

	return read
}

func (m *multipartBuffer) eof() bool { return m.n == 0 && m.fill() < 1 }

// nextLine returns the next LF-terminated line without its CR LF, the whole window as a line when
// it is full and holds no LF, or nil.
func (m *multipartBuffer) nextLine() []byte {
	data := m.buf[m.begin : m.begin+m.n]
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		line := data[:i]
		if i > 0 && line[i-1] == '\r' {
			line = line[:i-1]
		}
		m.begin += i + 1
		m.n -= i + 1

		return line
	}
	if m.n < len(m.buf)-1 {
		return nil
	}
	m.n = 0

	return data
}

func (m *multipartBuffer) line() []byte {
	l := m.nextLine()
	if l == nil {
		m.fill()
		l = m.nextLine()
	}

	return l
}

// cString is a line as C's string functions read it: up to its first NUL.
func cString(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}

	return string(b)
}

type mimeHeader struct{ name, value string }

func headerValue(h []mimeHeader, name string) (string, bool) {
	for _, x := range h {
		if strings.EqualFold(x.name, name) {
			return x.value, true
		}
	}

	return "", false
}

// headers skips to the next boundary line and reads the part's Content-Disposition and
// Content-Type, the first of each, with continuation lines appended.
func (m *multipartBuffer) headers() ([]mimeHeader, bool) {
	for {
		l := m.line()
		if l == nil {
			return nil, false
		}
		if cString(l) == m.boundary {
			break
		}
	}
	var h []mimeHeader
	var name, val string
	keep, open := false, false
	for {
		l := m.line()
		if l == nil {
			break
		}
		s := cString(l)
		if s == "" {
			break
		}
		colon := -1
		if !cSpace(s[0]) {
			colon = strings.IndexByte(s, ':')
		}
		switch {
		case colon >= 0:
			if open && keep {
				h = append(h, mimeHeader{name, val})
				open, keep = false, false
			}
			n := s[:colon]
			_, dup := headerValue(h, n)
			if (!strings.EqualFold(n, "Content-Disposition") && !strings.EqualFold(n, "Content-Type")) || dup {
				keep = false
			} else {
				name, val, keep, open = n, strings.TrimLeftFunc(s[colon+1:], func(r rune) bool { return r < 0x80 && cSpace(byte(r)) }), true, true
			}
		case open:
			val += s
		}
	}
	if open && keep {
		h = append(h, mimeHeader{name, val})
	}

	return h, true
}

// memstr is php_ap_memstr: the first match of needle, or with partial of a prefix of it that
// runs to the end of the window.
func memstr(hay, needle []byte, partial bool) int {
	for p := 0; p < len(hay); p++ {
		i := bytes.IndexByte(hay[p:], needle[0])
		if i < 0 {
			return -1
		}
		p += i
		rest := len(hay) - p
		n := min(len(needle), rest)
		if bytes.Equal(needle[:n], hay[p:p+n]) && (partial || rest >= len(needle)) {
			return p
		}
	}

	return -1
}

// read is multipart_buffer_read: at most size-1 bytes up to a possible boundary, less a CR before
// it, setting end once a whole boundary is in the window.
func (m *multipartBuffer) read(size int, end *bool) []byte {
	if size > m.n {
		m.fill()
	}
	data := m.buf[m.begin : m.begin+m.n]
	limit := m.n
	bound := memstr(data, m.next, true)
	if bound >= 0 {
		limit = bound
		if end != nil && memstr(data, m.next, false) >= 0 {
			*end = true
		}
	}
	n := min(limit, size-1)
	if n <= 0 {
		return nil
	}
	if bound >= 0 && data[n-1] == '\r' {
		n--
	}
	out := data[:n:n]
	m.n -= n
	m.begin += n

	return out
}

func (m *multipartBuffer) body() []byte {
	var out []byte
	for {
		b := m.read(multipartFillUnit, nil)
		if len(b) == 0 {
			return out
		}
		out = append(out, b...)
	}
}

// getword is php_ap_getword: text up to stop outside quotes, and the rest past every stop that
// follows.
func getword(s string, stop byte) (word, rest string) {
	i := 0
	for i < len(s) && s[i] != stop {
		if q := s[i]; q == '"' || q == '\'' {
			i++
			for i < len(s) && s[i] != q {
				if s[i] == '\\' && i+1 < len(s) && s[i+1] == q {
					i += 2
				} else {
					i++
				}
			}
			if i < len(s) {
				i++
			}
		} else {
			i++
		}
	}
	if i >= len(s) {
		return s, ""
	}
	word = s[:i]
	for i < len(s) && s[i] == stop {
		i++
	}

	return word, s[i:]
}

// getwordConf is php_ap_getword_conf: a quoted value up to its closing quote, or a bare one up to
// whitespace, with backslash escapes of a backslash or the quote.
func getwordConf(s string) string {
	s = strings.TrimLeftFunc(s, func(r rune) bool { return r < 0x80 && cSpace(byte(r)) })
	if s == "" {
		return ""
	}
	var quote byte
	if s[0] == '"' || s[0] == '\'' {
		quote, s = s[0], s[1:]
	} else if i := strings.IndexFunc(s, func(r rune) bool { return r < 0x80 && cSpace(byte(r)) }); i >= 0 {
		s = s[:i]
	}
	var b strings.Builder
	for i := 0; i < len(s) && s[i] != quote; i++ {
		if s[i] == '\\' && i+1 < len(s) && (s[i+1] == '\\' || (quote != 0 && s[i+1] == quote)) {
			i++
		}
		b.WriteByte(s[i])
	}

	return b.String()
}

// strtoll is C's strtoll in base 10, saturating.
func strtoll(s string) int64 {
	s = strings.TrimLeftFunc(s, func(r rune) bool { return r < 0x80 && cSpace(byte(r)) })
	neg := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		neg, s = s[0] == '-', s[1:]
	}
	var n int64
	for i := 0; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
		d := int64(s[i] - '0')
		if neg {
			if n < (-1<<63+d)/10 {
				return -1 << 63
			}
			n = n*10 - d
		} else {
			if n > (1<<63-1-d)/10 {
				return 1<<63 - 1
			}
			n = n*10 + d
		}
	}

	return n
}

// boundaryOf is how rfc1867_post_handler finds the boundary in the Content-Type: the first
// "boundary", case-sensitive before insensitive, then "=" and a quoted value or one up to "," or
// ";".
func boundaryOf(ct string) (string, bool) {
	i := strings.Index(ct, "boundary")
	if i < 0 {
		i = strings.Index(strings.ToLower(ct), "boundary")
	}
	if i < 0 {
		return "", false
	}
	eq := strings.IndexByte(ct[i:], '=')
	if eq < 0 {
		return "", false
	}
	b := ct[i+eq+1:]
	if strings.HasPrefix(b, `"`) {
		end := strings.IndexByte(b[1:], '"')
		if end < 0 {
			return "", false
		}

		return b[1 : 1+end], true
	}
	if end := strings.IndexAny(b, ",;"); end >= 0 {
		b = b[:end]
	}

	return b, true
}

// multipart is $_POST and $_FILES as rfc1867_post_handler fills them, the files already as
// Symfony's FileBag and Laravel's filterFiles leave them: each at its field's path, with no part
// for a file input left empty. failed reports what request_parse_body() would throw on: a missing
// boundary, past max_multipart_body_parts, max_input_vars or max_file_uploads, or a part with
// neither name nor filename. Parsing goes on past max_input_vars and max_file_uploads, and stops
// at the others.
func multipart(body []byte, ct string, maxUpload int64) (post, files *array, failed bool) {
	b, ok := boundaryOf(cString([]byte(ct)))
	if !ok {
		return newArray(), newArray(), true
	}
	if len(b) > multipartFillUnit-4 {
		return newArray(), newArray(), false
	}
	m := &multipartBuffer{
		src: body, buf: make([]byte, max(len(b)+6, multipartFillUnit)+1),
		boundary: cString([]byte("--" + b)), next: []byte("\n--" + b),
	}
	vars, uploads := newFormVars(), newFormVars()
	uploadsLeft, partsLeft, count, anonymous := maxFileUploads, maxMultipartParts, 0, 0
	var maxFileSize int64
	for !m.eof() {
		h, ok := m.headers()
		if !ok {
			break
		}
		cd, ok := headerValue(h, "Content-Disposition")
		if !ok {
			continue
		}
		if partsLeft--; partsLeft < 0 {
			failed = true

			break
		}
		var param, filename *string
		cd = strings.TrimLeftFunc(cd, func(r rune) bool { return r < 0x80 && cSpace(byte(r)) })
		for cd != "" {
			var pair string
			pair, cd = getword(cd, ';')
			cd = strings.TrimLeftFunc(cd, func(r rune) bool { return r < 0x80 && cSpace(byte(r)) })
			if !strings.Contains(pair, "=") {
				continue
			}
			k, rest := getword(pair, '=')
			w := getwordConf(rest)
			switch {
			case strings.EqualFold(k, "name"):
				param = &w
			case strings.EqualFold(k, "filename"):
				filename = &w
			}
		}
		if filename == nil && param != nil {
			val := m.body()
			if count++; count <= maxInputVars {
				vars.register(*param, value{k: kString, s: string(val)})
			} else if count == maxInputVars+1 {
				failed = true
			}
			if strings.EqualFold(*param, "MAX_FILE_SIZE") {
				maxFileSize = strtoll(cString(val))
			}

			continue
		}
		skip := false
		if uploadsLeft <= 0 {
			skip = true
			if uploadsLeft == 0 {
				uploadsLeft--
				failed = true
			}
		}
		if param == nil && filename == nil {
			failed = true

			break
		}
		if param == nil {
			p := strconv.Itoa(anonymous)
			anonymous++
			param = &p
		}
		skip = skip || !closedBrackets(*param)
		if skip {
			continue
		}
		name := clientName(*filename)
		file := value{k: kFile, b: true, s: name}
		code := 0
		cancelled := *filename == ""
		if cancelled {
			file = value{}
		} else {
			end := false
			chunk := m.read(multipartFillUnit, &end)
			start := len(body) - len(m.src) - m.n - len(chunk)
			uploadsLeft--
			for !cancelled && len(chunk) > 0 {
				size := file.i + int64(len(chunk))
				if size > maxUpload || (maxFileSize != 0 && size > maxFileSize) {
					file, cancelled, code = value{k: kFile, s: name}, true, 2
					if size > maxUpload {
						code = 1
					}

					break
				}
				file.i = size
				chunk = m.read(multipartFillUnit, &end)
			}
			if !cancelled && !end {
				file, code = value{k: kFile, s: name}, 3
			}
			if file.b {
				last := start + int(file.i)
				uploaded := body[start:last:last]
				file.bytes = &uploaded
			}
		}
		if file.k == kFile {
			file.literal = fileIdentity(code, h, *filename)
		}
		field := *param + "[name]"
		if open := strings.IndexByte(*param, '['); open >= 0 && strings.HasSuffix(*param, "]") {
			field = (*param)[:open] + "[name]" + (*param)[open:]
		}
		uploads.register(field, file)
	}

	return vars.root, uploadedFiles(uploads.root), failed
}

// fileIdentity is what PHP's == compares two of Laravel's UploadedFiles by: PHP's upload error,
// the client's type, which PHP cuts at ";" and leaves empty for a failed upload and Symfony reads
// as application/octet-stream when it is "" or "0", and the client's path with each "\" as "/".
func fileIdentity(code int, h []mimeHeader, filename string) string {
	typ := ""
	if code == 0 {
		typ, _ = headerValue(h, "Content-Type")
		typ, _, _ = strings.Cut(typ, ";")
	}
	if typ == "" || typ == "0" {
		typ = "application/octet-stream"
	}

	return strconv.Itoa(code) + "\x00" + typ + "\x00" + strings.ReplaceAll(filename, `\`, "/")
}

// clientName is php_ap_basename: what follows the last "/" or "\".
func clientName(filename string) string {
	return filename[strings.LastIndexAny(filename, `/\`)+1:]
}

// closedBrackets is rfc1867's rule for a file's name: its brackets balanced, and nothing but "["
// after a "]".
func closedBrackets(name string) bool {
	depth := 0
	for i := 0; i < len(name); i++ {
		switch name[i] {
		case '[':
			depth++
		case ']':
			depth--
			if i+1 < len(name) && name[i+1] != '[' {
				return false
			}
		}
		if depth < 0 {
			return false
		}
	}

	return depth == 0
}

// uploadedFiles turns $_FILES's "name" level back into the field's own path, as FileBag does, and
// drops each file input left empty and each array that leaves empty, as Laravel's filterFiles
// does.
func uploadedFiles(raw *array) *array {
	out := newArray()
	for i, k := range raw.keys {
		v := raw.vals[i]
		if v.k != kArray {
			continue
		}
		if f, ok := v.a.get(key{s: "name"}); ok {
			if f = withoutEmpty(f); f.k != kNull {
				out.set(k, f)
			}
		}
	}

	return out
}

func withoutEmpty(v value) value {
	if v.k != kArray {
		return v
	}
	a := newArray()
	for i, k := range v.a.keys {
		if x := withoutEmpty(v.a.vals[i]); x.k != kNull {
			a.set(k, x)
		}
	}
	if a.len() == 0 {
		return value{}
	}

	return value{k: kArray, a: a}
}

// mergeFiles is mergeFilesWithInput: a file takes a key the input doesn't hold or holds blank,
// and arrays on both sides merge.
func mergeFiles(input, files *array) {
	for i, k := range files.keys {
		f := files.vals[i]
		in, ok := input.get(k)
		switch {
		case !ok || in.k == kNull || blank(in):
			input.set(k, f)
		case in.k == kArray && f.k == kArray:
			mergeFiles(in.a, f.a)
		}
	}
}

// blank is Laravel's blank() on an input value.
func blank(v value) bool {
	switch v.k {
	case kNull:
		return true
	case kString:
		return phpTrim(v.s) == ""
	case kArray:
		return v.a.len() == 0
	}

	return false
}
