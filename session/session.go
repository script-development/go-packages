// Package session keeps an app's sessions as rows of the sessions table Laravel's migration makes,
// sealed with AES-256-GCM, under the cookie name the app gives it.
package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/script-development/go-packages/internal/flushing"
	"github.com/script-development/go-packages/sqldialect"
)

const maxUserAgent = 500

type Options struct {
	DB  *sql.DB
	Key []byte
	// Label names the keys derived from Key and the data each payload is sealed to. A session
	// opens only under the label it was sealed with, so an app keeps its label for good.
	Label string
	// CookieName should clash with no other app's session cookie on the same domain.
	CookieName string
	Domain     string
	Lifetime   time.Duration
	ClientIP   func(*http.Request) string
	Secure     func(*http.Request) bool
	Now        func() time.Time
	// Fail, if set, answers a request whose session couldn't be loaded or saved, in place of a
	// text/plain 500, and is given the error. Its w carries the headers set before it was called,
	// with every Set-Cookie and Content-Length removed when the save failed.
	Fail func(w http.ResponseWriter, r *http.Request, err error)
	// Dialect is the database's. Unset, it is Postgres.
	Dialect sqldialect.Dialect
	// SameSiteLowerCase writes the SameSite attribute of the session cookie, and of the XSRF-TOKEN
	// cookie SetXSRFToken writes, as Laravel does: samesite=lax. Unset, it is SameSite=Lax.
	SameSiteLowerCase bool
}

// Manager is safe for concurrent use: nothing in it changes after New.
type Manager struct {
	db         *sql.DB
	sealer     sealer
	cookieName string
	domain     string
	lifetime   time.Duration
	clientIP   func(*http.Request) string
	secure     func(*http.Request) bool
	now        func() time.Time
	fail       func(w http.ResponseWriter, r *http.Request, err error)
	sql        statements
	lowerCase  bool
}

func New(opts Options) (*Manager, error) {
	if opts.Label == "" || opts.CookieName == "" {
		return nil, errors.New("session: the options need a label and a cookie name")
	}
	s, err := newSealer(opts.Key, opts.Label)
	if err != nil {
		return nil, err
	}
	if opts.DB == nil || opts.Lifetime <= 0 || opts.ClientIP == nil || opts.Secure == nil {
		return nil, errors.New("session: the options need a database, a lifetime, ClientIP and Secure")
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	dialect := opts.Dialect
	if dialect == "" {
		dialect = sqldialect.Postgres
	}
	if dialect != sqldialect.Postgres && dialect != sqldialect.MySQL {
		return nil, fmt.Errorf("session: the dialect %q is unknown", opts.Dialect)
	}

	return &Manager{db: opts.DB, sealer: s, cookieName: opts.CookieName, domain: opts.Domain, lifetime: opts.Lifetime, clientIP: opts.ClientIP, secure: opts.Secure, now: now, fail: opts.Fail, sql: statementsIn(dialect), lowerCase: opts.SameSiteLowerCase}, nil
}

// cut is the oldest last_activity a live session may have. The read and the prune share it, so a
// session read as live is never pruned.
func (m *Manager) cut() int64 {
	return m.now().Add(-m.lifetime).Unix()
}

// Session is one request's session, and what an app's handlers sign in and out through.
type Session struct {
	m      *Manager
	cookie string
	id     string
	data   payload
	// loaded says this request read the session's row, so saving it only updates that row: a row
	// another request deleted meanwhile, at a logout or a revocation, stays deleted.
	loaded bool
	failed error
}

func (s *Session) UserID() (int64, bool) {
	if s.data.UserID == nil {
		return 0, false
	}

	return *s.data.UserID, true
}

func (s *Session) CSRFToken() string {
	return s.data.CSRF
}

func (s *Session) XSRFCookie() string {
	return s.m.sealer.xsrf(s.data.CSRF)
}

func (s *Session) OAuthState() string {
	return s.data.OAuthState
}

func (s *Session) SetOAuthState(state string) {
	s.data.OAuthState = state
}

func (s *Session) ForgetOAuthState() {
	s.data.OAuthState = ""
}

func (s *Session) AccessToken() string {
	return s.data.AccessToken
}

func (s *Session) SetTokens(access, refresh string) {
	s.data.AccessToken, s.data.RefreshToken = access, refresh
}

// SignIn is Laravel's login and regenerate: the old row goes, and the session continues under a new
// id and a new CSRF token, so an id fixed before sign-in is worth nothing after it.
func (s *Session) SignIn(ctx context.Context, userID int64) error {
	if err := s.m.delete(ctx, s.id); err != nil {
		return err
	}
	s.cookie, s.id = s.m.fresh()
	s.loaded = false
	s.data.CSRF = newCSRF()
	s.data.UserID = &userID

	return nil
}

// end is Laravel's invalidate and regenerateToken: this session's row goes, and the next one starts
// empty. Other sessions of the same user are untouched.
func (s *Session) end(ctx context.Context) error {
	if err := s.m.delete(ctx, s.id); err != nil {
		return err
	}
	s.cookie, s.id = s.m.fresh()
	s.loaded = false
	s.data = payload{CSRF: newCSRF()}

	return nil
}

func (m *Manager) fresh() (cookie, id string) {
	cookie = newCookie()

	return cookie, rowID(cookie)
}

type contextKey struct{}

type guest struct{}

func (guest) UserID() (int64, bool) { return 0, false }
func (guest) CSRFToken() string     { return "" }
func (guest) XSRFCookie() string    { return "" }

// From is the request's session, or nil when no Around wraps the request.
func From(r *http.Request) *Session {
	s, _ := r.Context().Value(contextKey{}).(*Session)

	return s
}

// Visitor is what a web layer asks of a request's session.
type Visitor interface {
	UserID() (int64, bool)
	CSRFToken() string
	XSRFCookie() string
}

func (m *Manager) Visitor(r *http.Request) Visitor {
	if s := From(r); s != nil {
		return s
	}

	return guest{}
}

// End ends the request's session and starts a new one, as a logout or a revocation does. A failure
// to delete the row turns the answer into a 500 when it is saved.
func (m *Manager) End(_ http.ResponseWriter, r *http.Request) {
	if s := From(r); s != nil && s.failed == nil {
		s.failed = s.end(r.Context())
	}
}

func (m *Manager) Around(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, err := m.load(r)
		if err != nil {
			m.failure(w, r, err)

			return
		}
		sw := &saving{ResponseWriter: w, r: r, s: s}
		next.ServeHTTP(sw, r.WithContext(context.WithValue(r.Context(), contextKey{}, s)))
		sw.commit(http.StatusOK)
	})
}

// load finds the session the cookie names. A missing, malformed, unknown, expired or unreadable one
// starts a new session under a new id: a client never picks its own.
func (m *Manager) load(r *http.Request) (*Session, error) {
	if c, err := r.Cookie(m.cookieName); err == nil && validCookie(c.Value) {
		id := rowID(c.Value)
		stored, found, err := m.read(r.Context(), id)
		if err != nil {
			return nil, err
		}
		if found {
			if p, err := m.sealer.open(id, stored); err == nil {
				return &Session{m: m, cookie: c.Value, id: id, data: p, loaded: true}, nil
			}
		}
	}
	cookie, id := m.fresh()

	return &Session{m: m, cookie: cookie, id: id, data: payload{CSRF: newCSRF()}}, nil
}

// saving holds the answer back until the session is saved: Set-Cookie must go out with the
// headers, and a session that couldn't be saved turns the answer into a 500.
type saving struct {
	http.ResponseWriter
	r         *http.Request
	s         *Session
	committed bool
}

func (w *saving) commit(status int) {
	if w.committed {
		return
	}
	w.committed = true
	if w.s.failed == nil {
		w.s.failed = w.s.m.save(w.r, w.s)
	}
	if w.s.failed != nil {
		w.ResponseWriter.Header().Del("Set-Cookie")
		w.ResponseWriter.Header().Del("Content-Length")
		w.s.m.failure(w.ResponseWriter, w.r, w.s.failed)

		return
	}
	w.s.m.setCookie(w.ResponseWriter, w.s.m.cookieFor(w.r, w.s.cookie))
	w.ResponseWriter.WriteHeader(status)
}

func (m *Manager) failure(w http.ResponseWriter, r *http.Request, err error) {
	if m.fail != nil {
		m.fail(w, r, err)

		return
	}
	http.Error(w, "Server Error", http.StatusInternalServerError)
}

func (w *saving) WriteHeader(status int) {
	w.commit(status)
}

func (w *saving) Write(b []byte) (int, error) {
	w.commit(http.StatusOK)
	if w.s.failed != nil {
		return len(b), nil
	}

	return w.ResponseWriter.Write(b)
}

func (w *saving) Flush() {
	_ = w.FlushError()
}

// FlushError saves the session first, and only when the writers beneath can flush: a refused flush
// leaves the status and the session to the handler. saving has no Unwrap: a ResponseController
// would reach the server's writer through it, flush before the save, and Hijack past it.
func (w *saving) FlushError() error {
	if !w.CanFlush() {
		return http.ErrNotSupported
	}
	w.commit(http.StatusOK)
	if w.s.failed != nil {
		return w.s.failed
	}

	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *saving) CanFlush() bool {
	return flushing.Supported(w.ResponseWriter)
}

func (w *saving) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(deadline)
}

func (w *saving) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(w.ResponseWriter).SetReadDeadline(deadline)
}

func (m *Manager) CookieName() string {
	return m.cookieName
}

// XSRFToken is the XSRF-TOKEN cookie Laravel sets beside the session's: the request's XSRFCookie,
// under the session cookie's attributes but readable by scripts. It is nil when no Around wraps the
// request.
func (m *Manager) XSRFToken(r *http.Request) *http.Cookie {
	s := From(r)
	if s == nil {
		return nil
	}
	c := m.cookieFor(r, s.XSRFCookie())
	c.Name, c.HttpOnly = "XSRF-TOKEN", false

	return c
}

// SetXSRFToken sets the XSRFToken cookie on w, and nothing when no Around wraps the request.
func (m *Manager) SetXSRFToken(w http.ResponseWriter, r *http.Request) {
	m.setCookie(w, m.XSRFToken(r))
}

// setCookie is http.SetCookie. Go writes no ';' inside a cookie's name, value, path or domain, so
// "; SameSite=Lax" can only be the attribute.
func (m *Manager) setCookie(w http.ResponseWriter, c *http.Cookie) {
	v := c.String()
	if v == "" {
		return
	}
	if m.lowerCase {
		v = strings.Replace(v, "; SameSite=Lax", "; samesite=lax", 1)
	}
	w.Header().Add("Set-Cookie", v)
}

func (m *Manager) cookieFor(r *http.Request, value string) *http.Cookie {
	return &http.Cookie{
		Name:     m.cookieName,
		Value:    value,
		Path:     "/",
		Domain:   m.domain,
		MaxAge:   int(m.lifetime.Seconds()),
		Expires:  m.now().Add(m.lifetime),
		Secure:   m.secure(r),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

// userAgent is Laravel's: the first 500 characters, as valid UTF-8, here without the NUL bytes
// Postgres refuses in text.
func userAgent(r *http.Request) string {
	ua := strings.ReplaceAll(strings.ToValidUTF8(r.UserAgent(), ""), "\x00", "")
	if utf8.RuneCountInString(ua) > maxUserAgent {
		ua = string([]rune(ua)[:maxUserAgent])
	}

	return ua
}
