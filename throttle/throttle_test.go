package throttle

import (
	"context"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct{ ns atomic.Int64 }

func clockAt(t time.Time) *clock {
	c := &clock{}
	c.set(t)

	return c
}

func (c *clock) set(t time.Time) { c.ns.Store(t.UnixNano()) }
func (c *clock) now() time.Time  { return time.Unix(0, c.ns.Load()) }

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}

func headerUser(r *http.Request) (string, bool) {
	id := r.Header.Get("X-Recorder-User")

	return id, id != ""
}

func requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := headerUser(r); !ok {
			w.WriteHeader(http.StatusUnauthorized)

			return
		}
		next.ServeHTTP(w, r)
	})
}

var ok = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

func get(h http.Handler, path, ip, user string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = ip + ":40000"
	if user != "" {
		r.Header.Set("X-Recorder-User", user)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)

	return w
}

func rateHeaders(w *httptest.ResponseRecorder) map[string]string {
	got := map[string]string{}
	for _, name := range []string{"x-ratelimit-limit", "x-ratelimit-remaining", "retry-after", "x-ratelimit-reset"} {
		if v := w.Header().Values(name); len(v) > 0 {
			got[name] = strings.Join(v, ", ")
		}
	}

	return got
}

type fixture struct {
	Start        time.Time         `json:"start"`
	RecordedWith map[string]string `json:"recorded_with"`
	Sequences    []struct {
		Name     string `json:"name"`
		Requests []struct {
			AtMS    int64             `json:"at_ms"`
			Path    string            `json:"path"`
			IP      string            `json:"ip"`
			User    *int              `json:"user"`
			Status  int               `json:"status"`
			Headers map[string]string `json:"headers"`
			Body    string            `json:"body"`
		} `json:"requests"`
	} `json:"sequences"`
}

// routes are the recorder's. Laravel runs auth before the throttle on both of its auth routes,
// whatever order they declare.
func routes(l *Limiter) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/small", l.PerMinute(10)(ok))
	mux.Handle("/large", l.PerMinute(60)(ok))
	mux.Handle("/one", l.PerMinute(1)(ok))
	mux.Handle("/refused", l.PerMinute(10)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
	})))
	mux.Handle("/throttle-then-auth", requireUser(l.PerMinute(3)(ok)))
	mux.Handle("/auth-then-throttle", requireUser(l.PerMinute(3)(ok)))

	return mux
}

func TestRecorded(t *testing.T) {
	b, err := os.ReadFile("testdata/throttle.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"laravel/framework": "v13.43.0", "php": "8.5.12", "cache_store": "file"}
	for k, v := range want {
		if f.RecordedWith[k] != v {
			t.Fatalf("the fixture was recorded with %s %q, not %q", k, f.RecordedWith[k], v)
		}
	}
	for _, s := range f.Sequences {
		t.Run("should answer "+s.Name+" as Laravel does", func(t *testing.T) {
			c := clockAt(f.Start)
			mux := routes(newLimiter(Options{User: headerUser, ClientIP: remoteIP}, c.now))
			for i, row := range s.Requests {
				c.set(f.Start.Add(time.Duration(row.AtMS) * time.Millisecond))
				user := ""
				if row.User != nil {
					user = strconv.Itoa(*row.User)
				}
				w := get(mux, row.Path, row.IP, user)
				if w.Code != row.Status {
					t.Fatalf("request %d at %d ms: status %d, Laravel's %d", i, row.AtMS, w.Code, row.Status)
				}
				wantHeaders := maps.Clone(row.Headers)
				delete(wantHeaders, "content-type")
				got := rateHeaders(w)
				if !maps.Equal(got, wantHeaders) {
					t.Fatalf("request %d at %d ms: headers %v, Laravel's %v", i, row.AtMS, got, wantHeaders)
				}
				if row.Status == http.StatusTooManyRequests {
					if ct := w.Header().Get("Content-Type"); ct != row.Headers["content-type"] {
						t.Fatalf("request %d at %d ms: Content-Type %q, Laravel's %q", i, row.AtMS, ct, row.Headers["content-type"])
					}
					if w.Body.String() != row.Body {
						t.Fatalf("request %d at %d ms: body %q, Laravel's %q", i, row.AtMS, w.Body.String(), row.Body)
					}
				}
			}
		})
	}
}

func TestSharedCounter(t *testing.T) {
	t.Run("should refuse the 11th call on the route of 10 while the route of 60 still passes", func(t *testing.T) {
		l := newLimiter(Options{ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now)
		small, large := l.PerMinute(10)(ok), l.PerMinute(60)(ok)
		for i := 1; i <= 10; i++ {
			if w := get(small, "/", "192.0.2.1", ""); w.Code != http.StatusOK {
				t.Fatalf("call %d on the route of 10: %d", i, w.Code)
			}
		}
		if w := get(small, "/", "192.0.2.1", ""); w.Code != http.StatusTooManyRequests {
			t.Fatalf("the 11th call on the route of 10: %d, not 429", w.Code)
		}
		w := get(large, "/", "192.0.2.1", "")
		if w.Code != http.StatusOK || w.Header().Get("X-RateLimit-Remaining") != "49" {
			t.Fatalf("the route of 60 after 10 calls: %d with %s left, not 200 with 49", w.Code, w.Header().Get("X-RateLimit-Remaining"))
		}
	})
}

func TestBoundaries(t *testing.T) {
	t.Run("should let the Nth call through and refuse the N+1th", func(t *testing.T) {
		for _, n := range []int{1, 2, 7} {
			h := newLimiter(Options{ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now).PerMinute(n)(ok)
			for i := 1; i <= n; i++ {
				w := get(h, "/", "192.0.2.1", "")
				if w.Code != http.StatusOK || w.Header().Get("X-RateLimit-Remaining") != strconv.Itoa(n-i) {
					t.Fatalf("limit %d, call %d: %d with %s left", n, i, w.Code, w.Header().Get("X-RateLimit-Remaining"))
				}
			}
			if w := get(h, "/", "192.0.2.1", ""); w.Code != http.StatusTooManyRequests {
				t.Fatalf("limit %d, call %d: %d, not 429", n, n+1, w.Code)
			}
		}
	})

	t.Run("should panic on a limit below 1", func(t *testing.T) {
		for _, n := range []int{0, -1} {
			func() {
				defer func() {
					if recover() == nil {
						t.Fatalf("PerMinute(%d) didn't panic", n)
					}
				}()
				newLimiter(Options{ClientIP: remoteIP}, time.Now).PerMinute(n)
			}()
		}
	})

	t.Run("should refuse options without ClientIP", func(t *testing.T) {
		if _, err := New(t.Context(), Options{User: headerUser}); err == nil {
			t.Fatal("New took options without ClientIP")
		}
	})

	t.Run("should key every request by its IP when no User is given", func(t *testing.T) {
		h := newLimiter(Options{ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now).PerMinute(1)(ok)
		get(h, "/", "192.0.2.1", "7")
		if w := get(h, "/", "192.0.2.1", "8"); w.Code != http.StatusTooManyRequests {
			t.Fatalf("a second call from the IP: %d, not 429", w.Code)
		}
	})
	t.Run("should keep a user's counter apart from an IP's that reads alike", func(t *testing.T) {
		h := newLimiter(Options{User: headerUser, ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now).PerMinute(1)(ok)
		get(h, "/", "192.0.2.1", "")
		if w := get(h, "/", "198.51.100.2", "192.0.2.1"); w.Code != http.StatusOK {
			t.Fatalf("the user's first call: %d, not 200", w.Code)
		}
	})
}

func TestOrder(t *testing.T) {
	t.Run("should not count a guest that authentication outside it refuses", func(t *testing.T) {
		l := newLimiter(Options{User: headerUser, ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now)
		guarded, open := requireUser(l.PerMinute(3)(ok)), l.PerMinute(3)(ok)
		for i := range 4 {
			if w := get(guarded, "/", "192.0.2.1", ""); w.Code != http.StatusUnauthorized || len(rateHeaders(w)) != 0 {
				t.Fatalf("guest call %d: %d with %v", i+1, w.Code, rateHeaders(w))
			}
		}
		if w := get(open, "/", "192.0.2.1", ""); w.Header().Get("X-RateLimit-Remaining") != "2" {
			t.Fatalf("the guest's first counted call left %s, not 2", w.Header().Get("X-RateLimit-Remaining"))
		}
	})

	t.Run("should count a guest that authentication inside it refuses", func(t *testing.T) {
		l := newLimiter(Options{User: headerUser, ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now)
		h := l.PerMinute(3)(requireUser(ok))
		for i := range 3 {
			w := get(h, "/", "192.0.2.1", "")
			if w.Code != http.StatusUnauthorized || w.Header().Get("X-RateLimit-Remaining") != strconv.Itoa(2-i) {
				t.Fatalf("guest call %d: %d with %v", i+1, w.Code, rateHeaders(w))
			}
		}
		if w := get(h, "/", "192.0.2.1", ""); w.Code != http.StatusTooManyRequests {
			t.Fatalf("guest call 4: %d, not 429", w.Code)
		}
	})
}

func TestConcurrent(t *testing.T) {
	t.Run("should let no more through on one key than the limit", func(t *testing.T) {
		const limit, goroutines, each = 50, 100, 10
		h := newLimiter(Options{User: headerUser, ClientIP: remoteIP}, clockAt(time.Unix(1767225600, 0)).now).PerMinute(limit)(ok)
		var passed, refused atomic.Int64
		var wg sync.WaitGroup
		for range goroutines {
			wg.Go(func() {
				for range each {
					switch get(h, "/", "192.0.2.1", "7").Code {
					case http.StatusOK:
						passed.Add(1)
					case http.StatusTooManyRequests:
						refused.Add(1)
					}
				}
			})
		}
		wg.Wait()
		if passed.Load() != limit || refused.Load() != goroutines*each-limit {
			t.Fatalf("%d passed and %d were refused, not %d and %d", passed.Load(), refused.Load(), limit, goroutines*each-limit)
		}
	})
}

func size(l *Limiter) int {
	l.mu.Lock()
	defer l.mu.Unlock()

	return len(l.cur) + len(l.prev)
}

func TestExpiry(t *testing.T) {
	start := time.Unix(1767225600, 0)

	t.Run("should drop a window nobody counts again at the second rotation", func(t *testing.T) {
		c := clockAt(start)
		l := newLimiter(Options{ClientIP: remoteIP}, c.now)
		get(l.PerMinute(1)(ok), "/", "192.0.2.1", "")
		for i, at := range []time.Duration{window, 2 * window} {
			c.set(start.Add(at))
			l.rotate()
			if want := 1 - i; size(l) != want {
				t.Fatalf("after rotation %d: %d windows, not %d", i+1, size(l), want)
			}
		}
	})

	t.Run("should keep counting a live window a rotation moved aside", func(t *testing.T) {
		c := clockAt(start)
		l := newLimiter(Options{ClientIP: remoteIP}, c.now)
		h := l.PerMinute(2)(ok)
		c.set(start.Add(55 * time.Second))
		get(h, "/", "192.0.2.1", "")
		c.set(start.Add(window))
		l.rotate()
		c.set(start.Add(70 * time.Second))
		if w := get(h, "/", "192.0.2.1", ""); w.Header().Get("X-RateLimit-Remaining") != "0" {
			t.Fatalf("the second call left %s, not 0", w.Header().Get("X-RateLimit-Remaining"))
		}
		c.set(start.Add(71 * time.Second))
		if w := get(h, "/", "192.0.2.1", ""); w.Code != http.StatusTooManyRequests {
			t.Fatalf("a third call in the window: %d, not 429", w.Code)
		}
	})

	t.Run("should not rotate within a window of the last rotation", func(t *testing.T) {
		c := clockAt(start)
		l := newLimiter(Options{ClientIP: remoteIP}, c.now)
		h := l.PerMinute(2)(ok)
		c.set(start.Add(time.Second))
		get(h, "/", "192.0.2.1", "")
		c.set(start.Add(30 * time.Second))
		l.rotate()
		c.set(start.Add(window))
		l.rotate()
		c.set(start.Add(60*time.Second + 500*time.Millisecond))
		if w := get(h, "/", "192.0.2.1", ""); w.Header().Get("X-RateLimit-Remaining") != "0" {
			t.Fatalf("the second call in a live window left %s, not 0", w.Header().Get("X-RateLimit-Remaining"))
		}
	})

	t.Run("should drop windows on its timer with no request", func(t *testing.T) {
		c := clockAt(start)
		l := newLimiter(Options{ClientIP: remoteIP}, c.now)
		get(l.PerMinute(1)(ok), "/", "192.0.2.1", "")
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() {
			l.expire(ctx, time.Millisecond)
			close(done)
		}()
		c.set(start.Add(window))
		deadline := time.Now().Add(10 * time.Second)
		for {
			l.mu.Lock()
			rotated := l.rotated.Equal(c.now())
			l.mu.Unlock()
			if rotated {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("the timer didn't rotate")
			}
			time.Sleep(time.Millisecond)
		}
		c.set(start.Add(2 * window))
		for size(l) != 0 {
			if time.Now().After(deadline) {
				t.Fatal("the timer didn't drop the window")
			}
			time.Sleep(time.Millisecond)
		}
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the timer didn't stop with its context")
		}
	})
}
