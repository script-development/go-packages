// Package compress gzips HTTP answers as Caddy's encode directive does with gzip. Caddy's zstd and
// br have no encoder in Go's standard library.
//
// An answer of a compressible type says Vary: Accept-Encoding at any size, and so does its 304. A
// 304 often names no type, as http.ServeContent's doesn't, and one that names none says Vary too:
// for an answer whose type isn't compressible, that extra Vary splits cache entries, and never
// serves the wrong body.
package compress

import (
	"bufio"
	"compress/gzip"
	"net"
	"net/http"
	"strings"
)

const MinLength = 512

func Compressible(contentType string) bool {
	media, _, _ := strings.Cut(contentType, ";")
	media = strings.ToLower(strings.TrimSpace(media))

	return strings.HasPrefix(media, "text/") || media == "application/json" || media == "image/svg+xml"
}

func AcceptsGzip(values []string) bool {
	star := false
	for _, value := range values {
		for part := range strings.SplitSeq(value, ",") {
			coding, params, _ := strings.Cut(part, ";")
			coding = strings.ToLower(strings.TrimSpace(coding))
			weighted := true
			if name, q, ok := strings.Cut(strings.TrimSpace(params), "="); ok && strings.EqualFold(strings.TrimSpace(name), "q") {
				weighted = strings.Trim(strings.TrimSpace(q), "0.") != ""
			}
			switch coding {
			case "gzip":
				return weighted
			case "*":
				star = weighted
			}
		}
	}

	return star
}

func Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accepts := AcceptsGzip(r.Header.Values("Accept-Encoding")) && r.Method != http.MethodHead && r.Header.Get("Range") == ""
		asked := ""
		if accepts {
			asked = stripGzipTags(r)
		}
		cw := &writer{ResponseWriter: w, accepts: accepts, asked: asked}
		next.ServeHTTP(cw, r)
		cw.finish()
	})
}

// stripGzipTags adds each If-None-Match tag without its -gzip suffix beside the tag itself, so a
// handler that tags the identity body finds its own, and one that tags its gzipped body still does.
func stripGzipTags(r *http.Request) string {
	asked := r.Header.Get("If-None-Match")
	if !strings.Contains(asked, `-gzip"`) {
		return asked
	}
	r.Header.Set("If-None-Match", asked+", "+strings.ReplaceAll(asked, `-gzip"`, `"`))

	return asked
}

type writer struct {
	http.ResponseWriter
	accepts bool
	asked   string
	status  int
	buf     []byte
	decided bool
	gz      *gzip.Writer
}

func (w *writer) WriteHeader(status int) {
	if w.decided || w.status != 0 {
		return
	}
	if status < 200 {
		w.ResponseWriter.WriteHeader(status)

		return
	}
	w.status = status
	if !bodyAllowed(status) {
		w.decide(false)
	}
}

func (w *writer) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.decided {
		return w.out(p)
	}
	w.buf = append(w.buf, p...)
	if len(w.buf) < MinLength {
		return len(p), nil
	}
	held := w.buf
	w.buf = nil
	w.decide(true)
	if _, err := w.out(held); err != nil {
		return 0, err
	}

	return len(p), nil
}

func (w *writer) out(p []byte) (int, error) {
	if w.gz != nil {
		return w.gz.Write(p)
	}

	return w.ResponseWriter.Write(p)
}

func (w *writer) decide(large bool) {
	w.decided = true
	h := w.ResponseWriter.Header()
	if w.status == http.StatusNotModified {
		if w.accepts {
			echoGzipTag(h, w.asked)
		}
		if h.Get("Content-Encoding") == "" && (h.Get("Content-Type") == "" || Compressible(h.Get("Content-Type"))) {
			addVary(h)
		}
	}
	varies := bodyAllowed(w.status) && w.status != http.StatusPartialContent &&
		h.Get("Content-Encoding") == "" && Compressible(h.Get("Content-Type"))
	if varies {
		addVary(h)
	}
	if varies && large && w.accepts {
		h.Del("Content-Length")
		h.Set("Content-Encoding", "gzip")
		if tag := h.Get("ETag"); strings.HasPrefix(tag, `"`) && strings.HasSuffix(tag, `"`) && len(tag) >= 2 {
			h.Set("ETag", tag[:len(tag)-1]+`-gzip"`)
		}
		w.gz = gzip.NewWriter(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeader(w.status)
}

func (w *writer) finish() {
	if !w.decided {
		if w.status == 0 {
			w.status = http.StatusOK
		}
		held := w.buf
		w.buf = nil
		w.decide(false)
		if len(held) > 0 {
			_, _ = w.ResponseWriter.Write(held)
		}
	}
	if w.gz != nil {
		_ = w.gz.Close()
	}
}

func (w *writer) Flush() {
	if !w.decided {
		held := w.buf
		w.buf = nil
		w.decide(len(held) >= MinLength)
		_, _ = w.out(held)
	}
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *writer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *writer) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func bodyAllowed(status int) bool {
	return status >= 200 && status != http.StatusNoContent && status != http.StatusNotModified
}

func addVary(h http.Header) {
	for _, v := range h.Values("Vary") {
		for token := range strings.SplitSeq(v, ",") {
			if t := strings.TrimSpace(token); t == "*" || strings.EqualFold(t, "Accept-Encoding") {
				return
			}
		}
	}
	h.Add("Vary", "Accept-Encoding")
}

// echoGzipTag answers a 304 with the tag the client holds, where Caddy sends the identity one.
func echoGzipTag(h http.Header, asked string) {
	tag := h.Get("ETag")
	if strings.HasPrefix(tag, `"`) && strings.HasSuffix(tag, `"`) && len(tag) >= 2 {
		if gz := tag[:len(tag)-1] + `-gzip"`; strings.Contains(asked, gz) {
			h.Set("ETag", gz)
		}
	}
}
