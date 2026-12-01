package spa

import (
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"
)

const policy = "default-src 'self'; script-src 'self'; style-src 'self'; object-src 'none'"

const shellText = `<!doctype html><html><head>{{.Tags}}<script nonce="{{.Nonce}}">window.app = {{.Data}};</script></head><body>the shell</body></html>`

func distFS(t *testing.T) fs.FS {
	t.Helper()
	root, err := os.OpenRoot("testdata/dist")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })

	return root.FS()
}

func mapDist(t *testing.T) fstest.MapFS {
	t.Helper()
	m := fstest.MapFS{}
	err := fs.WalkDir(os.DirFS("testdata/dist"), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(filepath.Join("testdata/dist", name))
		m[name] = &fstest.MapFile{Data: data}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return m
}

func pages(t *testing.T) *template.Template {
	t.Helper()
	p := template.Must(template.New("403").Parse(`<h1>Forbidden</h1>`))
	template.Must(p.New("404").Parse(`<h1>Not here</h1><script nonce="{{.Nonce}}">go()</script>`))
	template.Must(p.New("500").Parse(`<h1>Broken {{.Status}}</h1>`))

	return p
}

func apiError(w http.ResponseWriter, _ *http.Request, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"message":%q}`, http.StatusText(status))
}

func options(t *testing.T) Options {
	t.Helper()

	return Options{
		Dist:     distFS(t),
		Entries:  []string{"src/main.ts", "src/app.css"},
		Exclude:  []string{"api", "/auth/"},
		Shell:    template.Must(template.New("shell").Parse(shellText)),
		Pages:    pages(t),
		Data:     func(*http.Request) any { return map[string]string{"name": "demo"} },
		CSP:      policy,
		Nonce:    true,
		APIError: apiError,
		Hashed:   func(string) bool { return true },
	}
}

func server(t *testing.T, o Options) *Server {
	t.Helper()
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func do(h http.Handler, method, target string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, target, nil))

	return w
}

// doPath asks for a path as the router hands it over, decoded, where a target such as "//x" would
// be read as a host.
func doPath(h http.Handler, method, p string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/", nil)
	r.URL.Path = p
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

var cspNonce = regexp.MustCompile(`'nonce-([^']*)'`)

func nonceOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	found := cspNonce.FindAllStringSubmatch(w.Header().Get("Content-Security-Policy"), -1)
	if len(found) != 1 {
		t.Fatalf("the CSP %q holds %d nonces, want 1", w.Header().Get("Content-Security-Policy"), len(found))
	}

	return found[0][1]
}

func TestNew(t *testing.T) {
	t.Run("should fail the start on a manifest or options it can't serve", func(t *testing.T) {
		for name, change := range map[string]func(o *Options, m fstest.MapFS){
			"missing manifest":      func(_ *Options, m fstest.MapFS) { delete(m, ".vite/manifest.json") },
			"manifest not JSON":     func(_ *Options, m fstest.MapFS) { m[".vite/manifest.json"].Data = []byte("{") },
			"manifest a directory":  func(o *Options, _ fstest.MapFS) { o.Manifest = "assets" },
			"entry not in manifest": func(o *Options, _ fstest.MapFS) { o.Entries = []string{"src/other.ts"} },
			"entry not an entry":    func(o *Options, _ fstest.MapFS) { o.Entries = []string{"_shared-C9d0E1f2.js"} },
			"no entries":            func(o *Options, _ fstest.MapFS) { o.Entries = nil },
			"named file missing":    func(_ *Options, m fstest.MapFS) { delete(m, "assets/shared-A2b3C4d5.css") },
			"named file a directory": func(o *Options, m fstest.MapFS) {
				o.Entries = []string{"src/main.ts"}
				m[".vite/manifest.json"].Data = []byte(`{"src/main.ts": {"file": "assets/main-A1b2C3d4.js", "isEntry": true, "css": ["assets"]}}`)
			},
			"named file outside": func(o *Options, m fstest.MapFS) {
				o.Entries = []string{"src/main.ts"}
				m[".vite/manifest.json"].Data = []byte(`{"src/main.ts": {"file": "../main.js", "isEntry": true}}`)
			},
			"chunk without a file": func(o *Options, m fstest.MapFS) {
				o.Entries = []string{"src/main.ts"}
				m[".vite/manifest.json"].Data = []byte(`{"src/main.ts": {"isEntry": true}}`)
			},
			"import not in manifest": func(o *Options, m fstest.MapFS) {
				o.Entries = []string{"src/main.ts"}
				m[".vite/manifest.json"].Data = []byte(`{"src/main.ts": {"file": "assets/main-A1b2C3d4.js", "isEntry": true, "imports": ["_gone.js"]}}`)
			},
			"no 500 page":               func(o *Options, _ fstest.MapFS) { o.Pages = template.Must(template.New("403").Parse("")) },
			"no shell":                  func(o *Options, _ fstest.MapFS) { o.Shell = nil },
			"nonce without script-src":  func(o *Options, _ fstest.MapFS) { o.CSP = "default-src 'self'" },
			"nonce without a CSP":       func(o *Options, _ fstest.MapFS) { o.CSP = "" },
			"base without a slash":      func(o *Options, _ fstest.MapFS) { o.Base = "/build" },
			"base not rooted":           func(o *Options, _ fstest.MapFS) { o.Base = "build/" },
			"base not clean":            func(o *Options, _ fstest.MapFS) { o.Base = "/a/../build/" },
			"base naming a host":        func(o *Options, _ fstest.MapFS) { o.Base = "//" },
			"exclude without APIError":  func(o *Options, _ fstest.MapFS) { o.APIError = nil },
			"exclude naming no segment": func(o *Options, _ fstest.MapFS) { o.Exclude = []string{"/"} },
			"assets dir not a path":     func(o *Options, _ fstest.MapFS) { o.AssetsDir = "../assets" },
			"assets dir the root":       func(o *Options, _ fstest.MapFS) { o.AssetsDir = "." },
			"exclude naming the root":   func(o *Options, _ fstest.MapFS) { o.Exclude = []string{"."} },
			"no dist":                   func(o *Options, _ fstest.MapFS) { o.Dist = nil },
			"no pages":                  func(o *Options, _ fstest.MapFS) { o.Pages = nil },
		} {
			o := options(t)
			m := mapDist(t)
			o.Dist = m
			change(&o, m)

			if _, err := New(o); err == nil {
				t.Errorf("%s: New started", name)
			}
		}
	})

	t.Run("should start on the fixture build", func(t *testing.T) {
		o := options(t)
		o.Dist = mapDist(t)
		if _, err := New(o); err != nil {
			t.Fatal(err)
		}
	})
}

func TestShell(t *testing.T) {
	t.Run("should load each entry's stylesheets, its imports' stylesheets, itself and a modulepreload for each import, at Base", func(t *testing.T) {
		o := options(t)
		o.Base = "/build/"
		w := do(server(t, o), http.MethodGet, "/")
		n := nonceOf(t, w)
		want := strings.ReplaceAll(`<link rel="stylesheet" href="/build/assets/main-B6c7D8e9.css" nonce="N">
<link rel="stylesheet" href="/build/assets/shared-A2b3C4d5.css" nonce="N">
<script type="module" src="/build/assets/main-A1b2C3d4.js" nonce="N"></script>
<link rel="modulepreload" href="/build/assets/shared-C9d0E1f2.js" nonce="N">
<link rel="stylesheet" href="/build/assets/app-D4e5F6a7.css" nonce="N">
`, "N", n)
		if !strings.Contains(w.Body.String(), "<head>"+want+"<script") {
			t.Errorf("the shell is\n%s\nwant its tags\n%s", w.Body, want)
		}
		if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
			t.Errorf("the shell is %d %q", w.Code, w.Header().Get("Content-Type"))
		}
		if !strings.Contains(w.Body.String(), `window.app = {"name":"demo"};`) {
			t.Errorf("the shell lacks its data: %s", w.Body)
		}
	})

	t.Run("should hand out the same shell whatever the request says", func(t *testing.T) {
		o := options(t)
		o.Nonce = false
		s := server(t, o)
		want := do(s, http.MethodGet, "/").Body.String()
		for _, target := range []string{"http://evil.test/", "/x/%3Cscript%3E/y?z=%22", "//evil.test/assets/"} {
			r := httptest.NewRequest(http.MethodGet, target, nil)
			r.Header.Set("X-Forwarded-Host", "evil.test")
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if got := w.Body.String(); got != want {
				t.Errorf("%s: the shell is\n%s\nwant\n%s", target, got, want)
			}
		}
	})

	t.Run("should list each chunk once where imports go round in a circle", func(t *testing.T) {
		o := options(t)
		m := mapDist(t)
		m[".vite/manifest.json"].Data = []byte(`{
			"src/main.ts": {"file": "assets/main-A1b2C3d4.js", "isEntry": true, "imports": ["_a.js"]},
			"_a.js": {"file": "assets/shared-C9d0E1f2.js", "imports": ["_b.js"]},
			"_b.js": {"file": "assets/later-F1a2B3c4.js", "imports": ["_a.js"]}
		}`)
		o.Dist, o.Entries, o.Nonce = m, []string{"src/main.ts"}, false
		body := do(server(t, o), http.MethodGet, "/").Body.String()
		want := `<script type="module" src="/assets/main-A1b2C3d4.js"></script>
<link rel="modulepreload" href="/assets/later-F1a2B3c4.js">
<link rel="modulepreload" href="/assets/shared-C9d0E1f2.js">
`
		if !strings.Contains(body, "<head>"+want+"<script") {
			t.Errorf("the shell is\n%s\nwant its tags\n%s", body, want)
		}
	})
}

var startTag = regexp.MustCompile(`<(script|link)\b[^>]*>`)

func TestNonce(t *testing.T) {
	t.Run("should put one request's nonce in its CSP and on every tag of its shell, and another on the next request", func(t *testing.T) {
		s := server(t, options(t))
		first := do(s, http.MethodGet, "/")
		n := nonceOf(t, first)
		tags := startTag.FindAllString(first.Body.String(), -1)
		if len(tags) != 6 {
			t.Fatalf("the shell holds %d script and link tags, want 6: %s", len(tags), first.Body)
		}
		for _, tag := range tags {
			if !strings.Contains(tag, ` nonce="`+n+`"`) {
				t.Errorf("%s lacks the CSP's nonce %s", tag, n)
			}
		}
		if next := nonceOf(t, do(s, http.MethodGet, "/")); next == n {
			t.Errorf("two requests share the nonce %s", n)
		}
	})

	t.Run("should draw 16 bytes for each nonce, and never the same twice", func(t *testing.T) {
		s := server(t, options(t))
		seen := map[string]bool{}
		for range 1000 {
			n := nonceOf(t, do(s, http.MethodGet, "/x"))
			b, err := base64.RawURLEncoding.DecodeString(n)
			if err != nil || len(b) != 16 {
				t.Fatalf("the nonce %q is not 16 bytes in base64url: %v", n, err)
			}
			if seen[n] {
				t.Fatalf("the nonce %s came twice", n)
			}
			seen[n] = true
		}
	})

	t.Run("should add the nonce to script-src and script-src-elem, and leave the rest as the app wrote it", func(t *testing.T) {
		for csp, want := range map[string]string{
			policy: "default-src 'self'; script-src 'self' 'nonce-N'; style-src 'self'; object-src 'none'",
			"script-src-elem 'self' ;  default-src 'none';SCRIPT-SRC 'strict-dynamic'": "script-src-elem 'self' 'nonce-N' ;  default-src 'none';SCRIPT-SRC 'strict-dynamic' 'nonce-N'",
			"script-src; script-src 'unsafe-inline'":                                   "script-src 'nonce-N'; script-src 'unsafe-inline'",
		} {
			o := options(t)
			o.CSP = csp
			w := do(server(t, o), http.MethodGet, "/")
			n := cspNonce.FindStringSubmatch(w.Header().Get("Content-Security-Policy"))
			if got := w.Header().Get("Content-Security-Policy"); n == nil || got != strings.ReplaceAll(want, "N", n[1]) {
				t.Errorf("CSP %q is sent as %q", csp, got)
			}
		}
	})

	t.Run("should give an error page its own nonce", func(t *testing.T) {
		s := server(t, options(t))
		w := do(s, http.MethodGet, "/assets/gone-00000000.js")
		n := nonceOf(t, w)
		if w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), `<script nonce="`+n+`">`) {
			t.Errorf("the 404 page is %d %s, want the nonce %s", w.Code, w.Body, n)
		}
	})

	t.Run("should answer 500 to a page holding a script start tag without the nonce", func(t *testing.T) {
		for _, text := range []string{
			`{{.Tags}}<script>go()</script>`,
			`{{.Tags}}<SCRIPT	src="/x.js" nonce="{{.Nonce}}x"></SCRIPT>`,
			`{{.Tags}}<script data-nonce="{{.Nonce}}"></script>`,
			`{{.Tags}}<script data-note=' nonce="{{.Nonce}}"'>go()</script>`,
			`{{.Tags}}<script nonce="x" nonce="{{.Nonce}}"></script>`,
			`{{.Tags}}<script/>`,
		} {
			o := options(t)
			o.Shell = template.Must(template.New("shell").Parse(text))
			var reported error
			o.Report = func(_ *http.Request, err error) { reported = err }
			w := do(server(t, o), http.MethodGet, "/")
			if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "Broken 500") || reported == nil {
				t.Errorf("%s: answered %d %s, reported %v", text, w.Code, w.Body, reported)
			}
		}
	})

	t.Run("should answer 500 to a script start tag the app passes in without the nonce, inside an HTML comment or cut off", func(t *testing.T) {
		for _, c := range []struct{ shell, html string }{
			{`{{.Tags}}{{.Data}}`, `<!-- <script src="/old.js"> -->`},
			{`{{.Tags}}{{.Data}}`, `<script`},
			{`{{.Tags}}{{.Data}}{{.Nonce}}"`, `<script nonce="`},
			{`{{.Tags}}{{.Data}}{{.Nonce}}`, `<script nonce="`},
			{`{{.Tags}}{{.Data}}`, `<script nonce= `},
		} {
			html := c.html
			o := options(t)
			o.Shell = template.Must(template.New("shell").Parse(c.shell))
			o.Data = func(*http.Request) any { return template.HTML(html) }
			if w := do(server(t, o), http.MethodGet, "/"); w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "Broken 500") {
				t.Errorf("%s: answered %d %s", html, w.Code, w.Body)
			}
		}
	})

	t.Run("should pass a script whose nonce attribute holds the nonce, however HTML writes it, and elements that only start like one", func(t *testing.T) {
		funcs := template.FuncMap{
			"entity": func(n string) template.HTMLAttr {
				return template.HTMLAttr(fmt.Sprintf(`nonce="&#%d;%s"`, n[0], n[1:]))
			},
			// html/template refuses to parse these tags, so they are written as HTML.
			"tag": func(format, n string) template.HTML {
				return template.HTML(fmt.Sprintf(format, n))
			},
		}
		for _, text := range []string{
			`{{.Tags}}<ScRiPt class="x"
nonce="{{.Nonce}}"></ScRiPt><scripted></scripted><p>script</p><`,
			`{{.Tags}}<script nonce='{{.Nonce}}'></script>`,
			`{{.Tags}}<script nonce={{.Nonce}}></script>`,
			`{{.Tags}}<script NONCE="{{.Nonce}}"></script>`,
			`{{.Tags}}<script nonce="{{.Nonce}}" nonce="x"></script>`,
			`{{.Tags}}<script data-x="a>b" nonce="{{.Nonce}}"></script>`,
			`{{.Tags}}<script data-x="a"nonce="{{.Nonce}}"></script>`,
			`{{.Tags}}{{tag "<script = nonce=\"%s\"></script>" .Nonce}}`,
			`{{.Tags}}{{tag "<script/nonce=\"%s\"></script>" .Nonce}}`,
			`{{.Tags}}{{tag "<script nonce = \"%s\"></script>" .Nonce}}`,
			`{{.Tags}}{{tag "<script nonce=%s data-x=\"y\"></script>" .Nonce}}`,
			`{{.Tags}}<script {{entity .Nonce}}></script>`,
		} {
			o := options(t)
			o.Shell = template.Must(template.New("shell").Funcs(funcs).Parse(text))
			if w := do(server(t, o), http.MethodGet, "/"); w.Code != http.StatusOK {
				t.Errorf("%s: answered %d %s", text, w.Code, w.Body)
			}
		}
	})

	t.Run("should send the CSP as it is, and no nonce, when the app asks for none", func(t *testing.T) {
		o := options(t)
		o.Nonce = false
		o.Shell = template.Must(template.New("shell").Parse(`{{.Tags}}<script>go()</script>`))
		w := do(server(t, o), http.MethodGet, "/")
		if w.Code != http.StatusOK || w.Header().Get("Content-Security-Policy") != policy || strings.Contains(w.Body.String(), "nonce") {
			t.Errorf("answered %d, CSP %q: %s", w.Code, w.Header().Get("Content-Security-Policy"), w.Body)
		}
		o.CSP = ""
		if w := do(server(t, o), http.MethodGet, "/"); w.Code != http.StatusOK || w.Header().Values("Content-Security-Policy") != nil {
			t.Errorf("without a CSP, answered %d with %q", w.Code, w.Header().Values("Content-Security-Policy"))
		}
	})
}

func TestCaching(t *testing.T) {
	t.Run("should let the manifest's files be cached for a year and every other answer only revalidated", func(t *testing.T) {
		s := server(t, options(t))
		for target, want := range map[string]string{
			"/assets/main-A1b2C3d4.js":   "public, max-age=31536000, immutable",
			"/assets/main-B6c7D8e9.css":  "public, max-age=31536000, immutable",
			"/assets/logo-E5f6A7b8.svg":  "public, max-age=31536000, immutable",
			"/assets/later-F1a2B3c4.js":  "public, max-age=31536000, immutable",
			"/robots.txt":                "no-cache",
			"/.vite/manifest.json":       "no-cache",
			"/":                          "no-cache",
			"/some/page":                 "no-cache",
			"/assets/gone-00000000.js":   "no-cache",
			"/assets/shared-C9d0E1f2.js": "public, max-age=31536000, immutable",
		} {
			if got := do(s, http.MethodGet, target).Header().Get("Cache-Control"); got != want {
				t.Errorf("%s: Cache-Control %q, want %q", target, got, want)
			}
		}
	})

	t.Run("should cache a file the manifest names for a year only when Hashed says so, and ask of no other", func(t *testing.T) {
		m := mapDist(t)
		m[".vite/manifest.json"].Data = []byte(`{
			"src/app.css": {"file": "assets/app-settings.css", "src": "src/app.css", "isEntry": true},
			"src/page.ts": {"file": "assets/page.js", "src": "src/page.ts", "isEntry": true, "assets": ["assets/app-settings.css"]}
		}`)
		m["assets/app-settings.css"] = &fstest.MapFile{Data: []byte("x")}
		m["assets/page.js"] = &fstest.MapFile{Data: []byte("x")}
		for name, c := range map[string]struct {
			hashed func(string) bool
			want   string
		}{
			"nil":   {nil, "no-cache"},
			"false": {func(string) bool { return false }, "no-cache"},
			"true":  {func(string) bool { return true }, "public, max-age=31536000, immutable"},
		} {
			o := options(t)
			o.Dist, o.Entries, o.Hashed = m, []string{"src/app.css"}, c.hashed
			var asked []string
			if c.hashed != nil {
				o.Hashed = func(file string) bool {
					asked = append(asked, file)

					return c.hashed(file)
				}
			}
			s := server(t, o)
			if got := do(s, http.MethodGet, "/assets/app-settings.css").Header().Get("Cache-Control"); got != c.want {
				t.Errorf("Hashed %s: Cache-Control %q, want %q", name, got, c.want)
			}
			if got := do(s, http.MethodGet, "/robots.txt").Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("Hashed %s: an unnamed file's Cache-Control %q", name, got)
			}
			slices.Sort(asked)
			if c.hashed != nil && !slices.Equal(asked, []string{"assets/app-settings.css", "assets/page.js"}) {
				t.Errorf("Hashed %s was asked of %q, want each of the manifest's two files once", name, asked)
			}
		}
	})

	t.Run("should serve a file's bytes with its type", func(t *testing.T) {
		s := server(t, options(t))
		w := do(s, http.MethodGet, "/assets/main-A1b2C3d4.js")
		if w.Code != http.StatusOK || w.Body.String() != "import \"./shared-C9d0E1f2.js\";\n" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/javascript") {
			t.Errorf("answered %d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
		}
	})
}

func TestFallback(t *testing.T) {
	s := server(t, options(t))

	t.Run("should answer the shell to any GET outside the excluded prefixes", func(t *testing.T) {
		for _, target := range []string{"/", "/x/y", "/apix", "/authority", "/api.json", "/assets", "/assets/", "/.vite/", "/x/../apix"} {
			if w := do(s, http.MethodGet, target); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "the shell") {
				t.Errorf("%s: answered %d %s", target, w.Code, w.Body)
			}
		}
	})

	t.Run("should answer the app's JSON 404 under an excluded prefix, never the shell", func(t *testing.T) {
		for _, target := range []string{"/api", "/api/", "/api/x", "/auth/callback", "/x/../api/y", "//api/x", "api/x"} {
			for _, method := range []string{http.MethodGet, http.MethodPost} {
				w := doPath(s, method, target)
				if w.Code != http.StatusNotFound || w.Body.String() != `{"message":"Not Found"}` {
					t.Errorf("%s %s: answered %d %s", method, target, w.Code, w.Body)
				}
			}
		}
	})

	t.Run("should answer a HEAD as its GET, without the body", func(t *testing.T) {
		w := do(s, http.MethodHead, "/x")
		if w.Code != http.StatusOK || w.Body.Len() != 0 || w.Header().Get("Content-Length") == "" {
			t.Errorf("answered %d, Content-Length %q: %s", w.Code, w.Header().Get("Content-Length"), w.Body)
		}
	})

	t.Run("should answer 405 to another method, from a 405 page if Pages has one", func(t *testing.T) {
		w := do(s, http.MethodPost, "/x")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" || w.Body.String() != "Method Not Allowed\n" {
			t.Errorf("answered %d, Allow %q: %s", w.Code, w.Header().Get("Allow"), w.Body)
		}
		o := options(t)
		template.Must(o.Pages.New("405").Parse(`<h1>Not that way</h1>`))
		w = do(server(t, o), http.MethodDelete, "/x")
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET, HEAD" || w.Body.String() != "<h1>Not that way</h1>" {
			t.Errorf("answered %d, Allow %q: %s", w.Code, w.Header().Get("Allow"), w.Body)
		}
	})

	t.Run("should answer the 404 page, not the shell, for a missing file under the assets directory", func(t *testing.T) {
		o := options(t)
		o.Base = "/build/"
		s := server(t, o)
		for _, target := range []string{"/build/assets/gone-00000000.js", "/build/assets/x/y.css"} {
			if w := do(s, http.MethodGet, target); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Not here") {
				t.Errorf("%s: answered %d %s", target, w.Code, w.Body)
			}
		}
		if w := do(s, http.MethodGet, "/assets/gone-00000000.js"); w.Code != http.StatusOK {
			t.Errorf("a path outside Base answered %d, want the shell", w.Code)
		}
		if w := do(s, http.MethodGet, "/build/robots.txt"); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), "User-agent") {
			t.Errorf("a file at Base answered %d %s", w.Code, w.Body)
		}
	})

	t.Run("should answer the 404 page, not the shell, for a file the manifest names that is gone, wherever it lives", func(t *testing.T) {
		o := options(t)
		m := mapDist(t)
		m["top-C7vaTOO_.js"] = &fstest.MapFile{Data: []byte("x")}
		m[".vite/manifest.json"].Data = []byte(`{"src/main.ts": {"file": "top-C7vaTOO_.js", "isEntry": true}}`)
		o.Dist, o.Entries = m, []string{"src/main.ts"}
		s := server(t, o)
		delete(m, "top-C7vaTOO_.js")
		if w := do(s, http.MethodGet, "/top-C7vaTOO_.js"); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "Not here") {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
	})

	t.Run("should serve nothing from outside the build's root", func(t *testing.T) {
		dir := t.TempDir()
		dist := filepath.Join(dir, "dist")
		if err := os.CopyFS(dist, os.DirFS("testdata/dist")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("the secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(dir, "secret.txt"), filepath.Join(dist, "link.txt")); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dist)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Close()
		o := options(t)
		o.Dist = root.FS()
		s := server(t, o)
		for _, target := range []string{"/link.txt", "/../secret.txt", "../secret.txt", "/assets/../../secret.txt", filepath.Join(dir, "secret.txt"), "/" + filepath.Join(dir, "secret.txt")} {
			if w := doPath(s, http.MethodGet, target); strings.Contains(w.Body.String(), "the secret") {
				t.Errorf("%s served the file outside the root", target)
			}
		}
	})
}

type unseekable struct{ fs.FS }

type unseekableFile struct{ fs.File }

func (u unseekable) Open(name string) (fs.File, error) {
	f, err := u.FS.Open(name)

	return unseekableFile{f}, err
}

func TestFiles(t *testing.T) {
	t.Run("should answer 500, and report, a file that can't seek", func(t *testing.T) {
		o := options(t)
		o.Dist = unseekable{mapDist(t)}
		var reported error
		o.Report = func(_ *http.Request, err error) { reported = err }
		w := do(server(t, o), http.MethodGet, "/robots.txt")
		if w.Code != http.StatusInternalServerError || reported == nil {
			t.Errorf("answered %d %s, reported %v", w.Code, w.Body, reported)
		}
	})
}

func TestError(t *testing.T) {
	s := server(t, options(t))

	t.Run("should render 403, 404 and 500 from the app's templates", func(t *testing.T) {
		for status, want := range map[int]string{403: "<h1>Forbidden</h1>", 404: "<h1>Not here</h1>", 500: "<h1>Broken 500</h1>"} {
			w := httptest.NewRecorder()
			s.Error(w, httptest.NewRequest(http.MethodGet, "/x", nil), status)
			if w.Code != status || !strings.HasPrefix(w.Body.String(), want) || w.Header().Get("Content-Type") != "text/html; charset=utf-8" {
				t.Errorf("%d: answered %d %q %s", status, w.Code, w.Header().Get("Content-Type"), w.Body)
			}
		}
	})

	t.Run("should answer through APIError on an excluded path", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.Error(w, httptest.NewRequest(http.MethodGet, "/api/x", nil), http.StatusForbidden)
		if w.Code != http.StatusForbidden || w.Body.String() != `{"message":"Forbidden"}` {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
	})

	t.Run("should answer a status Pages has no template for with its text", func(t *testing.T) {
		w := httptest.NewRecorder()
		s.Error(w, httptest.NewRequest(http.MethodGet, "/x", nil), http.StatusTooManyRequests)
		if w.Code != http.StatusTooManyRequests || w.Body.String() != "Too Many Requests\n" || w.Header().Get("Cache-Control") != "no-cache" {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
	})

	t.Run("should fall back to the 500 page, then to its text, when a page can't render", func(t *testing.T) {
		o := options(t)
		o.Pages = template.Must(template.New("403").Parse(`{{index .Status 1}}`))
		template.Must(o.Pages.New("404").Parse(`<h1>Not here</h1>`))
		template.Must(o.Pages.New("500").Parse(`<h1>Broken</h1>`))
		var reported []error
		o.Report = func(_ *http.Request, err error) { reported = append(reported, err) }
		s := server(t, o)
		w := httptest.NewRecorder()
		s.Error(w, httptest.NewRequest(http.MethodGet, "/x", nil), http.StatusForbidden)
		if w.Code != http.StatusInternalServerError || w.Body.String() != "<h1>Broken</h1>" || len(reported) != 1 {
			t.Errorf("answered %d %s, reported %v", w.Code, w.Body, reported)
		}
		o.Pages = template.Must(template.New("403").Parse(`{{index .Status 1}}`))
		template.Must(o.Pages.New("404").Parse(`<h1>Not here</h1>`))
		template.Must(o.Pages.New("500").Parse(`{{index .Status 1}}`))
		s = server(t, o)
		w = httptest.NewRecorder()
		s.Error(w, httptest.NewRequest(http.MethodGet, "/x", nil), http.StatusForbidden)
		if w.Code != http.StatusInternalServerError || w.Body.String() != "Internal Server Error\n" {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
	})
}

func TestRecover(t *testing.T) {
	outer := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Frame-Options", "DENY")
			next.ServeHTTP(w, r)
		})
	}

	t.Run("should answer a panic with the 500 page and give the panic to Report, never to the client", func(t *testing.T) {
		o := options(t)
		var reported error
		o.Report = func(_ *http.Request, err error) { reported = err }
		s := server(t, o)
		h := outer(s.Recover(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("X-Debug", "the panic text")
			w.Header().Set("Content-Type", "application/the-panic-text")
			panic("the panic text")
		})))
		w := do(h, http.MethodGet, "/x")
		if w.Code != http.StatusInternalServerError || w.Body.String() != "<h1>Broken 500</h1>" {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
		for name, values := range w.Header() {
			if strings.Contains(strings.Join(values, " "), "panic") {
				t.Errorf("the header %s carries the panic: %q", name, values)
			}
		}
		if w.Header().Get("X-Frame-Options") != "DENY" {
			t.Errorf("the header set before Recover is gone: %v", w.Header())
		}
		if reported == nil || !strings.Contains(reported.Error(), "the panic text") {
			t.Errorf("Report got %v", reported)
		}
	})

	t.Run("should keep a panicked error for Report to match", func(t *testing.T) {
		o := options(t)
		cause := errors.New("cause")
		var reported error
		o.Report = func(_ *http.Request, err error) { reported = err }
		h := server(t, o).Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(cause) }))
		do(h, http.MethodGet, "/x")
		if !errors.Is(reported, cause) {
			t.Errorf("Report got %v", reported)
		}
	})

	t.Run("should answer a panic on an excluded path through APIError", func(t *testing.T) {
		h := server(t, options(t)).Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") }))
		if w := do(h, http.MethodGet, "/api/x"); w.Code != http.StatusInternalServerError || w.Body.String() != `{"message":"Internal Server Error"}` {
			t.Errorf("answered %d %s", w.Code, w.Body)
		}
	})

	t.Run("should panic on with http.ErrAbortHandler, and report nothing", func(t *testing.T) {
		o := options(t)
		reported := false
		o.Report = func(*http.Request, error) { reported = true }
		h := server(t, o).Recover(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
		w := httptest.NewRecorder()
		func() {
			defer func() {
				if v := recover(); v != http.ErrAbortHandler {
					t.Errorf("recovered %v", v)
				}
			}()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
		}()
		if reported || w.Body.Len() != 0 {
			t.Errorf("reported %v, answered %s", reported, w.Body)
		}
	})

	t.Run("should abort the connection when the answer has started", func(t *testing.T) {
		for name, start := range map[string]func(http.ResponseWriter){
			"header":  func(w http.ResponseWriter) { w.WriteHeader(http.StatusOK) },
			"body":    func(w http.ResponseWriter) { _, _ = io.WriteString(w, "half") },
			"flusher": func(w http.ResponseWriter) { w.(http.Flusher).Flush() },
			"flush": func(w http.ResponseWriter) {
				if err := http.NewResponseController(w).Flush(); err != nil {
					panic(err)
				}
			},
		} {
			o := options(t)
			reported := make(chan error, 1)
			o.Report = func(_ *http.Request, err error) { reported <- err }
			srv := httptest.NewServer(server(t, o).Recover(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				start(w)
				panic("late")
			})))
			res, err := srv.Client().Get(srv.URL)
			if err == nil {
				body, readErr := io.ReadAll(res.Body)
				_ = res.Body.Close()
				if readErr == nil {
					t.Errorf("%s: the answer %d %q reads as whole", name, res.StatusCode, body)
				}
				if strings.Contains(string(body), "Broken") {
					t.Errorf("%s: the 500 page followed the started answer", name)
				}
			}
			select {
			case <-reported:
			case <-time.After(10 * time.Second):
				t.Errorf("%s: the panic was not reported", name)
			}
			srv.Close()
		}
	})

	t.Run("should still answer the 500 page after an informational answer", func(t *testing.T) {
		srv := httptest.NewServer(server(t, options(t)).Recover(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Link", "</assets/main-B6c7D8e9.css>; rel=preload; as=style")
			w.WriteHeader(http.StatusEarlyHints)
			panic("x")
		})))
		defer srv.Close()
		res, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusInternalServerError || string(body) != "<h1>Broken 500</h1>" {
			t.Errorf("answered %d %s", res.StatusCode, body)
		}
	})

	t.Run("should let a handler hijack the connection, and write nothing on it after a panic", func(t *testing.T) {
		done := make(chan struct{})
		h := server(t, options(t)).Recover(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			conn, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				panic(err)
			}
			_, _ = buf.WriteString("HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
			_ = buf.Flush()
			defer conn.Close()
			panic("after the hijack")
		}))
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer close(done)
			h.ServeHTTP(w, r)
		}))
		var logged syncBuffer
		srv.Config.ErrorLog = log.New(&logged, "", 0)
		srv.Start()
		res, err := srv.Client().Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		<-done
		srv.Close()
		if res.StatusCode != http.StatusNoContent || logged.String() != "" {
			t.Errorf("answered %d, and the server logged %q", res.StatusCode, logged.String())
		}
	})
}

type syncBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.buf.String()
}

func TestConcurrent(t *testing.T) {
	t.Run("should give concurrent requests their own nonces", func(t *testing.T) {
		s := server(t, options(t))
		var mu sync.Mutex
		seen := map[string]bool{}
		var wg sync.WaitGroup
		for range 32 {
			wg.Go(func() {
				for _, target := range []string{"/", "/assets/main-A1b2C3d4.js", "/api/x", "/assets/gone.js"} {
					w := do(s, http.MethodGet, target)
					if target != "/" {
						continue
					}
					n := cspNonce.FindStringSubmatch(w.Header().Get("Content-Security-Policy"))[1]
					mu.Lock()
					if seen[n] {
						t.Errorf("the nonce %s came twice", n)
					}
					seen[n] = true
					mu.Unlock()
				}
			})
		}
		wg.Wait()
	})
}
