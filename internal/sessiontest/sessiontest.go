// Package sessiontest is session's tests against a database, run by each database's own tests.
package sessiontest

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/cryptotest"
	"testing/fstest"
	"time"

	"github.com/script-development/go-packages/compress"
	"github.com/script-development/go-packages/session"
	"github.com/script-development/go-packages/spa"
	"github.com/script-development/go-packages/sqldialect"
)

const (
	testLabel      = "example"
	testCookieName = "example-session"
)

const lifetime = 120 * time.Minute

type clock struct{ unix atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(c.unix.Load(), 0) }
func (c *clock) set(t time.Time)     { c.unix.Store(t.Unix()) }
func (c *clock) add(d time.Duration) { c.unix.Add(int64(d / time.Second)) }

type harness struct {
	t      *testing.T
	db     *sql.DB
	p      func(int) string
	opts   session.Options
	m      *session.Manager
	clock  *clock
	server *httptest.Server
	held   chan chan struct{}
}

func harnessOn(t *testing.T, d sqldialect.Dialect, open func(*testing.T) *sql.DB) *harness {
	t.Helper()
	db := open(t)
	if _, err := db.ExecContext(context.Background(), "TRUNCATE sessions"); err != nil {
		t.Fatal(err)
	}

	h := &harness{t: t, db: db, p: d.Placeholder, clock: &clock{}, held: make(chan chan struct{})}
	h.clock.set(time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC))
	h.opts = session.Options{
		DB:         db,
		Key:        bytes.Repeat([]byte{1}, 32),
		Label:      testLabel,
		CookieName: testCookieName,
		Domain:     ".example.test",
		Lifetime:   lifetime,
		ClientIP:   func(r *http.Request) string { return r.Header.Get("X-Forwarded-For") },
		Secure:     func(r *http.Request) bool { return r.Header.Get("X-Forwarded-Proto") == "https" },
		Now:        h.clock.now,
		Dialect:    d,
	}
	var err error
	h.m, err = session.New(h.opts)
	if err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/visit", func(w http.ResponseWriter, r *http.Request) {
		v := h.m.Visitor(r)
		user, signedIn := v.UserID()
		_ = json.NewEncoder(w).Encode(map[string]any{"user": user, "signedIn": signedIn, "csrf": v.CSRFToken(), "xsrf": v.XSRFCookie()})
	})
	mux.HandleFunc("/signin", func(w http.ResponseWriter, r *http.Request) {
		user, _ := strconv.ParseInt(r.URL.Query().Get("user"), 10, 64)
		s := session.From(r)
		if err := s.SignIn(r.Context(), user); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}
		s.SetTokens("access-example", "refresh-example")
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, session.From(r).AccessToken())
	})
	mux.HandleFunc("/logout", func(w http.ResponseWriter, r *http.Request) {
		h.m.End(w, r)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		resume := make(chan struct{})
		h.held <- resume
		<-resume
	})
	h.server = httptest.NewServer(h.m.Around(mux))
	t.Cleanup(h.server.Close)

	return h
}

type visitor struct {
	User     int64
	SignedIn bool
	CSRF     string
	XSRF     string
}

type browser struct {
	h      *harness
	client *http.Client
}

func (h *harness) browser() *browser {
	jar, err := cookiejar.New(nil)
	if err != nil {
		h.t.Fatal(err)
	}

	return &browser{h: h, client: &http.Client{Jar: jar, Timeout: 10 * time.Second}}
}

func (b *browser) get(path string, header ...string) *http.Response {
	b.h.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, b.h.server.URL+path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	res, err := b.client.Do(req)
	if err != nil {
		b.h.t.Fatal(err)
	}
	b.h.t.Cleanup(func() { _ = res.Body.Close() })
	b.keep(res)

	return res
}

// keep carries the answer's session cookie itself: the jar keeps no cookie for Domain=.example.test
// on 127.0.0.1.
func (b *browser) keep(res *http.Response) {
	for _, c := range res.Cookies() {
		if c.Name == testCookieName {
			b.client.Jar.SetCookies(res.Request.URL, []*http.Cookie{{Name: c.Name, Value: c.Value}})
		}
	}
}

// meanwhile sends /slow, runs during while the handler holds it, and keeps the slow answer's cookie
// last, as a browser does with the answer that arrives last.
func (b *browser) meanwhile(during func()) {
	b.h.t.Helper()
	type answer struct {
		res *http.Response
		err error
	}
	answered := make(chan answer, 1)
	req, _ := http.NewRequest(http.MethodGet, b.h.server.URL+"/slow", nil)
	go func() {
		res, err := b.client.Do(req)
		answered <- answer{res, err}
	}()
	var resume chan struct{}
	select {
	case resume = <-b.h.held:
	case a := <-answered:
		b.h.t.Fatalf("/slow answered before its handler ran: %v", a.err)
	}
	func() {
		defer close(resume)
		during()
	}()
	a := <-answered
	if a.err != nil {
		b.h.t.Fatal(a.err)
	}
	_ = a.res.Body.Close()
	if a.res.StatusCode != http.StatusOK {
		b.h.t.Fatalf("/slow answered %d", a.res.StatusCode)
	}
	b.keep(a.res)
}

func (b *browser) visit() visitor {
	b.h.t.Helper()
	res := b.get("/visit")
	var v visitor
	if err := json.NewDecoder(res.Body).Decode(&v); err != nil {
		b.h.t.Fatal(err)
	}

	return v
}

func (b *browser) cookie() string {
	u, _ := http.NewRequest(http.MethodGet, b.h.server.URL, nil)
	for _, c := range b.client.Jar.Cookies(u.URL) {
		if c.Name == testCookieName {
			return c.Value
		}
	}

	return ""
}

func (h *harness) rows() []string {
	h.t.Helper()
	rows, err := h.db.QueryContext(context.Background(), "SELECT id, user_id FROM sessions ORDER BY id")
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		var user sql.NullInt64
		_ = rows.Scan(&id, &user)
		s := id + " -"
		if user.Valid {
			s = id + " " + strconv.FormatInt(user.Int64, 10)
		}
		out = append(out, s)
	}

	return out
}

func (h *harness) row(id string) (user sql.NullInt64, ip sql.NullString, ua string, payload string, last int64, found bool) {
	h.t.Helper()
	err := h.db.QueryRowContext(context.Background(), "SELECT user_id, ip_address, user_agent, payload, last_activity FROM sessions WHERE id = "+h.p(1), id).Scan(&user, &ip, &ua, &payload, &last)
	if err == sql.ErrNoRows {
		return user, ip, ua, payload, last, false
	}
	if err != nil {
		h.t.Fatal(err)
	}

	return user, ip, ua, payload, last, true
}

// Run runs session's tests on the database open gives each test, whose sessions table is the one
// Laravel's migration makes on d's database. open skips or fails a test that has no database.
func Run(t *testing.T, d sqldialect.Dialect, open func(*testing.T) *sql.DB) {
	newHarness := func(t *testing.T) *harness {
		t.Helper()

		return harnessOn(t, d, open)
	}

	t.Run("should write a row for a new session as Laravel does, under a cookie Laravel's settings shape", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		res := b.get("/visit", "X-Forwarded-For", "10.1.2.3", "User-Agent", "Example-probe/1.0", "X-Forwarded-Proto", "https")
		set := res.Header.Get("Set-Cookie")
		for _, want := range []string{testCookieName + "=", "Path=/", "Domain=example.test", "Max-Age=7200", "HttpOnly", "Secure", "SameSite=Lax"} {
			if !strings.Contains(set, want) {
				t.Errorf("Set-Cookie %q lacks %q", set, want)
			}
		}
		user, ip, ua, _, last, found := h.row(rowID(b.cookie()))
		if !found || user.Valid || ip.String != "10.1.2.3" || ua != "Example-probe/1.0" || last != h.clock.now().Unix() || len(h.rows()) != 1 {
			t.Fatalf("row %v %v %q %d, found %v, rows %v", user, ip, ua, last, found, h.rows())
		}
		if plain := b.get("/visit").Header.Get("Set-Cookie"); strings.Contains(plain, "Secure") {
			t.Errorf("over plain HTTP the cookie is still Secure: %q", plain)
		}
	})

	t.Run("should cut the user agent to Laravel's 500 characters, and store no address it can't hold", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		res := b.get("/visit", "User-Agent", strings.Repeat("é", 600), "X-Forwarded-For", strings.Repeat("1", 46))
		_, ip, ua, _, _, found := h.row(rowID(b.cookie()))
		if res.StatusCode != http.StatusOK || !found || ua != strings.Repeat("é", 500) || ip.Valid {
			t.Fatalf("answered %d; stored %d characters and address %v", res.StatusCode, len([]rune(ua)), ip)
		}
	})

	t.Run("should keep one row across requests and refresh its last activity", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		first := b.visit()
		cookie := b.cookie()
		h.clock.add(time.Minute)
		second := b.visit()
		_, _, _, _, last, _ := h.row(rowID(cookie))
		if b.cookie() != cookie || second.CSRF != first.CSRF || last != h.clock.now().Unix() || len(h.rows()) != 1 {
			t.Fatalf("cookie kept %v, token kept %v, last %d, rows %v", b.cookie() == cookie, second.CSRF == first.CSRF, last, h.rows())
		}
	})

	t.Run("should answer 500 and leave the row alone when a new session's id is already taken", func(t *testing.T) {
		h := newHarness(t)
		cryptotest.SetGlobalRandom(t, 9)
		first := h.browser()
		first.get("/visit", "User-Agent", "Example-first/1.0", "X-Forwarded-For", "10.0.0.1")
		id := rowID(first.cookie())
		user, ip, ua, payload, last, found := h.row(id)
		if !found {
			t.Fatalf("no row for the first session, rows %v", h.rows())
		}
		h.clock.add(time.Minute)
		cryptotest.SetGlobalRandom(t, 9)
		res := h.browser().get("/visit", "User-Agent", "Example-second/1.0", "X-Forwarded-For", "10.0.0.2")
		if res.StatusCode != http.StatusInternalServerError || res.Header.Get("Set-Cookie") != "" {
			t.Fatalf("answered %d with Set-Cookie %q", res.StatusCode, res.Header.Get("Set-Cookie"))
		}
		user2, ip2, ua2, payload2, last2, found2 := h.row(id)
		if !found2 || user2 != user || ip2 != ip || ua2 != ua || payload2 != payload || last2 != last || len(h.rows()) != 1 {
			t.Fatalf("row now %v %v %q %d, found %v, rows %v; was %v %v %q %d", user2, ip2, ua2, last2, found2, h.rows(), user, ip, ua, last)
		}
	})

	t.Run("should answer 500 and leave the row alone when a sign-in's new id is already taken", func(t *testing.T) {
		h := newHarness(t)
		cryptotest.SetGlobalRandom(t, 9)
		first := h.browser()
		first.get("/visit")
		id := rowID(first.cookie())
		user, _, _, payload, last, _ := h.row(id)
		cryptotest.SetGlobalRandom(t, 10)
		second := h.browser()
		second.get("/visit")
		old := rowID(second.cookie())
		h.clock.add(time.Minute)
		cryptotest.SetGlobalRandom(t, 9)
		res := second.get("/signin?user=7")
		if res.StatusCode != http.StatusInternalServerError || res.Header.Get("Set-Cookie") != "" {
			t.Fatalf("answered %d with Set-Cookie %q", res.StatusCode, res.Header.Get("Set-Cookie"))
		}
		user2, _, _, payload2, last2, found := h.row(id)
		_, _, _, _, _, oldFound := h.row(old)
		if !found || user2 != user || payload2 != payload || last2 != last || oldFound || len(h.rows()) != 1 {
			t.Fatalf("row now %v %d, found %v, old row found %v, rows %v; was %v %d", user2, last2, found, oldFound, h.rows(), user, last)
		}
		if v := second.visit(); v.SignedIn {
			t.Fatalf("the failed sign-in left the visitor signed in as %d", v.User)
		}
	})

	t.Run("should replace a fixed id, and give a new id and token at sign-in", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		planted := newCookie()
		u, _ := http.NewRequest(http.MethodGet, h.server.URL, nil)
		b.client.Jar.SetCookies(u.URL, []*http.Cookie{{Name: testCookieName, Value: planted}})

		guest := b.visit()
		if b.cookie() == planted {
			t.Fatal("the server took the id the client chose")
		}
		if _, _, _, _, _, found := h.row(rowID(planted)); found {
			t.Fatal("a row was written under the planted id")
		}
		before := b.cookie()
		b.get("/signin?user=7")
		signedIn := b.visit()
		if _, _, _, _, _, found := h.row(rowID(before)); found || b.cookie() == before {
			t.Fatal("sign-in kept the guest's id")
		}
		if !signedIn.SignedIn || signedIn.User != 7 || signedIn.CSRF == guest.CSRF || signedIn.XSRF == guest.XSRF {
			t.Fatalf("after sign-in %+v, before %+v", signedIn, guest)
		}
	})

	t.Run("should end only the current session", func(t *testing.T) {
		h := newHarness(t)
		laptop, phone := h.browser(), h.browser()
		laptop.get("/signin?user=7")
		phone.get("/signin?user=7")
		phoneID := rowID(phone.cookie())
		oldToken := phone.visit().CSRF

		phone.get("/logout")
		if _, _, _, _, _, found := h.row(phoneID); found {
			t.Fatal("the phone's session row is still there")
		}
		if v := phone.visit(); v.SignedIn || v.CSRF == oldToken {
			t.Fatalf("the phone after logout: %+v", v)
		}
		if v := laptop.visit(); !v.SignedIn || v.User != 7 {
			t.Fatalf("signing out on the phone ended the laptop's session: %+v", v)
		}
	})

	t.Run("should keep a session ended during a slower request on it ended", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.get("/signin?user=7")
		ended := b.cookie()
		var next string
		b.meanwhile(func() {
			b.get("/logout")
			next = b.cookie()
		})

		if _, _, _, _, _, found := h.row(rowID(ended)); found {
			t.Fatalf("the slower request wrote the ended session's row back: %v", h.rows())
		}
		if _, _, _, _, _, found := h.row(rowID(next)); !found {
			t.Fatalf("the session the logout started has no row: %v", h.rows())
		}
		if b.cookie() != ended {
			t.Fatal("the browser doesn't hold the slower answer's cookie")
		}
		if v := b.visit(); v.SignedIn {
			t.Fatalf("the ended session's cookie signs the user in again: %+v", v)
		}
	})

	t.Run("should keep a guest row replaced by a sign-in during a slower request on it gone", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.visit()
		guest := b.cookie()
		var signedIn string
		b.meanwhile(func() {
			b.get("/signin?user=7")
			signedIn = b.cookie()
		})

		if _, _, _, _, _, found := h.row(rowID(guest)); found {
			t.Fatalf("the slower request wrote the replaced guest row back: %v", h.rows())
		}
		if user, _, _, _, _, found := h.row(rowID(signedIn)); !found || user.Int64 != 7 {
			t.Fatalf("the signed-in row is %v, found %v", user, found)
		}
		if v := b.visit(); v.SignedIn || b.cookie() == guest {
			t.Fatalf("the replaced guest cookie read as %+v, kept %v", v, b.cookie() == guest)
		}
	})

	t.Run("should keep a session pruned during a slower request on it gone", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.get("/signin?user=7")
		pruned := b.cookie()
		b.meanwhile(func() {
			h.clock.add(lifetime + time.Second)
			if n, err := h.m.Prune(context.Background()); err != nil || n != 1 {
				t.Fatalf("pruned %d, %v", n, err)
			}
		})

		if _, _, _, _, _, found := h.row(rowID(pruned)); found {
			t.Fatalf("the slower request wrote the pruned row back: %v", h.rows())
		}
		if v := b.visit(); v.SignedIn || b.cookie() == pruned {
			t.Fatalf("the pruned session's cookie read as %+v", v)
		}
	})

	t.Run("should ignore a leftover Laravel cookie without an error", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		u, _ := http.NewRequest(http.MethodGet, h.server.URL, nil)
		b.client.Jar.SetCookies(u.URL, []*http.Cookie{{Name: "laravel_session", Value: "eyJpdiI6IkV4YW1wbGUiLCJ2YWx1ZSI6IkV4YW1wbGUifQ"}})
		res := b.get("/visit")
		var v visitor
		_ = json.NewDecoder(res.Body).Decode(&v)
		if res.StatusCode != http.StatusOK || v.SignedIn || b.cookie() == "" {
			t.Fatalf("answered %d as %+v", res.StatusCode, v)
		}
	})

	t.Run("should take a session whose payload doesn't open for a new one", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.get("/signin?user=7")
		tampered := b.cookie()
		if _, err := h.db.ExecContext(context.Background(), "UPDATE sessions SET payload = 'not-a-sealed-payload' WHERE id = "+h.p(1), rowID(tampered)); err != nil {
			t.Fatal(err)
		}
		if v := b.visit(); v.SignedIn || b.cookie() == tampered {
			t.Fatalf("a tampered row still signed the user in: %+v", v)
		}
	})

	t.Run("should store the OAuth tokens only sealed", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.get("/signin?user=7")
		_, _, _, payload, _, _ := h.row(rowID(b.cookie()))
		for _, token := range []string{"access-example", "refresh-example"} {
			if strings.Contains(payload, token) {
				t.Fatalf("the raw payload shows %s", token)
			}
		}
		token, _ := io.ReadAll(b.get("/token").Body)
		if string(token) != "access-example" {
			t.Fatalf("the session holds the access token %q", token)
		}
	})

	t.Run("should read a session exactly at the cut as live, and one a second past it as expired", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.visit()
		kept := b.cookie()
		h.clock.add(lifetime)
		if b.visit(); b.cookie() != kept {
			t.Fatal("a session exactly at the cut was read as expired")
		}
		h.clock.add(lifetime + time.Second)
		if b.visit(); b.cookie() == kept {
			t.Fatal("a session a second past the cut was read as live")
		}
	})

	t.Run("should prune with the read's cut: the row a second past it, not the one at it", func(t *testing.T) {
		h := newHarness(t)
		atCut, pastCut := h.browser(), h.browser()
		atCut.visit()
		pastCut.visit()
		h.clock.add(lifetime)
		cut := h.clock.now().Add(-lifetime).Unix()
		if _, err := h.db.ExecContext(context.Background(), "UPDATE sessions SET last_activity = "+h.p(1)+" WHERE id = "+h.p(2), cut-1, rowID(pastCut.cookie())); err != nil {
			t.Fatal(err)
		}

		n, err := h.m.Prune(context.Background())
		if err != nil || n != 1 {
			t.Fatalf("pruned %d, %v: want only the row a second past the cut", n, err)
		}
		if _, _, _, _, _, found := h.row(rowID(atCut.cookie())); !found {
			t.Fatal("the prune took the row exactly at the cut")
		}
		live, oldest, err := h.m.Live(context.Background())
		if err != nil || live != 1 || oldest.Unix() != cut {
			t.Fatalf("live %d, oldest %v, %v", live, oldest, err)
		}
	})

	t.Run("should answer 500 rather than a guest when the store can't be read", func(t *testing.T) {
		h := newHarness(t)
		broken := sql.OpenDB(unreachable{})
		defer broken.Close()
		opts := h.opts
		opts.DB = broken
		m, err := session.New(opts)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(m.Around(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "signed in or not")
		})))
		defer server.Close()
		req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
		req.AddCookie(&http.Cookie{Name: testCookieName, Value: newCookie()})
		res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusInternalServerError || res.Header.Get("Set-Cookie") != "" {
			t.Fatalf("answered %d with Set-Cookie %q", res.StatusCode, res.Header.Get("Set-Cookie"))
		}
	})

	t.Run("should save the session and send its cookie when a handler flushes before writing", func(t *testing.T) {
		h := newHarness(t)
		flushed, release := make(chan error, 1), make(chan struct{})
		defer close(release)
		server := h.serve(func(w http.ResponseWriter, r *http.Request) {
			flushed <- http.NewResponseController(w).Flush()
			<-release
		})
		answered := get(server.URL)
		if err := <-flushed; err != nil {
			t.Fatalf("the flush failed: %v", err)
		}
		a := headersBeforeReturn(t, answered)
		var cookie string
		for _, c := range a.res.Cookies() {
			if c.Name == testCookieName {
				cookie = c.Value
			}
		}
		if a.res.StatusCode != http.StatusOK || cookie == "" {
			t.Fatalf("the flush sent %d with Set-Cookie %q", a.res.StatusCode, a.res.Header.Get("Set-Cookie"))
		}
		if _, _, _, _, _, found := h.row(rowID(cookie)); !found {
			t.Fatalf("the flush sent the cookie before the row was saved: %v", h.rows())
		}
	})

	t.Run("should answer 500 without a cookie and fail the flush when the session can't be saved", func(t *testing.T) {
		h := newHarness(t)
		broken := sql.OpenDB(unreachable{})
		defer broken.Close()
		opts := h.opts
		opts.DB = broken
		m, err := session.New(opts)
		if err != nil {
			t.Fatal(err)
		}
		flushed := make(chan error, 1)
		server := httptest.NewServer(m.Around(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flushed <- http.NewResponseController(w).Flush()
			fmt.Fprint(w, "data: never\n\n")
		})))
		defer server.Close()
		a := <-get(server.URL)
		if a.err != nil {
			t.Fatal(a.err)
		}
		defer a.res.Body.Close()
		if err := <-flushed; !errors.Is(err, errUnreachable) {
			t.Errorf("the flush answered %v, not the save's error", err)
		}
		body, _ := io.ReadAll(a.res.Body)
		if a.res.StatusCode != http.StatusInternalServerError || a.res.Header.Get("Set-Cookie") != "" || strings.Contains(string(body), "never") {
			t.Fatalf("answered %d with Set-Cookie %q and body %q", a.res.StatusCode, a.res.Header.Get("Set-Cookie"), body)
		}
	})

	t.Run("should deliver a flushed event before the handler returns", func(t *testing.T) {
		h := newHarness(t)
		release := make(chan struct{})
		defer close(release)
		server := h.serve(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: first\n\n")
			_ = http.NewResponseController(w).Flush()
			<-release
		})
		a := headersBeforeReturn(t, get(server.URL))
		line := make(chan string, 1)
		go func() {
			s, _ := bufio.NewReader(a.res.Body).ReadString('\n')
			line <- s
		}()
		select {
		case s := <-line:
			if s != "data: first\n" {
				t.Fatalf("the stream's first line is %q", s)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the flushed event didn't arrive while the handler was still running")
		}
	})

	t.Run("should take write and read deadlines without saving, and refuse a hijack", func(t *testing.T) {
		h := newHarness(t)
		errs := make(chan [3]error, 1)
		server := h.serve(func(w http.ResponseWriter, r *http.Request) {
			rc := http.NewResponseController(w)
			write := rc.SetWriteDeadline(time.Now().Add(time.Minute))
			read := rc.SetReadDeadline(time.Now().Add(time.Minute))
			w.Header().Set("X-After-Deadlines", "set")
			_, _, hijack := rc.Hijack()
			errs <- [3]error{write, read, hijack}
		})
		a := <-get(server.URL)
		if a.err != nil {
			t.Fatal(a.err)
		}
		defer a.res.Body.Close()
		got := <-errs
		if got[0] != nil || got[1] != nil {
			t.Errorf("SetWriteDeadline %v, SetReadDeadline %v", got[0], got[1])
		}
		if !errors.Is(got[2], http.ErrNotSupported) {
			t.Errorf("Hijack answered %v, not ErrNotSupported", got[2])
		}
		if a.res.Header.Get("X-After-Deadlines") != "set" || a.res.Header.Get("Set-Cookie") == "" {
			t.Errorf("a deadline sent the headers early: X-After-Deadlines %q, Set-Cookie %q", a.res.Header.Get("X-After-Deadlines"), a.res.Header.Get("Set-Cookie"))
		}
	})

	t.Run("should refuse a flush the writer beneath can't do, and leave the answer and the session to the handler", func(t *testing.T) {
		h := newHarness(t)
		flushed := make(chan error, 1)
		around := h.m.Around(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flushed <- http.NewResponseController(w).Flush()
			session.From(r).SetTokens("after-refusal", "after-refusal")
			w.WriteHeader(http.StatusServiceUnavailable)
		}))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			around.ServeHTTP(noFlush{w}, r)
		}))
		defer server.Close()
		a := <-get(server.URL)
		if a.err != nil {
			t.Fatal(a.err)
		}
		_, _ = io.ReadAll(a.res.Body)
		_ = a.res.Body.Close()
		if err := <-flushed; !errors.Is(err, http.ErrNotSupported) {
			t.Errorf("the flush answered %v, not ErrNotSupported", err)
		}
		if a.res.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("answered %d, not the handler's 503", a.res.StatusCode)
		}
		b := h.browser()
		b.keep(a.res)
		if token, _ := io.ReadAll(b.get("/token").Body); string(token) != "after-refusal" {
			t.Errorf("the change after the refused flush wasn't saved: the session holds %q", token)
		}
	})

	for name, outside := range map[string]func(http.Handler) http.Handler{
		"compress": compress.Handler,
		"spa's Recover": func(next http.Handler) http.Handler {
			return recoverer(t).Recover(next)
		},
	} {
		t.Run("should refuse a flush "+name+" can't pass on, and leave the answer and the session to the handler", func(t *testing.T) {
			h := newHarness(t)
			flushed := make(chan error, 1)
			chain := outside(h.m.Around(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				flushed <- http.NewResponseController(w).Flush()
				session.From(r).SetTokens("after-refusal", "after-refusal")
				w.WriteHeader(http.StatusServiceUnavailable)
			})))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				chain.ServeHTTP(noFlush{w}, r)
			}))
			defer server.Close()
			a := <-get(server.URL)
			if a.err != nil {
				t.Fatal(a.err)
			}
			_, _ = io.ReadAll(a.res.Body)
			_ = a.res.Body.Close()
			if err := <-flushed; !errors.Is(err, http.ErrNotSupported) {
				t.Errorf("the flush answered %v, not ErrNotSupported", err)
			}
			if a.res.StatusCode != http.StatusServiceUnavailable {
				t.Errorf("answered %d, not the handler's 503", a.res.StatusCode)
			}
			b := h.browser()
			b.keep(a.res)
			if token, _ := io.ReadAll(b.get("/token").Body); string(token) != "after-refusal" {
				t.Errorf("the change after the refused flush wasn't saved: the session holds %q", token)
			}
		})
	}

	t.Run("should give the save's error to a flush through compress when the session can't be saved", func(t *testing.T) {
		h := newHarness(t)
		broken := sql.OpenDB(unreachable{})
		defer broken.Close()
		opts := h.opts
		opts.DB = broken
		m, err := session.New(opts)
		if err != nil {
			t.Fatal(err)
		}
		flushed := make(chan error, 1)
		server := httptest.NewServer(m.Around(compress.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			flushed <- http.NewResponseController(w).Flush()
		}))))
		defer server.Close()
		a := <-get(server.URL)
		if a.err != nil {
			t.Fatal(a.err)
		}
		_, _ = io.ReadAll(a.res.Body)
		_ = a.res.Body.Close()
		if err := <-flushed; !errors.Is(err, errUnreachable) {
			t.Errorf("the flush answered %v, not the save's error", err)
		}
		if a.res.StatusCode != http.StatusInternalServerError || a.res.Header.Get("Set-Cookie") != "" {
			t.Errorf("answered %d with Set-Cookie %q", a.res.StatusCode, a.res.Header.Get("Set-Cookie"))
		}
	})

	t.Run("should not save a change made to the session after a flush", func(t *testing.T) {
		h := newHarness(t)
		server := h.serve(func(w http.ResponseWriter, r *http.Request) {
			_ = http.NewResponseController(w).Flush()
			session.From(r).SetTokens("after-flush", "after-flush")
		})
		a := <-get(server.URL)
		if a.err != nil {
			t.Fatal(a.err)
		}
		// The body ends only when the handler has returned, so read it all before looking.
		_, _ = io.ReadAll(a.res.Body)
		_ = a.res.Body.Close()
		b := h.browser()
		b.keep(a.res)
		if token, _ := io.ReadAll(b.get("/token").Body); len(token) != 0 {
			t.Fatalf("the change after the flush was saved: the session holds the access token %q", token)
		}
	})

	for name, after := range map[string]func(*session.Manager, http.ResponseWriter, *http.Request) error{
		"signs in": func(_ *session.Manager, _ http.ResponseWriter, r *http.Request) error {
			return session.From(r).SignIn(r.Context(), 7)
		},
		"ends the session": func(m *session.Manager, w http.ResponseWriter, r *http.Request) error {
			m.End(w, r)

			return nil
		},
	} {
		t.Run("should leave no session when a handler "+name+" after a flush", func(t *testing.T) {
			h := newHarness(t)
			server := h.serve(func(w http.ResponseWriter, r *http.Request) {
				_ = http.NewResponseController(w).Flush()
				if err := after(h.m, w, r); err != nil {
					t.Error(err)
				}
			})
			a := <-get(server.URL)
			if a.err != nil {
				t.Fatal(a.err)
			}
			// The body ends only when the handler has returned, so read it all before looking.
			_, _ = io.ReadAll(a.res.Body)
			_ = a.res.Body.Close()
			if rows := h.rows(); len(rows) != 0 {
				t.Fatalf("rows after the handler %s after a flush: %v", name, rows)
			}
			b := h.browser()
			b.keep(a.res)
			flushed := b.cookie()
			if v := b.visit(); v.SignedIn || b.cookie() == flushed {
				t.Fatalf("the flushed cookie read as %+v, kept %v", v, b.cookie() == flushed)
			}
		})
	}

	t.Run("should keep a session whose save changes nothing in its row", func(t *testing.T) {
		h := newHarness(t)
		b := h.browser()
		b.visit()
		kept := b.cookie()
		cryptotest.SetGlobalRandom(t, 5)
		b.visit()
		_, _, _, before, _, _ := h.row(rowID(kept))
		cryptotest.SetGlobalRandom(t, 5)
		res := b.get("/visit")
		_, _, _, after, _, found := h.row(rowID(kept))
		if !found || after != before {
			t.Fatalf("the second save changed the row or took it: found %v", found)
		}
		if res.StatusCode != http.StatusOK || b.cookie() != kept {
			t.Fatalf("answered %d, cookie kept %v", res.StatusCode, b.cookie() == kept)
		}
	})

	t.Run("should never load a row Laravel left, and count it live until the prune ages it out", func(t *testing.T) {
		h := newHarness(t)
		const laravelID = "ExampleLaravelSessionId00000000000000000"
		token := strings.Repeat("t", 40)
		serialized := fmt.Sprintf(`a:2:{s:6:"_token";s:%d:"%s";s:50:"login_web_59ba36addc2b2f9401580f014c7f58ea4e30989d";i:7;}`, len(token), token)
		payload := base64.StdEncoding.EncodeToString([]byte(serialized))
		insert := fmt.Sprintf("INSERT INTO sessions (id, user_id, ip_address, user_agent, payload, last_activity) VALUES (%s, %s, %s, %s, %s, %s)", h.p(1), h.p(2), h.p(3), h.p(4), h.p(5), h.p(6))
		if _, err := h.db.ExecContext(context.Background(), insert, laravelID, 7, "10.0.0.7", "Example-laravel/1.0", payload, h.clock.now().Unix()); err != nil {
			t.Fatal(err)
		}

		var browsers []*browser
		for _, sent := range []string{"eyJpdiI6IkV4YW1wbGUiLCJ2YWx1ZSI6IkV4YW1wbGUifQ", laravelID} {
			b := h.browser()
			u, _ := http.NewRequest(http.MethodGet, h.server.URL, nil)
			b.client.Jar.SetCookies(u.URL, []*http.Cookie{{Name: testCookieName, Value: sent}})
			if v := b.visit(); v.SignedIn || b.cookie() == sent {
				t.Fatalf("the cookie %q read as %+v, kept %v", sent, v, b.cookie() == sent)
			}
			browsers = append(browsers, b)
		}
		user, _, _, stored, last, found := h.row(laravelID)
		if !found || user.Int64 != 7 || stored != payload || last != h.clock.now().Unix() {
			t.Fatalf("the Laravel row is now %v %q %d, found %v", user, stored, last, found)
		}
		if live, _, err := h.m.Live(context.Background()); err != nil || live != 3 {
			t.Fatalf("live %d, %v: want the Laravel row and the two new ones", live, err)
		}

		h.clock.add(lifetime)
		for _, b := range browsers {
			b.visit()
		}
		h.clock.add(time.Second)
		if n, err := h.m.Prune(context.Background()); err != nil || n != 1 {
			t.Fatalf("pruned %d, %v: want only the Laravel row", n, err)
		}
		if _, _, _, _, _, found := h.row(laravelID); found {
			t.Fatal("the prune left the Laravel row")
		}
		if live, _, err := h.m.Live(context.Background()); err != nil || live != 2 {
			t.Fatalf("live %d, %v", live, err)
		}
	})
}

func rowID(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))

	return hex.EncodeToString(sum[:])
}

func newCookie() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}

var errUnreachable = errors.New("sessiontest: the store can't be reached")

type unreachable struct{}

func (unreachable) Connect(context.Context) (driver.Conn, error) {
	return nil, errUnreachable
}
func (unreachable) Driver() driver.Driver { return nil }

func (h *harness) serve(handler http.HandlerFunc) *httptest.Server {
	server := httptest.NewServer(h.m.Around(handler))
	h.t.Cleanup(server.Close)

	return server
}

type answer struct {
	res *http.Response
	err error
}

func get(url string) <-chan answer {
	answered := make(chan answer, 1)
	go func() {
		res, err := (&http.Client{Timeout: 10 * time.Second}).Get(url)
		answered <- answer{res, err}
	}()

	return answered
}

// headersBeforeReturn waits for an answer whose handler is still held, and fails the test if its
// headers don't arrive.
func headersBeforeReturn(t *testing.T, answered <-chan answer) answer {
	t.Helper()
	select {
	case a := <-answered:
		if a.err != nil {
			t.Fatal(a.err)
		}
		t.Cleanup(func() { _ = a.res.Body.Close() })

		return a
	case <-time.After(2 * time.Second):
		t.Fatal("no headers arrived while the handler was still running")

		return answer{}
	}
}

// noFlush is a writer a flush can't reach through: no Flush, no FlushError, no Unwrap.
type noFlush struct{ http.ResponseWriter }

// recoverer is the smallest spa.Server whose Recover wraps an app: a manifest with one entry.
func recoverer(t *testing.T) *spa.Server {
	t.Helper()
	s, err := spa.New(spa.Options{
		Dist: fstest.MapFS{
			".vite/manifest.json": {Data: []byte(`{"src/main.ts": {"file": "assets/main.js", "isEntry": true}}`)},
			"assets/main.js":      {Data: []byte("export {}")},
		},
		Entries: []string{"src/main.ts"},
		Shell:   template.Must(template.New("shell").Parse(`{{.Tags}}`)),
		Pages:   template.Must(template.New("403").Parse("403{{define \"404\"}}404{{end}}{{define \"500\"}}500{{end}}")),
	})
	if err != nil {
		t.Fatal(err)
	}

	return s
}
