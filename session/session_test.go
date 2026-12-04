package session

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/cryptotest"
	"time"

	"github.com/script-development/go-packages/pgwire"
)

// testURLVariable names a Postgres server, as a role that may create a database. The tests make
// their own for each run, with the sessions table Laravel's migration makes, and drop it after.
const testURLVariable = "SESSION_TEST_URL"

const (
	testLabel      = "example"
	testCookieName = "example-session"
)

var sessionsTable = []string{
	`CREATE TABLE sessions (
		id varchar(255) PRIMARY KEY,
		user_id bigint,
		ip_address varchar(45),
		user_agent text,
		payload text NOT NULL,
		last_activity integer NOT NULL
	)`,
	"CREATE INDEX sessions_user_id_index ON sessions (user_id)",
	"CREATE INDEX sessions_last_activity_index ON sessions (last_activity)",
}

// sessionsDB is the run's own database, or nil when testURLVariable is unset.
var sessionsDB *pgwire.Config

func TestMain(m *testing.M) {
	os.Exit(runWithDatabase(m))
}

func runWithDatabase(m *testing.M) int {
	raw := os.Getenv(testURLVariable)
	if raw == "" {
		return m.Run()
	}
	cfg, err := pgwire.ParseURL(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, "session:", err)

		return 1
	}
	ctx := context.Background()
	server := sql.OpenDB(pgwire.NewConnector(cfg))
	defer server.Close()
	name := fmt.Sprintf("session_test_%d_%d", os.Getpid(), time.Now().UnixNano())
	if _, err := server.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		fmt.Fprintln(os.Stderr, "session: making the test database:", err)

		return 1
	}
	defer func() {
		if _, err := server.ExecContext(ctx, "DROP DATABASE "+name+" WITH (FORCE)"); err != nil {
			fmt.Fprintln(os.Stderr, "session: dropping the test database:", err)
		}
	}()

	cfg.Database = name
	db := sql.OpenDB(pgwire.NewConnector(cfg))
	defer db.Close()
	for _, statement := range sessionsTable {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			fmt.Fprintln(os.Stderr, "session: making the sessions table:", err)

			return 1
		}
	}
	sessionsDB = &cfg

	return m.Run()
}

const lifetime = 120 * time.Minute

type clock struct{ unix atomic.Int64 }

func (c *clock) now() time.Time      { return time.Unix(c.unix.Load(), 0) }
func (c *clock) set(t time.Time)     { c.unix.Store(t.Unix()) }
func (c *clock) add(d time.Duration) { c.unix.Add(int64(d / time.Second)) }

type harness struct {
	t      *testing.T
	db     *sql.DB
	m      *Manager
	clock  *clock
	server *httptest.Server
	held   chan chan struct{}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	if sessionsDB == nil {
		if os.Getenv("CI") != "" {
			t.Fatal(testURLVariable + " is unset, and CI runs every database test")
		}
		t.Skip(testURLVariable + " is unset")
	}
	db := sql.OpenDB(pgwire.NewConnector(*sessionsDB))
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.ExecContext(context.Background(), "TRUNCATE sessions"); err != nil {
		t.Fatal(err)
	}

	h := &harness{t: t, db: db, clock: &clock{}, held: make(chan chan struct{})}
	h.clock.set(time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC))
	var err error
	h.m, err = New(Options{
		DB:         db,
		Key:        testKey(1),
		Label:      testLabel,
		CookieName: testCookieName,
		Domain:     ".example.test",
		Lifetime:   lifetime,
		ClientIP:   func(r *http.Request) string { return r.Header.Get("X-Forwarded-For") },
		Secure:     func(r *http.Request) bool { return r.Header.Get("X-Forwarded-Proto") == "https" },
		Now:        h.clock.now,
	})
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
		s := From(r)
		if err := s.SignIn(r.Context(), user); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)

			return
		}
		s.SetTokens("access-example", "refresh-example")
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
	rows, err := h.db.QueryContext(context.Background(), "SELECT id || ' ' || coalesce(user_id::text, '-') FROM sessions ORDER BY id")
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}

	return out
}

func (h *harness) row(id string) (user sql.NullInt64, ip sql.NullString, ua string, payload string, last int64, found bool) {
	h.t.Helper()
	err := h.db.QueryRowContext(context.Background(), "SELECT user_id, ip_address, user_agent, payload, last_activity FROM sessions WHERE id = $1", id).Scan(&user, &ip, &ua, &payload, &last)
	if err == sql.ErrNoRows {
		return user, ip, ua, payload, last, false
	}
	if err != nil {
		h.t.Fatal(err)
	}

	return user, ip, ua, payload, last, true
}

func TestSessions(t *testing.T) {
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
		if _, err := h.db.ExecContext(context.Background(), "UPDATE sessions SET payload = 'not-a-sealed-payload' WHERE id = $1", rowID(tampered)); err != nil {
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
		if s, err := h.m.sealer.open(rowID(b.cookie()), payload); err != nil || s.AccessToken != "access-example" {
			t.Fatalf("the payload holds %+v, %v", s, err)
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
		if _, err := h.db.ExecContext(context.Background(), "UPDATE sessions SET last_activity = $1 WHERE id = $2", cut-1, rowID(pastCut.cookie())); err != nil {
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
		broken := sql.OpenDB(pgwire.NewConnector(pgwire.Config{Host: "127.0.0.1", Port: "1", User: "postgres", Database: "example", SSLMode: pgwire.SSLDisable}))
		defer broken.Close()
		m := *h.m
		m.db = broken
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
}

func TestNewNeedsALabelAndACookieName(t *testing.T) {
	db := sql.OpenDB(pgwire.NewConnector(pgwire.Config{Host: "127.0.0.1", Port: "1", User: "postgres", Database: "example", SSLMode: pgwire.SSLDisable}))
	defer db.Close()
	whole := Options{
		DB: db, Key: testKey(1), Label: testLabel, CookieName: testCookieName, Lifetime: lifetime,
		ClientIP: func(*http.Request) string { return "" }, Secure: func(*http.Request) bool { return false },
	}
	if _, err := New(whole); err != nil {
		t.Fatalf("refused whole options: %v", err)
	}

	for name, blank := range map[string]func(*Options){
		"should refuse an empty cookie name, since none is taken by default": func(o *Options) { o.CookieName = "" },
		"should refuse an empty label, since none is taken by default":       func(o *Options) { o.Label = "" },
	} {
		t.Run(name, func(t *testing.T) {
			o := whole
			blank(&o)
			if _, err := New(o); err == nil {
				t.Error("took the options")
			}
		})
	}
}

var errStore = errors.New("example store is down")

type plantedStore struct{ err error }

func (p plantedStore) Connect(context.Context) (driver.Conn, error) {
	if p.err != nil {
		return nil, p.err
	}

	return plantedConn{}, nil
}
func (plantedStore) Driver() driver.Driver { return nil }

type plantedConn struct{}

func (plantedConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("no prepare") }
func (plantedConn) Close() error                        { return nil }
func (plantedConn) Begin() (driver.Tx, error)           { return nil, errors.New("no begin") }
func (plantedConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return driver.RowsAffected(1), nil
}
func (plantedConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return noRows{}, nil
}

type noRows struct{}

func (noRows) Columns() []string         { return []string{"payload"} }
func (noRows) Close() error              { return nil }
func (noRows) Next([]driver.Value) error { return io.EOF }

func plantedServer(t *testing.T, store error, fail func(http.ResponseWriter, *http.Request, error), handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	db := sql.OpenDB(plantedStore{err: store})
	t.Cleanup(func() { _ = db.Close() })
	m, err := New(Options{
		DB: db, Key: testKey(1), Label: testLabel, CookieName: testCookieName, Lifetime: lifetime,
		ClientIP: func(*http.Request) string { return "" }, Secure: func(*http.Request) bool { return false },
		Fail: fail,
	})
	if err != nil {
		t.Fatal(err)
	}
	if handler == nil {
		handler = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Example", "kept")
			http.SetCookie(w, &http.Cookie{Name: "own", Value: "example"})
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Content-Length", "2")
			fmt.Fprint(w, "{}")
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, "more")
		}
	}
	server := httptest.NewServer(m.Around(handler))
	t.Cleanup(server.Close)

	return server
}

func plantedGet(t *testing.T, server *httptest.Server, cookie bool) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, server.URL, nil)
	if cookie {
		req.AddCookie(&http.Cookie{Name: testCookieName, Value: newCookie()})
	}
	res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}

	return res, string(body)
}

type failures struct {
	errs []error
}

func (f *failures) fail(w http.ResponseWriter, _ *http.Request, err error) {
	f.errs = append(f.errs, err)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	fmt.Fprint(w, `{"message":"Server Error"}`)
}

func (f *failures) check(t *testing.T, res *http.Response, body string) {
	t.Helper()
	if len(f.errs) != 1 || !errors.Is(f.errs[0], errStore) {
		t.Fatalf("Fail was given %v, want the store's error once", f.errs)
	}
	if res.StatusCode != http.StatusServiceUnavailable || body != `{"message":"Server Error"}` {
		t.Fatalf("answered %d %q, want Fail's answer", res.StatusCode, body)
	}
	if c := res.Header.Values("Set-Cookie"); len(c) != 0 {
		t.Fatalf("sent Set-Cookie %q", c)
	}
}

func TestFail(t *testing.T) {
	t.Run("should hand a failed load to Fail with the store's error", func(t *testing.T) {
		f := &failures{}
		ran := false
		server := plantedServer(t, errStore, f.fail, func(http.ResponseWriter, *http.Request) { ran = true })
		res, body := plantedGet(t, server, true)
		f.check(t, res, body)
		if ran {
			t.Fatal("the handler ran without a session")
		}
	})

	t.Run("should hand a failed save to Fail with the store's error", func(t *testing.T) {
		f := &failures{}
		res, body := plantedGet(t, plantedServer(t, errStore, f.fail, nil), false)
		f.check(t, res, body)
		if res.Header.Get("X-Example") != "kept" {
			t.Fatalf("lost the handler's own header: %v", res.Header)
		}
	})

	t.Run("should hand a failed End to Fail", func(t *testing.T) {
		f := &failures{}
		server := plantedServer(t, errStore, f.fail, func(w http.ResponseWriter, r *http.Request) { From(r).m.End(w, r) })
		res, body := plantedGet(t, server, false)
		f.check(t, res, body)
	})

	t.Run("should answer as v0.6.2 without Fail", func(t *testing.T) {
		for name, want := range map[bool]string{
			true:  "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 13\r\nContent-Type: text/plain; charset=utf-8\r\nX-Content-Type-Options: nosniff\r\n\r\nServer Error\n",
			false: "HTTP/1.1 500 Internal Server Error\r\nContent-Length: 13\r\nContent-Type: text/plain; charset=utf-8\r\nX-Content-Type-Options: nosniff\r\nX-Example: kept\r\n\r\nServer Error\n",
		} {
			req, _ := http.NewRequest(http.MethodGet, plantedServer(t, errStore, nil, nil).URL, nil)
			if name {
				req.AddCookie(&http.Cookie{Name: testCookieName, Value: newCookie()})
			}
			res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Header.Del("Date")
			dump, err := httputil.DumpResponse(res, true)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if string(dump) != want {
				t.Errorf("cookie sent %v: answered %q, want %q", name, dump, want)
			}
		}
	})

	t.Run("should never call Fail on a request that succeeded", func(t *testing.T) {
		never := func(_ http.ResponseWriter, _ *http.Request, err error) { t.Errorf("Fail was called with %v", err) }
		for name, handler := range map[string]http.HandlerFunc{
			"write":       func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, "ok") },
			"WriteHeader": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) },
			"nothing":     func(http.ResponseWriter, *http.Request) {},
			"End":         func(w http.ResponseWriter, r *http.Request) { From(r).m.End(w, r) },
		} {
			for _, cookie := range []bool{false, true} {
				res, _ := plantedGet(t, plantedServer(t, nil, never, handler), cookie)
				if res.StatusCode >= 400 || len(res.Header.Values("Set-Cookie")) != 1 {
					t.Errorf("%s, cookie sent %v: answered %d with Set-Cookie %q", name, cookie, res.StatusCode, res.Header.Values("Set-Cookie"))
				}
			}
		}
	})
}
