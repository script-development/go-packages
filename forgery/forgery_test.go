package forgery_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/script-development/go-packages/forgery"
	"github.com/script-development/go-packages/session"
)

const (
	cookieName = "example-session"
	lifetime   = 120 * time.Minute
	passed     = `{"passed":true}`
	refusal    = "{\n    \"message\": \"CSRF token mismatch.\"\n}"
)

type app struct {
	t       *testing.T
	m       *session.Manager
	handler http.Handler
	server  *httptest.Server
}

func newApp(t *testing.T) *app {
	t.Helper()

	return newAppWith(t, false)
}

func newAppWith(t *testing.T, sameSiteLowerCase bool) *app {
	t.Helper()
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	m, err := session.New(session.Options{
		DB:         newFakeDB(t),
		Key:        bytes.Repeat([]byte{1}, 32),
		Label:      "example",
		CookieName: cookieName,
		Lifetime:   lifetime,
		ClientIP:   func(*http.Request) string { return "" },
		Secure:     func(*http.Request) bool { return false },
		Now:        func() time.Time { return now },

		SameSiteLowerCase: sameSiteLowerCase,
	})
	if err != nil {
		t.Fatal(err)
	}
	pass := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, passed)
	})
	checked := func(h http.Handler) http.Handler { return m.Around(forgery.Check(m, h)) }

	mux := http.NewServeMux()
	mux.Handle("GET /token", checked(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"token": session.From(r).CSRFToken()})
	})))
	mux.Handle("/write", checked(pass))
	mux.Handle("/exempt", m.Around(pass))
	mux.Handle("/outside", forgery.Check(m, m.Around(pass)))
	mux.Handle("POST /signin", checked(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := session.From(r).SignIn(r.Context(), 7); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})))
	mux.Handle("POST /quiet", checked(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})))
	mux.Handle("POST /nocontent", checked(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	mux.Handle("POST /stream", checked(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "a")
		before := len(w.Header().Values("Set-Cookie"))
		_, _ = io.WriteString(w, "b")
		_, _ = fmt.Fprint(w, len(w.Header().Values("Set-Cookie"))-before)
	})))
	mux.Handle("POST /echo", checked(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.FormValue("name"))
	})))
	mux.Handle("POST /body", checked(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(w, r.Body)
	})))
	a := &app{t: t, m: m, handler: mux, server: httptest.NewServer(mux)}
	t.Cleanup(a.server.Close)

	return a
}

// visitor is a browser's session after its first visit: its cookie, its token, and the XSRF-TOKEN
// value a frontend copies into X-XSRF-TOKEN.
type visitor struct {
	cookie, token, xsrf string
}

func (a *app) visit() visitor {
	a.t.Helper()
	res := a.do(newRequest(a.t, http.MethodGet, a.server.URL+"/token", nil))
	var body struct{ Token string }
	if err := json.Unmarshal([]byte(res.body), &body); err != nil || body.Token == "" {
		a.t.Fatalf("token %q: %v", res.body, err)
	}

	return visitor{cookie: mustCookie(a.t, res.Response, cookieName).Value, token: body.Token, xsrf: mustCookie(a.t, res.Response, "XSRF-TOKEN").Value}
}

type answer struct {
	*http.Response
	body string
}

func (a *app) do(req *http.Request) answer {
	a.t.Helper()
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		a.t.Fatal(err)
	}

	return answer{Response: res, body: string(b)}
}

func newRequest(t *testing.T, method, target string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		t.Fatal(err)
	}

	return req
}

func xsrfCookie(res *http.Response) *http.Cookie {
	for _, c := range res.Cookies() {
		if c.Name == "XSRF-TOKEN" {
			return c
		}
	}

	return nil
}

func mustCookie(t *testing.T, res *http.Response, name string) *http.Cookie {
	t.Helper()
	for _, c := range res.Cookies() {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", name, res.Header.Values("Set-Cookie"))

	return nil
}

type recordedCookie struct {
	MaxAge      int     `json:"max_age"`
	Path        string  `json:"path"`
	Domain      *string `json:"domain"`
	Secure      bool    `json:"secure"`
	HTTPOnly    bool    `json:"http_only"`
	SameSite    string  `json:"same_site"`
	Partitioned bool    `json:"partitioned"`
}

type row struct {
	Name        string            `json:"name"`
	Method      string            `json:"method"`
	Accept      string            `json:"accept"`
	Headers     map[string]string `json:"headers"`
	Tokens      map[string]string `json:"tokens"`
	Session     *bool             `json:"session"`
	ContentType string            `json:"content_type"`
	Body        *string           `json:"body"`
	Query       string            `json:"query"`

	Status       int             `json:"status"`
	ResponseType string          `json:"response_type"`
	Response     string          `json:"response"`
	XSRFCookie   *recordedCookie `json:"xsrf_cookie"`
}

func readFixture(t *testing.T, name string) []row {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Rows         []row             `json:"rows"`
		RecordedWith map[string]string `json:"recorded_with"`
	}
	if err := json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.RecordedWith["laravel/framework"] != "v13.44.1" || len(fixture.Rows) == 0 {
		t.Fatalf("%s: recorded with %v, %d rows", name, fixture.RecordedWith, len(fixture.Rows))
	}

	return fixture.Rows
}

// send makes a row's request as the recorder made it, with a fresh session's cookie and tokens.
func (a *app) send(r row) answer {
	a.t.Helper()
	mine, other := a.visit(), a.visit()
	value := func(carrier, kind string) string {
		switch {
		case kind == "right" && carrier == "X-XSRF-TOKEN":
			return mine.xsrf
		case kind == "right":
			return mine.token
		case kind == "wrong" && carrier == "X-XSRF-TOKEN":
			return other.xsrf
		case kind == "wrong":
			return other.token
		}

		return kind
	}
	header := http.Header{"Accept": {"application/json"}}
	if r.Accept != "" {
		header.Set("Accept", r.Accept)
	}
	for name, v := range r.Headers {
		header.Set(name, strings.NewReplacer("{plain}", mine.token, "{xsrf}", mine.xsrf).Replace(v))
	}
	query := url.Values{}
	var body string
	if r.Body != nil {
		body = strings.NewReplacer("{right}", mine.token, "{wrong}", other.token).Replace(*r.Body)
	}
	if r.ContentType != "" {
		header.Set("Content-Type", r.ContentType)
	}
	for carrier, kind := range r.Tokens {
		switch carrier {
		case "_token":
			header.Set("Content-Type", "application/x-www-form-urlencoded")
			body = url.Values{"_token": {value(carrier, kind)}}.Encode()
		case "?_token":
			query.Set("_token", value(carrier, kind))
		case "json:_token":
			header.Set("Content-Type", "application/json")
			b, _ := json.Marshal(map[string]string{"_token": value(carrier, kind)})
			body = string(b)
		default:
			header.Set(carrier, value(carrier, kind))
		}
	}
	if r.Session == nil || *r.Session {
		header.Set("Cookie", cookieName+"="+mine.cookie)
	}
	method := r.Method
	if method == "" {
		method = http.MethodPost
	}
	target := a.server.URL + "/write"
	switch {
	case r.Query != "":
		target += "?" + strings.NewReplacer("{right}", mine.token, "{wrong}", other.token).Replace(r.Query)
	case len(query) > 0:
		target += "?" + query.Encode()
	}
	req := newRequest(a.t, method, target, strings.NewReader(body))
	req.Header = header

	return a.do(req)
}

func sameAnswer(t *testing.T, got answer, want row) {
	t.Helper()
	if got.StatusCode != want.Status || got.body != want.Response || got.Header.Get("Content-Type") != want.ResponseType {
		t.Errorf("answer %d %q %q, Laravel's %d %q %q", got.StatusCode, got.Header.Get("Content-Type"), got.body, want.Status, want.ResponseType, want.Response)
	}
	c := xsrfCookie(got.Response)
	if (c != nil) != (want.XSRFCookie != nil) {
		t.Fatalf("XSRF-TOKEN cookie %v, Laravel's %v", c, want.XSRFCookie)
	}
	if c == nil {
		return
	}
	w := want.XSRFCookie
	domain := ""
	if w.Domain != nil {
		domain = *w.Domain
	}
	if c.MaxAge != w.MaxAge || c.Path != w.Path || c.Domain != domain || c.Secure != w.Secure || c.HttpOnly != w.HTTPOnly ||
		c.SameSite != http.SameSiteLaxMode || w.SameSite != "lax" || c.Partitioned != w.Partitioned {
		t.Errorf("XSRF-TOKEN cookie %+v, Laravel's %+v", c, w)
	}
}

func TestMatrix(t *testing.T) {
	a := newApp(t)
	for _, r := range readFixture(t, "matrix.json") {
		t.Run("should answer "+r.Name+" as Laravel does", func(t *testing.T) {
			sameAnswer(t, a.send(r), r)
		})
	}
}

// divergent holds the recorded edges this package answers differently, each with its own answer.
var divergent = map[string]row{
	"html no token":                {Status: 419, ResponseType: "application/json", Response: refusal},
	"html browser accept no token": {Status: 419, ResponseType: "application/json", Response: refusal},
	"right _token in a JSON body":  {Status: 419, ResponseType: "application/json", Response: refusal},
	"wrong _token in a JSON body before right X-CSRF-TOKEN": {Status: 200, ResponseType: "application/json", Response: passed,
		XSRFCookie: &recordedCookie{MaxAge: 7200, Path: "/", SameSite: "lax"}},
	"bearer without the session cookie, no token":    {Status: 200, ResponseType: "application/json", Response: passed},
	"bearer without the session cookie, same-origin": {Status: 200, ResponseType: "application/json", Response: passed},
	"NBSP-padded X-XSRF-TOKEN":                       {Status: 419, ResponseType: "application/json", Response: refusal},
}

func TestEdges(t *testing.T) {
	a := newApp(t)
	rows := readFixture(t, "edges.json")
	seen := 0
	for _, r := range rows {
		ours, diverges := divergent[r.Name]
		if !diverges {
			t.Run("should answer "+r.Name+" as Laravel does", func(t *testing.T) {
				sameAnswer(t, a.send(r), r)
			})

			continue
		}
		seen++
		t.Run("should answer "+r.Name+" as its divergence says", func(t *testing.T) {
			if ours.Status == r.Status && ours.Response == r.Response && (ours.XSRFCookie == nil) == (r.XSRFCookie == nil) {
				t.Fatal("Laravel answers this row as this package does, so it is no divergence")
			}
			sameAnswer(t, a.send(r), ours)
		})
	}
	if seen != len(divergent) {
		t.Errorf("%d of the %d divergences name a recorded row", seen, len(divergent))
	}
}

func (a *app) post(path string, header http.Header, body string) answer {
	a.t.Helper()
	req := newRequest(a.t, http.MethodPost, a.server.URL+path, strings.NewReader(body))
	req.Header = header

	return a.do(req)
}

func sessionCookie(v visitor) string {
	return cookieName + "=" + v.cookie
}

func TestPlacement(t *testing.T) {
	a := newApp(t)

	t.Run("should never check a route the app leaves out", func(t *testing.T) {
		v := a.visit()
		res := a.post("/exempt", http.Header{"Cookie": {sessionCookie(v)}, "Sec-Fetch-Site": {"cross-site"}}, "")
		if res.StatusCode != 200 || res.body != passed || xsrfCookie(res.Response) != nil {
			t.Fatalf("exempt route answered %d %q, XSRF-TOKEN %v", res.StatusCode, res.body, xsrfCookie(res.Response))
		}
		if res = a.post("/write", http.Header{"Cookie": {sessionCookie(v)}, "Sec-Fetch-Site": {"cross-site"}}, ""); res.StatusCode != 419 {
			t.Fatalf("checked route answered %d", res.StatusCode)
		}
	})

	t.Run("should answer 500 and run nothing when no session wraps the request", func(t *testing.T) {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			v := a.visit()
			req := newRequest(t, method, a.server.URL+"/outside", nil)
			req.Header.Set("Cookie", sessionCookie(v))
			req.Header.Set("Sec-Fetch-Site", "same-origin")
			req.Header.Set("X-CSRF-TOKEN", v.token)
			res := a.do(req)
			if res.StatusCode != 500 || strings.Contains(res.body, "passed") || xsrfCookie(res.Response) != nil {
				t.Errorf("%s answered %d %q, XSRF-TOKEN %v", method, res.StatusCode, res.body, xsrfCookie(res.Response))
			}
		}
	})
}

func TestBearer(t *testing.T) {
	a := newApp(t)

	cases := []struct {
		name    string
		header  http.Header
		cookie  bool
		checked bool
	}{
		{"should skip a bearer request without the session cookie", http.Header{"Authorization": {"Bearer abc"}}, false, false},
		{"should skip a bearer scheme in any case", http.Header{"Authorization": {"bEARER abc"}}, false, false},
		{"should read only the first Authorization header", http.Header{"Authorization": {"Bearer abc", "Basic abc"}}, false, false},
		{"should check another scheme", http.Header{"Authorization": {"Basic abc"}}, false, true},
		{"should check a later Bearer behind another scheme", http.Header{"Authorization": {"Basic abc", "Bearer abc"}}, false, true},
		{"should check a request with neither", http.Header{}, false, true},
		{"should check a bearer request with the session cookie", http.Header{"Authorization": {"Bearer abc"}}, true, true},
		{"should check a bearer request with an empty session cookie", http.Header{"Authorization": {"Bearer abc"}, "Cookie": {cookieName + "="}}, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			header := c.header.Clone()
			header.Set("Sec-Fetch-Site", "cross-site")
			if c.cookie {
				header.Set("Cookie", sessionCookie(a.visit()))
			}
			res := a.post("/write", header, "")
			switch {
			case c.checked && res.StatusCode != 419:
				t.Errorf("answered %d, want the check's 419", res.StatusCode)
			case !c.checked && (res.StatusCode != 200 || xsrfCookie(res.Response) != nil):
				t.Errorf("answered %d with XSRF-TOKEN %v, want the handler's 200 and no cookie", res.StatusCode, xsrfCookie(res.Response))
			}
		})
	}

	t.Run("should pass a bearer request with the session cookie and its token", func(t *testing.T) {
		v := a.visit()
		res := a.post("/write", http.Header{"Authorization": {"Bearer abc"}, "Cookie": {sessionCookie(v)}, "X-XSRF-TOKEN": {v.xsrf}}, "")
		if res.StatusCode != 200 || xsrfCookie(res.Response) == nil {
			t.Errorf("answered %d with XSRF-TOKEN %v", res.StatusCode, xsrfCookie(res.Response))
		}
	})
}

func TestMethods(t *testing.T) {
	a := newApp(t)

	t.Run("should check a reading method written in lowercase", func(t *testing.T) {
		for _, method := range []string{"get", "head", "options"} {
			req := newRequest(t, method, a.server.URL+"/write", nil)
			req.Header.Set("Cookie", sessionCookie(a.visit()))
			if res := a.do(req); res.StatusCode != 419 {
				t.Errorf("%s answered %d", method, res.StatusCode)
			}
		}
	})
}

func TestRepeatedHeaders(t *testing.T) {
	a := newApp(t)

	for _, name := range []string{"Sec-Fetch-Site", "X-CSRF-TOKEN", "X-XSRF-TOKEN"} {
		t.Run("should join a repeated "+name+" as PHP sees it", func(t *testing.T) {
			v := a.visit()
			value := map[string]string{"Sec-Fetch-Site": "same-origin", "X-CSRF-TOKEN": v.token, "X-XSRF-TOKEN": v.xsrf}[name]
			header := http.Header{"Cookie": {sessionCookie(v)}, name: {value}}
			if res := a.post("/write", header, ""); res.StatusCode != 200 {
				t.Fatalf("once: answered %d", res.StatusCode)
			}
			header[name] = []string{value, value}
			if res := a.post("/write", header, ""); res.StatusCode != 419 {
				t.Errorf("twice: answered %d", res.StatusCode)
			}
		})
	}
}

func TestForm(t *testing.T) {
	a := newApp(t)
	form := http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}

	t.Run("should leave the form body to the handler", func(t *testing.T) {
		v := a.visit()
		header := form.Clone()
		header.Set("Cookie", sessionCookie(v))
		if res := a.post("/echo", header, "_token="+v.token+"&name=example"); res.StatusCode != 200 || res.body != "example" {
			t.Errorf("answered %d %q", res.StatusCode, res.body)
		}
	})

	t.Run("should read a form body up to Go's bound", func(t *testing.T) {
		v := a.visit()
		header := form.Clone()
		header.Set("Cookie", sessionCookie(v))
		within := "_token=" + v.token + "&pad="
		within += strings.Repeat("a", 10<<20-len(within))
		if res := a.post("/write", header, within); res.StatusCode != 200 {
			t.Errorf("at the bound: answered %d", res.StatusCode)
		}
		if res := a.post("/write", header, within+"a"); res.StatusCode != 419 {
			t.Errorf("a byte past it: answered %d", res.StatusCode)
		}
	})

	t.Run("should stop reading a form body at the bound", func(t *testing.T) {
		v := a.visit()
		body := io.MultiReader(strings.NewReader("_token="+v.token+"&pad="), endless{})
		req := httptest.NewRequest(http.MethodPost, "/write", body)
		req.Header = form.Clone()
		req.Header.Set("Cookie", sessionCookie(v))
		res := httptest.NewRecorder()
		a.handler.ServeHTTP(res, req)
		if res.Code != 419 {
			t.Errorf("answered %d", res.Code)
		}
	})

	t.Run("should read no _token from a form body that fails", func(t *testing.T) {
		v := a.visit()
		req := httptest.NewRequest(http.MethodPost, "/write", io.MultiReader(strings.NewReader("_token="+v.token), failing{}))
		req.Header = form.Clone()
		req.Header.Set("Cookie", sessionCookie(v))
		res := httptest.NewRecorder()
		a.handler.ServeHTTP(res, req)
		if res.Code != 419 {
			t.Errorf("answered %d", res.Code)
		}
	})

	t.Run("should read a form body whose media type has a malformed parameter", func(t *testing.T) {
		v := a.visit()
		header := http.Header{"Content-Type": {"application/x-www-form-urlencoded; charset"}, "Cookie": {sessionCookie(v)}}
		if res := a.post("/write", header, "_token="+v.token); res.StatusCode != 200 {
			t.Errorf("answered %d", res.StatusCode)
		}
	})

	t.Run("should refuse a multipart body that doesn't parse", func(t *testing.T) {
		v := a.visit()
		header := http.Header{"Content-Type": {"multipart/form-data"}, "Cookie": {sessionCookie(v)}}
		if res := a.post("/write?_token="+v.token, header, "_token="+v.token); res.StatusCode != 200 {
			t.Errorf("answered %d, want the query's token read", res.StatusCode)
		}
	})

	t.Run("should read a form body only for the methods Symfony reads it for", func(t *testing.T) {
		for method, want := range map[string]int{"PUT": 200, "PATCH": 200, "DELETE": 200, "QUERY": 200, "PURGE": 419} {
			v := a.visit()
			req := newRequest(t, method, a.server.URL+"/write", strings.NewReader("_token="+v.token))
			req.Header = form.Clone()
			req.Header.Set("Cookie", sessionCookie(v))
			if res := a.do(req); res.StatusCode != want {
				t.Errorf("%s answered %d, want %d", method, res.StatusCode, want)
			}
		}
	})

	t.Run("should read _token from a multipart body", func(t *testing.T) {
		for token, want := range map[string]int{"right": 200, "padded": 200, "wrong": 419} {
			v := a.visit()
			var body bytes.Buffer
			mw := multipart.NewWriter(&body)
			_ = mw.WriteField("_token", map[string]string{"right": v.token, "padded": "\u00a0" + v.token + " ", "wrong": a.visit().token}[token])
			_ = mw.Close()
			header := http.Header{"Content-Type": {mw.FormDataContentType()}, "Cookie": {sessionCookie(v)}}
			if res := a.post("/write", header, body.String()); res.StatusCode != want {
				t.Errorf("%s token answered %d, want %d", token, res.StatusCode, want)
			}
		}
	})

	t.Run("should take the body's _token over the query's", func(t *testing.T) {
		v := a.visit()
		header := form.Clone()
		header.Set("Cookie", sessionCookie(v))
		if res := a.post("/write?_token="+v.token, header, "_token="+a.visit().token); res.StatusCode != 419 {
			t.Errorf("answered %d", res.StatusCode)
		}
		if res := a.post("/write?_token="+a.visit().token, header, "_token="+v.token); res.StatusCode != 200 {
			t.Errorf("answered %d", res.StatusCode)
		}
	})

	t.Run("should refuse _token as an array even before a plain one", func(t *testing.T) {
		v := a.visit()
		header := form.Clone()
		header.Set("Cookie", sessionCookie(v))
		if res := a.post("/write", header, "_token[]=a&_token="+v.token); res.StatusCode != 419 {
			t.Errorf("answered %d", res.StatusCode)
		}
	})

	t.Run("should refuse _token as an array in the query", func(t *testing.T) {
		v := a.visit()
		if res := a.post("/write?_token[a]="+v.token, http.Header{"Cookie": {sessionCookie(v)}, "X-CSRF-TOKEN": {v.token}}, ""); res.StatusCode != 419 {
			t.Errorf("answered %d", res.StatusCode)
		}
		if res := a.post("/write?_token[="+v.token, http.Header{"Cookie": {sessionCookie(v)}, "X-CSRF-TOKEN": {v.token}}, ""); res.StatusCode != 200 {
			t.Errorf("an unclosed bracket: answered %d", res.StatusCode)
		}
	})
}

// multipartBound is Go's memory bound for a multipart form, past which Check reads no _token from
// the body.
const multipartBound = 32 << 20

// multipartBody is a form of size bytes: _token, then a file part that fills it.
func multipartBody(t *testing.T, token string, size int) (body, contentType string) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("_token", token)
	fw, err := mw.CreateFormFile("upload", "upload.bin")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(bytes.Repeat([]byte("a"), size-b.Len()-len("\r\n--"+mw.Boundary()+"--\r\n")))
	_ = mw.Close()
	if b.Len() != size {
		t.Fatalf("built %d bytes, not %d", b.Len(), size)
	}

	return b.String(), mw.FormDataContentType()
}

func TestMultipart(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	a := newApp(t)

	t.Run("should leave the multipart body to the handler", func(t *testing.T) {
		for _, size := range []int{1 << 10, multipartBound} {
			v := a.visit()
			body, contentType := multipartBody(t, v.token, size)
			header := http.Header{"Content-Type": {contentType}, "Cookie": {sessionCookie(v)}}
			if res := a.post("/body", header, body); res.StatusCode != 200 || res.body != body {
				t.Errorf("%d bytes: answered %d with %d bytes", size, res.StatusCode, len(res.body))
			}
		}
	})

	t.Run("should read no _token from a multipart body past the bound", func(t *testing.T) {
		v := a.visit()
		body, contentType := multipartBody(t, v.token, multipartBound+1)
		header := http.Header{"Content-Type": {contentType}, "Cookie": {sessionCookie(v)}}
		if res := a.post("/body", header, body); res.StatusCode != 419 {
			t.Errorf("the form's token: answered %d", res.StatusCode)
		}
		header.Set("X-CSRF-TOKEN", v.token)
		if res := a.post("/body", header, body); res.StatusCode != 200 || res.body != body {
			t.Errorf("X-CSRF-TOKEN: answered %d with %d bytes", res.StatusCode, len(res.body))
		}
	})

	t.Run("should stop reading a multipart body at the bound", func(t *testing.T) {
		v := a.visit()
		head, contentType := multipartBody(t, v.token, 1<<10)
		head = head[:strings.LastIndex(head, "\r\n--")]
		read := &counting{r: io.MultiReader(strings.NewReader(head), io.LimitReader(endless{}, 2*multipartBound))}
		var before int
		var got []byte
		h := a.m.Around(forgery.Check(a.m, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			before = read.n
			got, _ = io.ReadAll(io.LimitReader(r.Body, multipartBound+2))
		})))
		req := httptest.NewRequest(http.MethodPost, "/write", read)
		req.Header = http.Header{"Content-Type": {contentType}, "Cookie": {sessionCookie(v)}}
		req.Header.Set("X-CSRF-TOKEN", v.token)
		h.ServeHTTP(httptest.NewRecorder(), req)
		want := head + strings.Repeat("a", multipartBound+2-len(head))
		if before != multipartBound+1 || string(got) != want {
			t.Errorf("read %d bytes before the handler, which got %d bytes", before, len(got))
		}
	})

	t.Run("should write no part of a multipart body to disk", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("TMPDIR", dir)
		files := func() []os.DirEntry {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}

			return entries
		}
		v := a.visit()
		past, contentType := multipartBody(t, v.token, multipartBound+1<<20)
		_, params, _ := mime.ParseMediaType(contentType)
		form, err := multipart.NewReader(strings.NewReader(past), params["boundary"]).ReadForm(1 << 10)
		if err != nil || len(files()) == 0 {
			t.Fatalf("a form read the way that spills to disk wrote nothing to %s: %v", dir, err)
		}
		_ = form.RemoveAll()
		if left := files(); len(left) != 0 {
			t.Fatalf("%d files left", len(left))
		}
		under, underType := multipartBody(t, v.token, multipartBound)
		header := http.Header{"Content-Type": {underType}, "Cookie": {sessionCookie(v)}}
		if res := a.post("/write", header, under); res.StatusCode != 200 {
			t.Errorf("at the bound: answered %d", res.StatusCode)
		}
		header = http.Header{"Content-Type": {contentType}, "Cookie": {sessionCookie(v)}, "X-CSRF-TOKEN": {v.token}}
		if res := a.post("/write", header, past); res.StatusCode != 200 {
			t.Errorf("past the bound: answered %d", res.StatusCode)
		}
		if left := files(); len(left) != 0 {
			t.Errorf("%d files left in %s, the first %s", len(left), dir, left[0].Name())
		}
	})
}

type counting struct {
	r io.Reader
	n int
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n

	return n, err
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}

	return len(p), nil
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, errors.New("the connection broke") }

func TestCookie(t *testing.T) {
	a := newApp(t)

	t.Run("should carry the session's token after a sign-in in the handler", func(t *testing.T) {
		v := a.visit()
		res := a.post("/signin", http.Header{"Cookie": {sessionCookie(v)}, "X-XSRF-TOKEN": {v.xsrf}}, "")
		if res.StatusCode != 200 {
			t.Fatalf("sign-in answered %d", res.StatusCode)
		}
		signedIn := visitor{cookie: mustCookie(t, res.Response, cookieName).Value, xsrf: mustCookie(t, res.Response, "XSRF-TOKEN").Value}
		if signedIn.xsrf == v.xsrf {
			t.Fatal("the cookie kept the token from before the sign-in")
		}
		if res := a.post("/write", http.Header{"Cookie": {sessionCookie(signedIn)}, "X-XSRF-TOKEN": {signedIn.xsrf}}, ""); res.StatusCode != 200 {
			t.Errorf("the new cookie answered %d", res.StatusCode)
		}
		if res := a.post("/write", http.Header{"Cookie": {sessionCookie(signedIn)}, "X-XSRF-TOKEN": {v.xsrf}}, ""); res.StatusCode != 419 {
			t.Errorf("the old cookie answered %d", res.StatusCode)
		}
	})

	t.Run("should be added once, however often the handler writes", func(t *testing.T) {
		v := a.visit()
		res := a.post("/stream", http.Header{"Cookie": {sessionCookie(v)}, "X-CSRF-TOKEN": {v.token}}, "")
		if res.body != "ab0" || len(res.Header.Values("Set-Cookie")) != 2 {
			t.Errorf("answered %q with %q", res.body, res.Header.Values("Set-Cookie"))
		}
	})

	t.Run("should be set however the handler answers", func(t *testing.T) {
		for _, path := range []string{"/quiet", "/nocontent"} {
			v := a.visit()
			res := a.post(path, http.Header{"Cookie": {sessionCookie(v)}, "X-CSRF-TOKEN": {v.token}}, "")
			if c := xsrfCookie(res.Response); c == nil || c.Value != v.xsrf {
				t.Errorf("%s answered %d with XSRF-TOKEN %v", path, res.StatusCode, c)
			}
		}
	})
}

func TestRefusalEchoesNothing(t *testing.T) {
	a := newApp(t)

	t.Run("should echo no token, XSRF or Authorization value, and the session cookie only as session refreshes it", func(t *testing.T) {
		v, other := a.visit(), a.visit()
		header := http.Header{
			"Cookie":         {sessionCookie(v)},
			"X-CSRF-TOKEN":   {other.token},
			"X-XSRF-TOKEN":   {other.xsrf},
			"Authorization":  {"Basic c2VjcmV0LWV4YW1wbGU="},
			"Content-Type":   {"application/x-www-form-urlencoded"},
			"Sec-Fetch-Site": {"cross-site"},
		}
		res := a.post("/write", header, "_token="+other.token)
		if res.StatusCode != 419 || res.body != refusal {
			t.Fatalf("answered %d %q", res.StatusCode, res.body)
		}
		answer := res.body
		for name, values := range res.Header {
			if name != "Set-Cookie" {
				answer += name + ": " + strings.Join(values, "\n") + "\n"
			}
		}
		for _, c := range res.Cookies() {
			if c.Name != cookieName {
				t.Errorf("the refusal sets %s", c.Name)
			}
		}
		// The session's own cookie comes back as session refreshes it on every answer, and holds
		// nothing else.
		for _, s := range []string{v.cookie, v.token, v.xsrf, other.token, other.xsrf, "c2VjcmV0LWV4YW1wbGU="} {
			if strings.Contains(answer, s) {
				t.Errorf("the refusal holds %q", s)
			}
		}
	})
}

func TestCheckWith(t *testing.T) {
	a := newApp(t)
	pass := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, passed) })
	serve := func(t *testing.T, opts forgery.Options, header http.Header) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/write", nil)
		req.Header = header
		res := httptest.NewRecorder()
		a.m.Around(forgery.CheckWith(a.m, opts, pass)).ServeHTTP(res, req)

		return res
	}
	refuse := func(t *testing.T, opts forgery.Options) string {
		t.Helper()
		res := serve(t, opts, http.Header{"Cookie": {sessionCookie(a.visit())}})
		if res.Code != 419 || res.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("answered %d %q", res.Code, res.Header().Get("Content-Type"))
		}

		return res.Body.String()
	}

	t.Run("should answer 419 with the app's message as the handler encodes it", func(t *testing.T) {
		want := "{\n    \"message\": \"Page expired/reload \\u00e9\"\n}"
		if got := refuse(t, forgery.Options{Message: "Page expired/reload \u00e9"}); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("should escape the message as json_encode does with the handler's flags", func(t *testing.T) {
		for message, want := range map[string]string{
			`a"b\c`:                     `a\"b\\c`,
			"tab\tnl\nx\x01y\x7f":       `tab\tnl\nx\u0001y` + "\x7f",
			"emoji \U0001F600 ls\u2028": `emoji \ud83d\ude00 ls\u2028`,
			"//":                        "//",
		} {
			if got := refuse(t, forgery.Options{Message: message}); got != "{\n    \"message\": \""+want+"\"\n}" {
				t.Errorf("%q: got %q", message, got)
			}
		}
	})

	t.Run("should answer with Laravel's own message when none is set", func(t *testing.T) {
		if got := refuse(t, forgery.Options{}); got != refusal {
			t.Errorf("got %q", got)
		}
	})

	t.Run("should pass a write with the right token and set its XSRF-TOKEN", func(t *testing.T) {
		v := a.visit()
		res := serve(t, forgery.Options{Message: "Page expired."}, http.Header{"Cookie": {sessionCookie(v)}, "X-Csrf-Token": {v.token}})
		if c := xsrfCookie(res.Result()); res.Code != 200 || res.Body.String() != passed || c == nil || c.Value != v.xsrf {
			t.Errorf("answered %d %q with XSRF-TOKEN %v", res.Code, res.Body.String(), c)
		}
	})

	t.Run("should panic on a message that isn't valid UTF-8", func(t *testing.T) {
		defer func() {
			if got := recover(); got != "forgery: Options.Message isn't valid UTF-8" {
				t.Errorf("CheckWith panicked with %v", got)
			}
		}()
		forgery.CheckWith(a.m, forgery.Options{Message: "bad\xffutf8"}, pass)
	})
}
