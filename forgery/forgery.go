// Package forgery refuses forged writes as Laravel 13's PreventRequestForgery does, on the routes an
// app wraps in Check, and sets the XSRF-TOKEN cookie a frontend copies into X-XSRF-TOKEN.
package forgery

import (
	"bytes"
	"crypto/subtle"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/script-development/go-packages/internal/flushing"
	"github.com/script-development/go-packages/internal/phpstr"
	"github.com/script-development/go-packages/phpjson"
	"github.com/script-development/go-packages/session"
)

// Go's own bounds for a form body: ParseForm's for a urlencoded one, FormValue's memory for a
// multipart one, which is read whole into memory so no part of it goes to disk.
const (
	maxFormBytes      = 10 << 20
	maxMultipartBytes = 32 << 20
)

// Check runs next for a request Laravel's rule lets through and answers any other with 419. It reads
// the request's session, so it goes inside m.Around. A request that carries no session cookie but a
// bearer token isn't checked: it has no session to forge, and it is left to the bearer guard. A form
// body read for _token is put back for next, which parses it itself: Check fills neither r.PostForm
// nor r.MultipartForm.
func Check(m *session.Manager, next http.Handler) http.Handler {
	return CheckWith(m, Options{}, next)
}

// Options changes what Check answers.
type Options struct {
	// Message is the 419's message, as an app that maps TokenMismatchException to its own sends it.
	// Empty is Laravel's own, "CSRF token mismatch.".
	Message string
}

// CheckWith is Check with opts. It panics on a Message that isn't valid UTF-8.
func CheckWith(m *session.Manager, opts Options, next http.Handler) http.Handler {
	message := opts.Message
	if message == "" {
		message = "CSRF token mismatch."
	}
	refusal := refusalBody(message)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if bearerOnly(r, m.CookieName()) {
			next.ServeHTTP(w, r)

			return
		}
		s := session.From(r)
		if s == nil {
			http.Error(w, "Server Error", http.StatusInternalServerError)

			return
		}
		if !reading(r.Method) && header(r, "Sec-Fetch-Site") != "same-origin" && !tokensMatch(r, s) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(419)
			_, _ = io.WriteString(w, refusal)

			return
		}
		cw := &withCookie{ResponseWriter: w, r: r, m: m}
		next.ServeHTTP(cw, r)
		cw.add()
	})
}

// refusalBody is Laravel's answer to a token mismatch, as its handler renders it for a request that
// expects JSON: json_encode with JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES.
func refusalBody(message string) string {
	if !utf8.ValidString(message) {
		panic("forgery: Options.Message isn't valid UTF-8")
	}
	parts := strings.Split(message, "/")
	for i, part := range parts {
		var j phpjson.Writer
		j.String(part)
		quoted := j.Text()
		parts[i] = quoted[1 : len(quoted)-1]
	}

	return "{\n    \"message\": \"" + strings.Join(parts, "/") + "\"\n}"
}

func bearerOnly(r *http.Request, cookieName string) bool {
	if _, err := r.Cookie(cookieName); err == nil {
		return false
	}
	scheme, _, _ := strings.Cut(r.Header.Get("Authorization"), " ")

	return strings.EqualFold(scheme, "Bearer")
}

func reading(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

// header joins a repeated header with ", ", as PHP sees it behind a FastCGI proxy.
func header(r *http.Request, name string) string {
	return strings.Join(r.Header.Values(name), ", ")
}

// falsy is PHP's falsy for a string.
func falsy(s string) bool {
	return s == "" || s == "0"
}

func equal(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// tokensMatch is Laravel's: `_token`, unless falsy, else X-CSRF-TOKEN, each against the session's
// token; only when both are falsy, X-XSRF-TOKEN against the session's XSRF cookie.
func tokensMatch(r *http.Request, s *session.Session) bool {
	token, array := formToken(r)
	if array {
		return false
	}
	if falsy(token) {
		token = header(r, "X-CSRF-TOKEN")
	}
	if !falsy(token) {
		return equal(token, s.CSRFToken())
	}
	xsrf := header(r, "X-XSRF-TOKEN")

	return equal(xsrf, s.XSRFCookie())
}

// formToken is `_token` as Laravel's input reads it, after the global TrimStrings and
// ConvertEmptyStringsToNull: from the form body over the query string, the last value of each,
// trimmed, and an array where a key indexes it, as `_token[]` does. A JSON body isn't read.
func formToken(r *http.Request) (token string, array bool) {
	if values := bodyForm(r); values != nil {
		if token, array, found := lookup(values); found {
			return token, array
		}
	}
	token, array, _ = lookup(r.URL.Query())

	return token, array
}

func lookup(values url.Values) (token string, array, found bool) {
	for key := range values {
		if strings.HasPrefix(key, "_token[") && strings.Contains(key[len("_token["):], "]") {
			return "", true, true
		}
	}
	if v := values["_token"]; len(v) > 0 {
		return phpstr.Trim(v[len(v)-1]), false, true
	}

	return "", false, false
}

// bodyForm is the body's form fields, urlencoded or multipart, as PHP and Symfony read them: for
// POST, PUT, DELETE, PATCH and QUERY only. The body is put back for the handler.
func bodyForm(r *http.Request) url.Values {
	switch r.Method {
	case http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, "QUERY":
	default:
		return nil
	}
	media, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch {
	case media == "application/x-www-form-urlencoded":
		read, err := io.ReadAll(io.LimitReader(r.Body, maxFormBytes+1))
		r.Body = readCloser{io.MultiReader(bytes.NewReader(read), r.Body), r.Body}
		if err != nil || len(read) > maxFormBytes {
			return nil
		}
		values, _ := url.ParseQuery(string(read))

		return values
	case media == "multipart/form-data":
		read, err := io.ReadAll(io.LimitReader(r.Body, maxMultipartBytes+1))
		r.Body = readCloser{io.MultiReader(bytes.NewReader(read), r.Body), r.Body}
		if err != nil || len(read) > maxMultipartBytes {
			return nil
		}
		form, err := multipart.NewReader(bytes.NewReader(read), params["boundary"]).ReadForm(maxMultipartBytes)
		if err != nil {
			return nil
		}

		return form.Value
	}

	return nil
}

type readCloser struct {
	io.Reader
	io.Closer
}

// withCookie adds the XSRF-TOKEN cookie before the answer's headers go out. It reads the session
// then, as Laravel does after the handler, so a sign-in or a logout in the handler is reflected.
type withCookie struct {
	http.ResponseWriter
	r     *http.Request
	m     *session.Manager
	added bool
}

func (w *withCookie) add() {
	if w.added {
		return
	}
	w.added = true
	w.m.SetXSRFToken(w.ResponseWriter, w.r)
}

func (w *withCookie) WriteHeader(status int) {
	w.add()
	w.ResponseWriter.WriteHeader(status)
}

func (w *withCookie) Write(b []byte) (int, error) {
	w.add()

	return w.ResponseWriter.Write(b)
}

func (w *withCookie) Flush() {
	_ = w.FlushError()
}

// FlushError sets XSRF-TOKEN first, and only when the writers beneath can flush, so a refused flush
// leaves the cookie to a later sign-in. withCookie has no Unwrap: a ResponseController would flush
// through it before the cookie is set, and Hijack past it.
func (w *withCookie) FlushError() error {
	if !w.CanFlush() {
		return http.ErrNotSupported
	}
	w.add()

	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *withCookie) CanFlush() bool {
	return flushing.Supported(w.ResponseWriter)
}

func (w *withCookie) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
}

func (w *withCookie) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(w.ResponseWriter).SetReadDeadline(deadline)
}
