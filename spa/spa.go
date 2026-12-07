// Package spa serves a Vite build as Laravel serves one: the build's files, an app shell rendered
// from Vite's manifest for every other GET, and the app's own error pages.
//
// A Server is the router's fallback, and Recover wraps the router. A path under one of the excluded
// prefixes never gets the shell: its errors are the app's own JSON.
package spa

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"html/template"
	"io"
	"io/fs"
	"maps"
	"net"
	"net/http"
	"path"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/script-development/go-packages/internal/flushing"
)

type Options struct {
	// Dist is Vite's outDir. Give a directory as os.OpenRoot(dir).FS(): os.DirFS follows a
	// symlink out of the directory.
	Dist fs.FS
	// Manifest is the manifest's path in Dist, ".vite/manifest.json" when empty.
	Manifest string
	// Entries are the manifest's keys of the entries the shell loads, such as "src/main.ts".
	Entries []string
	// Base is the URL path Dist is served at, "/" when empty. It starts and ends with a slash.
	Base string
	// AssetsDir is Vite's build.assetsDir, "assets" when empty.
	AssetsDir string
	// Exclude holds the path prefixes the shell is never served under, such as "api" and "auth".
	// Each matches whole path segments.
	Exclude []string
	// Shell is executed with a ShellData.
	Shell *template.Template
	// Pages holds a template for each error page, named by its status: "403", "404" and "500" at
	// least. Each is executed with a PageData.
	Pages *template.Template
	// Data, if set, gives the shell's Data for a request.
	Data func(*http.Request) any
	// CSP is the Content-Security-Policy of the shell and the error pages.
	CSP string
	// Nonce adds a fresh nonce to CSP's script-src, and to its script-src-elem if it has one, for
	// each page. Every <script> start tag in a page must then carry nonce="{{.Nonce}}", or the page
	// is answered 500 instead.
	Nonce bool
	// APIError answers an error on an excluded path. It is required when Exclude is set.
	APIError func(w http.ResponseWriter, r *http.Request, status int)
	// Report, if set, is given each recovered panic and each page that couldn't be rendered.
	Report func(r *http.Request, err error)
	// Hashed reports whether a file the manifest names carries a hash of its content in its name,
	// so it can be cached for a year as immutable. Only the build's configuration knows: when
	// Hashed is nil, no file is.
	Hashed func(file string) bool
}

type ShellData struct {
	Tags  template.HTML
	Nonce string
	Data  any
}

type PageData struct {
	Status int
	Nonce  string
}

// Server is safe for concurrent use: nothing in it changes after New.
type Server struct {
	dist      fs.FS
	base      string
	assetsDir string
	exclude   []string
	tags      []tag
	named     map[string]bool
	hashed    map[string]bool
	shell     *template.Template
	pages     *template.Template
	data      func(*http.Request) any
	csp       []string
	nonce     bool
	apiError  func(http.ResponseWriter, *http.Request, int)
	report    func(*http.Request, error)
}

type chunk struct {
	File    string   `json:"file"`
	IsEntry bool     `json:"isEntry"`
	Imports []string `json:"imports"`
	CSS     []string `json:"css"`
	Assets  []string `json:"assets"`
}

type tagKind int

const (
	stylesheet tagKind = iota
	modulePreload
	moduleScript
)

type tag struct {
	Kind tagKind
	URL  string
}

var tagsTemplate = template.Must(template.New("tags").Parse(
	`{{range .Tags}}{{if eq .Kind 0}}<link rel="stylesheet" href="{{.URL}}"{{with $.Nonce}} nonce="{{.}}"{{end}}>` +
		`{{else if eq .Kind 1}}<link rel="modulepreload" href="{{.URL}}"{{with $.Nonce}} nonce="{{.}}"{{end}}>` +
		`{{else}}<script type="module" src="{{.URL}}"{{with $.Nonce}} nonce="{{.}}"{{end}}></script>{{end}}
{{end}}`))

func New(o Options) (*Server, error) {
	if o.Dist == nil || o.Shell == nil || o.Pages == nil || len(o.Entries) == 0 {
		return nil, errors.New("spa: the options need Dist, Shell, Pages and Entries")
	}
	for _, status := range []string{"403", "404", "500"} {
		if o.Pages.Lookup(status) == nil {
			return nil, fmt.Errorf("spa: Pages has no template named %q", status)
		}
	}
	s := &Server{dist: o.Dist, base: o.Base, assetsDir: o.AssetsDir, shell: o.Shell, pages: o.Pages, data: o.Data, nonce: o.Nonce, apiError: o.APIError, report: o.Report}
	if s.base == "" {
		s.base = "/"
	}
	if !strings.HasPrefix(s.base, "/") || !strings.HasSuffix(s.base, "/") || path.Clean(s.base+"x") != s.base+"x" {
		return nil, fmt.Errorf("spa: Base %q is not a clean path that starts and ends with a slash", o.Base)
	}
	if s.assetsDir == "" {
		s.assetsDir = "assets"
	}
	if !fs.ValidPath(s.assetsDir) || s.assetsDir == "." {
		return nil, fmt.Errorf("spa: AssetsDir %q is not a directory in Dist", o.AssetsDir)
	}
	for _, p := range o.Exclude {
		p = strings.Trim(p, "/")
		if p == "." || !fs.ValidPath(p) {
			return nil, fmt.Errorf("spa: the excluded prefix %q is not a path", p)
		}
		s.exclude = append(s.exclude, "/"+p)
	}
	if len(s.exclude) > 0 && s.apiError == nil {
		return nil, errors.New("spa: the options need APIError when Exclude is set")
	}
	csp, err := splitCSP(o.CSP, o.Nonce)
	if err != nil {
		return nil, err
	}
	s.csp = csp
	if err := s.readManifest(o.Manifest, o.Entries, o.Hashed); err != nil {
		return nil, err
	}

	return s, nil
}

// splitCSP cuts the policy where a nonce goes, at the end of its script-src and script-src-elem,
// so every other byte of it is sent as the app wrote it.
func splitCSP(policy string, nonce bool) ([]string, error) {
	if !nonce {
		return []string{policy}, nil
	}
	var cuts []int
	seen := map[string]bool{}
	offset := 0
	for directive := range strings.SplitSeq(policy, ";") {
		trimmed := strings.TrimRight(directive, " \t\n\f\r")
		fields := strings.Fields(trimmed)
		if len(fields) > 0 {
			name := strings.ToLower(fields[0])
			// A directive named twice counts only the first time, as browsers read it.
			if (name == "script-src" || name == "script-src-elem") && !seen[name] {
				cuts = append(cuts, offset+len(trimmed))
			}
			seen[name] = true
		}
		offset += len(directive) + 1
	}
	if !seen["script-src"] {
		return nil, errors.New("spa: Nonce needs a CSP with a script-src directive")
	}
	parts := make([]string, 0, len(cuts)+1)
	last := 0
	for _, cut := range cuts {
		parts = append(parts, policy[last:cut])
		last = cut
	}

	return append(parts, policy[last:]), nil
}

func (s *Server) readManifest(name string, entries []string, hashed func(string) bool) error {
	if name == "" {
		name = ".vite/manifest.json"
	}
	raw, err := fs.ReadFile(s.dist, name)
	if err != nil {
		return fmt.Errorf("spa: reading the manifest: %w", err)
	}
	var manifest map[string]chunk
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return fmt.Errorf("spa: reading the manifest %s: %w", name, err)
	}
	s.named, s.hashed = map[string]bool{}, map[string]bool{}
	for key, c := range manifest {
		for _, imported := range c.Imports {
			if _, ok := manifest[imported]; !ok {
				return fmt.Errorf("spa: the manifest's %q imports %q, which it doesn't hold", key, imported)
			}
		}
		for _, file := range append(append([]string{c.File}, c.CSS...), c.Assets...) {
			info, err := fs.Stat(s.dist, file)
			if err != nil {
				return fmt.Errorf("spa: the manifest names %q: %w", file, err)
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("spa: the manifest names %q, which is not a file", file)
			}
			if !s.named[file] {
				s.named[file] = true
				s.hashed[file] = hashed != nil && hashed(file)
			}
		}
	}
	// The tags follow Vite's backend integration guide: each entry's stylesheets and those of the
	// chunks it imports, the entry itself, then a modulepreload for each chunk it imports.
	seenChunks := map[string]bool{}
	add := func(t tag) { s.tags = append(s.tags, t) }
	for _, entry := range entries {
		c := manifest[entry]
		if !c.IsEntry {
			return fmt.Errorf("spa: the manifest has no entry %q", entry)
		}
		imported := importedChunks(manifest, entry, seenChunks)
		for _, css := range c.CSS {
			add(tag{stylesheet, s.base + css})
		}
		for _, i := range imported {
			for _, css := range i.CSS {
				add(tag{stylesheet, s.base + css})
			}
		}
		if strings.HasSuffix(c.File, ".css") {
			add(tag{stylesheet, s.base + c.File})
		} else {
			add(tag{moduleScript, s.base + c.File})
		}
		for _, i := range imported {
			add(tag{modulePreload, s.base + i.File})
		}
	}

	return nil
}

func importedChunks(manifest map[string]chunk, key string, seen map[string]bool) []chunk {
	var chunks []chunk
	for _, imported := range manifest[key].Imports {
		if seen[imported] {
			continue
		}
		seen[imported] = true
		chunks = append(chunks, importedChunks(manifest, imported, seen)...)
		chunks = append(chunks, manifest[imported])
	}

	return chunks
}

func (s *Server) excluded(r *http.Request) bool {
	p := path.Clean("/" + r.URL.Path)
	for _, prefix := range s.exclude {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}

	return false
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.excluded(r) {
		s.apiError(w, r, http.StatusNotFound)

		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		s.Error(w, r, http.StatusMethodNotAllowed)

		return
	}
	if name, ok := strings.CutPrefix(path.Clean("/"+r.URL.Path), s.base); ok {
		if s.serveFile(w, r, name) {
			return
		}
		// A module script or stylesheet that is gone, as an old hash is after a deploy, must not
		// receive the shell's HTML.
		if s.named[name] || strings.HasPrefix(name, s.assetsDir+"/") {
			s.Error(w, r, http.StatusNotFound)

			return
		}
	}
	s.serveShell(w, r)
}

func (s *Server) serveFile(w http.ResponseWriter, r *http.Request, name string) bool {
	f, err := s.dist.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	content, ok := f.(io.ReadSeeker)
	if !ok {
		s.fail(r, fmt.Errorf("spa: %s can't seek, so it can't be served", name))
		s.Error(w, r, http.StatusInternalServerError)

		return true
	}
	if s.hashed[name] {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	http.ServeContent(w, r, name, info.ModTime(), content)

	return true
}

func (s *Server) serveShell(w http.ResponseWriter, r *http.Request) {
	nonce := s.newNonce()
	var tags bytes.Buffer
	if err := tagsTemplate.Execute(&tags, struct {
		Tags  []tag
		Nonce string
	}{s.tags, nonce}); err != nil {
		s.fail(r, fmt.Errorf("spa: rendering the tags: %w", err))
		s.Error(w, r, http.StatusInternalServerError)

		return
	}
	data := ShellData{Tags: template.HTML(tags.String()), Nonce: nonce}
	if s.data != nil {
		data.Data = s.data(r)
	}
	if err := s.render(w, r, s.shell, data, http.StatusOK, nonce); err != nil {
		s.fail(r, fmt.Errorf("spa: rendering the shell: %w", err))
		s.Error(w, r, http.StatusInternalServerError)
	}
}

// Error answers status: through APIError on an excluded path, and elsewhere with the page Pages
// names by the status, or with its status text when Pages has none.
func (s *Server) Error(w http.ResponseWriter, r *http.Request, status int) {
	if s.excluded(r) {
		s.apiError(w, r, status)

		return
	}
	page := s.pages.Lookup(strconv.Itoa(status))
	if page != nil {
		nonce := s.newNonce()
		err := s.render(w, r, page, PageData{Status: status, Nonce: nonce}, status, nonce)
		if err == nil {
			return
		}
		s.fail(r, fmt.Errorf("spa: rendering the %d page: %w", status, err))
		if status != http.StatusInternalServerError {
			s.Error(w, r, http.StatusInternalServerError)

			return
		}
		status = http.StatusInternalServerError
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.Error(w, http.StatusText(status), status)
}

// render writes nothing until the page is whole and every script in it carries the nonce.
func (s *Server) render(w http.ResponseWriter, r *http.Request, t *template.Template, data any, status int, nonce string) error {
	var page bytes.Buffer
	if err := t.Execute(&page, data); err != nil {
		return err
	}
	if s.nonce && !noncedScripts(page.Bytes(), nonce) {
		return errors.New(`a <script> start tag lacks nonce="{{.Nonce}}"`)
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Length", strconv.Itoa(page.Len()))
	if policy := strings.Join(s.csp, " 'nonce-"+nonce+"'"); policy != "" {
		h.Set("Content-Security-Policy", policy)
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(page.Bytes())
	}

	return nil
}

// noncedScripts reports whether every <script start tag in page has a nonce attribute equal to
// nonce. It reads no HTML comments or script text, so a <script there must carry it too.
func noncedScripts(page []byte, nonce string) bool {
	for i := 0; ; {
		open := bytes.IndexByte(page[i:], '<')
		if open < 0 {
			return true
		}
		i += open + 1
		if len(page)-i < len("script") || !bytes.EqualFold(page[i:i+len("script")], []byte("script")) {
			continue
		}
		i += len("script")
		if i == len(page) {
			return false
		}
		if c := page[i]; c != '>' && c != '/' && !space(c) {
			continue
		}
		value, found, end := tagNonce(page, i)
		if !found || value != nonce {
			return false
		}
		i = end
	}
}

func space(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\f' || c == '\r'
}

// tagNonce reads the attributes of the start tag whose name ends at page[i] as HTML's tokenizer
// does, and returns the value of its first nonce attribute, as a browser keeps only the first of
// a name, and where the tag ends. A tag the page cuts off has no nonce.
func tagNonce(page []byte, i int) (nonce string, found bool, end int) {
	for {
		for i < len(page) && (space(page[i]) || page[i] == '/') {
			i++
		}
		if i == len(page) {
			return "", false, i
		}
		if page[i] == '>' {
			return nonce, found, i + 1
		}
		// The name's first character may be '=', which only ends a name after it.
		start := i
		i++
		for i < len(page) && !space(page[i]) && page[i] != '/' && page[i] != '>' && page[i] != '=' {
			i++
		}
		name := page[start:i]
		for i < len(page) && space(page[i]) {
			i++
		}
		var value []byte
		if i < len(page) && page[i] == '=' {
			i++
			for i < len(page) && space(page[i]) {
				i++
			}
			if i == len(page) {
				return "", false, i
			}
			if q := page[i]; q == '"' || q == '\'' {
				closing := bytes.IndexByte(page[i+1:], q)
				if closing < 0 {
					return "", false, len(page)
				}
				value = page[i+1 : i+1+closing]
				i += closing + 2
			} else {
				start := i
				for i < len(page) && !space(page[i]) && page[i] != '>' {
					i++
				}
				value = page[start:i]
			}
		}
		if !found && bytes.EqualFold(name, []byte("nonce")) {
			nonce, found = html.UnescapeString(string(value)), true
		}
	}
}

func (s *Server) newNonce() string {
	if !s.nonce {
		return ""
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) fail(r *http.Request, err error) {
	if s.report != nil {
		s.report(r, err)
	}
}

// Recover answers a panic in next with the 500 page, and gives the panic to Report, never to the
// client. Once next has started its answer, the 500 can't follow, so the connection is aborted
// instead and the client never sees an answer that looks whole.
func (s *Server) Recover(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		before := w.Header().Clone()
		rw := &recording{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				panic(v)
			}
			err, ok := v.(error)
			if !ok {
				err = fmt.Errorf("%v", v)
			}
			s.fail(r, fmt.Errorf("spa: panic: %w\n%s", err, debug.Stack()))
			if rw.started {
				panic(http.ErrAbortHandler)
			}
			h := w.Header()
			clear(h)
			maps.Copy(h, before)
			s.Error(w, r, http.StatusInternalServerError)
		}()
		next.ServeHTTP(rw, r)
	})
}

type recording struct {
	http.ResponseWriter
	started bool
}

func (w *recording) WriteHeader(status int) {
	if status < 100 || status > 199 || status == http.StatusSwitchingProtocols {
		w.started = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *recording) Write(b []byte) (int, error) {
	w.started = true

	return w.ResponseWriter.Write(b)
}

func (w *recording) Flush() {
	_ = w.FlushError()
}

func (w *recording) FlushError() error {
	w.started = true

	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *recording) CanFlush() bool {
	return flushing.Supported(w.ResponseWriter)
}

func (w *recording) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	w.started = true

	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *recording) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}
