package session

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"os"
	"testing"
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

func OpenTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	if sessionsDB == nil {
		if os.Getenv("CI") != "" {
			t.Fatal(testURLVariable + " is unset, and CI runs every database test")
		}
		t.Skip(testURLVariable + " is unset")
	}
	db := sql.OpenDB(pgwire.NewConnector(*sessionsDB))
	t.Cleanup(func() { _ = db.Close() })

	return db
}

const lifetime = 120 * time.Minute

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
		"should refuse a dialect it doesn't know":                            func(o *Options) { o.Dialect = "sqlite" },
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
