package forgery_test

import (
	"bufio"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/script-development/go-packages/forgery"
	"github.com/script-development/go-packages/session"
)

func TestFlush(t *testing.T) {
	t.Run("should send the session cookie and XSRF-TOKEN when a handler flushes before writing", func(t *testing.T) {
		a := newApp(t)
		flushed, release := make(chan error, 1), make(chan struct{})
		defer close(release)
		server := a.checked(func(w http.ResponseWriter, r *http.Request) {
			flushed <- http.NewResponseController(w).Flush()
			<-release
		})
		answered := fetch(newRequest(t, http.MethodGet, server.URL, nil))
		if err := <-flushed; err != nil {
			t.Fatalf("the flush failed: %v", err)
		}
		res := headersWhileHeld(t, answered)
		if res.StatusCode != http.StatusOK || xsrfCookie(res) == nil {
			t.Fatalf("the flush sent %d with XSRF-TOKEN %v", res.StatusCode, xsrfCookie(res))
		}
		flushedCookie := mustCookie(t, res, cookieName).Value
		req := newRequest(t, http.MethodGet, a.server.URL+"/token", nil)
		req.Header.Set("Cookie", cookieName+"="+flushedCookie)
		if kept := mustCookie(t, a.do(req).Response, cookieName).Value; kept != flushedCookie {
			t.Fatal("the flush sent a session cookie whose row wasn't saved yet")
		}
	})

	t.Run("should deliver a flushed event before the handler returns", func(t *testing.T) {
		a := newApp(t)
		release := make(chan struct{})
		defer close(release)
		server := a.checked(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: first\n\n")
			_ = http.NewResponseController(w).Flush()
			<-release
		})
		res := headersWhileHeld(t, fetch(newRequest(t, http.MethodGet, server.URL, nil)))
		line := make(chan string, 1)
		go func() {
			s, _ := bufio.NewReader(res.Body).ReadString('\n')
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

	t.Run("should send the XSRF-TOKEN of the flush, not of a sign-in after it", func(t *testing.T) {
		a := newApp(t)
		flushedXSRF := make(chan string, 1)
		server := a.checked(func(w http.ResponseWriter, r *http.Request) {
			before := a.m.XSRFToken(r).Value
			flushedXSRF <- before
			_ = http.NewResponseController(w).Flush()
			if err := session.From(r).SignIn(r.Context(), 7); err != nil {
				t.Error(err)
			}
			if a.m.XSRFToken(r).Value == before {
				t.Error("the sign-in kept the XSRF value, so this case can't tell the two apart")
			}
		})
		res := a.do(newRequest(t, http.MethodGet, server.URL, nil))
		before := <-flushedXSRF
		if sent := res.Header.Values("Set-Cookie"); len(sent) != 2 {
			t.Errorf("Set-Cookie %q, want the session cookie and one XSRF-TOKEN", sent)
		}
		if c := xsrfCookie(res.Response); c == nil || c.Value != before {
			t.Fatalf("XSRF-TOKEN %v, want the value at the flush", c)
		}
	})

	t.Run("should refuse a flush the writer beneath can't do, and set XSRF-TOKEN for a sign-in after it", func(t *testing.T) {
		a := newApp(t)
		got := make(chan [2]any, 1)
		around := a.m.Around(forgery.Check(a.m, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			err := http.NewResponseController(w).Flush()
			if err := session.From(r).SignIn(r.Context(), 7); err != nil {
				t.Error(err)
			}
			got <- [2]any{err, a.m.XSRFToken(r).Value}
			w.WriteHeader(http.StatusServiceUnavailable)
		})))
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			around.ServeHTTP(noFlush{w}, r)
		}))
		defer server.Close()
		res := a.do(newRequest(t, http.MethodGet, server.URL, nil))
		g := <-got
		if err, _ := g[0].(error); !errors.Is(err, http.ErrNotSupported) {
			t.Errorf("the flush answered %v, not ErrNotSupported", g[0])
		}
		if res.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("answered %d, not the handler's 503", res.StatusCode)
		}
		if c := xsrfCookie(res.Response); c == nil || c.Value != g[1] {
			t.Errorf("XSRF-TOKEN %v, want the value after the sign-in", c)
		}
		if sent := res.Header.Values("Set-Cookie"); len(sent) != 2 {
			t.Errorf("Set-Cookie %q, want the session cookie and one XSRF-TOKEN", sent)
		}
	})

	t.Run("should take deadlines without setting XSRF-TOKEN or sending, and refuse a hijack", func(t *testing.T) {
		a := newApp(t)
		got := make(chan [3]error, 1)
		var after string
		server := a.checked(func(w http.ResponseWriter, r *http.Request) {
			rc := http.NewResponseController(w)
			write := rc.SetWriteDeadline(time.Now().Add(time.Minute))
			read := rc.SetReadDeadline(time.Now().Add(time.Minute))
			if err := session.From(r).SignIn(r.Context(), 7); err != nil {
				t.Error(err)
			}
			after = a.m.XSRFToken(r).Value
			w.Header().Set("X-After-Deadlines", "set")
			_, _, hijack := rc.Hijack()
			got <- [3]error{write, read, hijack}
		})
		res := a.do(newRequest(t, http.MethodGet, server.URL, nil))
		errs := <-got
		if errs[0] != nil || errs[1] != nil {
			t.Errorf("SetWriteDeadline %v, SetReadDeadline %v", errs[0], errs[1])
		}
		if !errors.Is(errs[2], http.ErrNotSupported) {
			t.Errorf("Hijack answered %v, not ErrNotSupported", errs[2])
		}
		if res.Header.Get("X-After-Deadlines") != "set" {
			t.Error("a deadline sent the headers")
		}
		if c := xsrfCookie(res.Response); c == nil || c.Value != after {
			t.Errorf("XSRF-TOKEN %v doesn't carry the token after the sign-in", c)
		}
	})
}

func (a *app) checked(handler http.HandlerFunc) *httptest.Server {
	server := httptest.NewServer(a.m.Around(forgery.Check(a.m, handler)))
	a.t.Cleanup(server.Close)

	return server
}

type fetched struct {
	res *http.Response
	err error
}

func fetch(req *http.Request) <-chan fetched {
	answered := make(chan fetched, 1)
	go func() {
		res, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
		answered <- fetched{res, err}
	}()

	return answered
}

// headersWhileHeld waits for an answer whose handler is still held, and fails the test if its
// headers don't arrive.
func headersWhileHeld(t *testing.T, answered <-chan fetched) *http.Response {
	t.Helper()
	select {
	case f := <-answered:
		if f.err != nil {
			t.Fatal(f.err)
		}
		t.Cleanup(func() { _ = f.res.Body.Close() })

		return f.res
	case <-time.After(2 * time.Second):
		t.Fatal("no headers arrived while the handler was still running")

		return nil
	}
}

// noFlush is a writer a flush can't reach through: no Flush, no FlushError, no Unwrap.
type noFlush struct{ http.ResponseWriter }
