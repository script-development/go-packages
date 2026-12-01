package oauthclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const userBody = `{"id":42,"name":"Ada Example","email":"ada@example.test"}`

func guardAnswering(t *testing.T, h http.HandlerFunc, o GuardOptions) (*Guard, *seen, *bytes.Buffer) {
	t.Helper()
	c, s, logs := serverAnswering(t, h)
	if o.SessionCookie == "" {
		o.SessionCookie = "app_session"
	}
	if o.Timeout == 0 {
		o.Timeout = 300 * time.Millisecond
	}
	g, err := c.Guard(o)
	if err != nil {
		t.Fatal(err)
	}

	return g, s, logs
}

func bearerRequest(token string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/things", nil)
	r.Header.Set("Authorization", "Bearer "+token)

	return r
}

func through(g *Guard, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	g.Either(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := BearerUser(r)
		if !ok {
			u.OAuthID = "none"
		}
		_, _ = io.WriteString(w, "bearer "+u.OAuthID)
	}), http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "session")
	})).ServeHTTP(w, r)

	return w
}

func TestGuard(t *testing.T) {
	t.Run("should let a 200's user through to the bearer handler, asking with the bearer and JSON", func(t *testing.T) {
		g, s, _ := guardAnswering(t, answering(200, userBody), GuardOptions{})

		w := through(g, bearerRequest(token))
		if w.Code != 200 || w.Body.String() != "bearer 42" {
			t.Fatalf("got %d %q", w.Code, w.Body.String())
		}
		if r := s.calls[0]; r.URL.Path != "/api/user" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Accept") != "application/json" {
			t.Errorf("asked %s with %q and Accept %q", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Accept"))
		}
		user, err := g.Check(context.Background(), token)
		if err != nil || user != (User{OAuthID: "42", Name: "Ada Example", Email: "ada@example.test"}) {
			t.Errorf("Check gave %+v, %v", user, err)
		}
	})

	t.Run("should answer 401 to a 401 or a 403, and 503 to a 5xx", func(t *testing.T) {
		for status, want := range map[int]int{401: 401, 403: 401, 500: 503, 502: 503, 503: 503} {
			g, _, _ := guardAnswering(t, answering(status, userBody), GuardOptions{})

			w := through(g, bearerRequest(token))
			body := `{"message":"Unauthenticated."}`
			if want == 503 {
				body = `{"message":"Service Unavailable"}`
			}
			if w.Code != want || w.Body.String() != body || w.Header().Get("Content-Type") != "application/json" {
				t.Errorf("a %d answered %d %q %q", status, w.Code, w.Header().Get("Content-Type"), w.Body.String())
			}
		}
	})

	t.Run("should answer 503 to every other answer", func(t *testing.T) {
		for name, h := range map[string]http.HandlerFunc{
			"a 201":                   answering(201, userBody),
			"a 204":                   answering(204, ""),
			"a 302":                   func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/elsewhere", http.StatusFound) },
			"a 404":                   answering(404, userBody),
			"a 429":                   answering(429, userBody),
			"a page":                  answering(200, `<html>not json</html>`),
			"a list":                  answering(200, `[1]`),
			"null":                    answering(200, `null`),
			"no email":                answering(200, `{"id":42,"name":"Ada Example"}`),
			"an id list":              answering(200, `{"id":[42],"name":"Ada Example","email":"ada@example.test"}`),
			"a user too long":         answering(200, `{"id":42,"name":"`+strings.Repeat("x", maxAnswer)+`","email":"ada@example.test"}`),
			"a user, then too long":   answering(200, userBody+strings.Repeat(" ", maxAnswer)),
			"a user, then text":       answering(200, userBody+" not-json"),
			"a user, then another":    answering(200, userBody+` {"id":7,"name":"N","email":"n@example.test"}`),
			"a hang past the timeout": func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
			"a 200 cut off past the timer": func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			},
		} {
			g, _, _ := guardAnswering(t, h, GuardOptions{TTL: time.Minute})
			if w := through(g, bearerRequest(token)); w.Code != 503 {
				t.Errorf("%s answered %d %q", name, w.Code, w.Body.String())
			}
			if user, err := g.Check(context.Background(), token); !errors.Is(err, ErrUnavailable) {
				t.Errorf("%s gave %+v, %v", name, user, err)
			}
		}
	})

	t.Run("should take a user followed by whitespace alone, and log any other answer as malformed", func(t *testing.T) {
		g, _, _ := guardAnswering(t, answering(200, userBody+" \r\n\t"), GuardOptions{})
		if user, err := g.Check(context.Background(), token); err != nil || user.OAuthID != "42" {
			t.Errorf("gave %+v, %v", user, err)
		}

		g, _, logs := guardAnswering(t, answering(200, userBody+"x"), GuardOptions{})
		_, _ = g.Check(context.Background(), token)
		if !strings.Contains(logs.String(), "outcome=unavailable:malformed") {
			t.Errorf("logged %s", logs.String())
		}
	})

	t.Run("should answer 503 when the server hangs past the timeout, never 200", func(t *testing.T) {
		g, _, logs := guardAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			_, _ = io.WriteString(w, userBody)
		}, GuardOptions{})

		started := time.Now()
		w := through(g, bearerRequest(token))
		if w.Code != 503 || time.Since(started) > 2*time.Second || !strings.Contains(logs.String(), "outcome=unavailable:timeout") {
			t.Errorf("a hang answered %d after %v and logged %s", w.Code, time.Since(started), logs.String())
		}
	})

	t.Run("should answer 503 when the server refuses the connection", func(t *testing.T) {
		listener, _ := net.Listen("tcp", "127.0.0.1:0")
		addr := listener.Addr().String()
		_ = listener.Close()
		var logs bytes.Buffer
		g, _ := New(Options{URL: "http://" + addr, Logger: slog.New(slog.NewTextHandler(&logs, nil))}).Guard(GuardOptions{SessionCookie: "app_session"})

		if w := through(g, bearerRequest(token)); w.Code != 503 || !strings.Contains(logs.String(), "outcome=unavailable:refused") {
			t.Errorf("answered %d and logged %s", w.Code, logs.String())
		}
	})

	t.Run("should give a timeout of zero or less the default 2 s", func(t *testing.T) {
		for _, timeout := range []time.Duration{0, -1, -10 * time.Second} {
			g, _ := New(Options{}).Guard(GuardOptions{SessionCookie: "app_session", Timeout: timeout})
			if g.http.Timeout != 2*time.Second {
				t.Errorf("a timeout of %v is %v", timeout, g.http.Timeout)
			}
		}
		g, _ := New(Options{}).Guard(GuardOptions{SessionCookie: "app_session", Timeout: time.Second})
		if g.http.Timeout != time.Second {
			t.Errorf("a timeout of 1s is %v", g.http.Timeout)
		}
	})

	t.Run("should never follow a redirect", func(t *testing.T) {
		var reached atomic.Bool
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			reached.Store(true)
			_, _ = io.WriteString(w, userBody)
		}))
		t.Cleanup(other.Close)

		for _, to := range []string{other.URL + "/api/user", "/api/user/again"} {
			g, s, logs := guardAnswering(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/user" {
					http.Redirect(w, r, to, http.StatusTemporaryRedirect)

					return
				}
				_, _ = io.WriteString(w, userBody)
			}, GuardOptions{})

			if w := through(g, bearerRequest(token)); w.Code != 503 || reached.Load() || len(s.calls) != 1 || !strings.Contains(logs.String(), "outcome=unavailable:redirect token="+Fingerprint(token)+" status=307") {
				t.Errorf("a redirect to %s answered %d after %d calls, reaching the other server: %v; logged %s", to, w.Code, len(s.calls), reached.Load(), logs.String())
			}
		}
	})

	t.Run("should log the status of an answer it can't take", func(t *testing.T) {
		g, _, logs := guardAnswering(t, answering(429, userBody), GuardOptions{})
		_, _ = g.Check(context.Background(), token)

		if !strings.Contains(logs.String(), "outcome=unavailable:status token="+Fingerprint(token)+" status=429") {
			t.Errorf("logged %s", logs.String())
		}
	})

	t.Run("should refuse a token that isn't well formed without asking", func(t *testing.T) {
		g, s, _ := guardAnswering(t, answering(200, userBody), GuardOptions{})

		for _, bad := range []string{"", "two words", "tab\there", "nul\x00", "del\x7f", "é", strings.Repeat("x", maxToken+1)} {
			if user, err := g.Check(context.Background(), bad); !errors.Is(err, ErrRefused) {
				t.Errorf("%q gave %+v, %v", bad, user, err)
			}
		}
		for name, header := range map[string][]string{
			"no token":       {"Bearer"},
			"an empty token": {"Bearer "},
			"two spaces":     {"Bearer  " + token},
			"two headers":    {"Bearer " + token, "Bearer " + token},
		} {
			r := httptest.NewRequest(http.MethodGet, "/api/things", nil)
			r.Header["Authorization"] = header
			if w := through(g, r); w.Code != 401 {
				t.Errorf("%s answered %d %q", name, w.Code, w.Body.String())
			}
		}
		if len(s.calls) != 0 {
			t.Errorf("asked the server %d times", len(s.calls))
		}

		if _, err := g.Check(context.Background(), strings.Repeat("x", maxToken)); err != nil || len(s.calls) != 1 {
			t.Errorf("a token of %d bytes gave %v", maxToken, err)
		}
	})

	t.Run("should hand every request but a bearer without a session cookie to the session handler, untouched", func(t *testing.T) {
		g, s, _ := guardAnswering(t, answering(200, userBody), GuardOptions{})

		for name, r := range map[string]*http.Request{
			"a session cookie and a bearer": func() *http.Request {
				r := bearerRequest(token)
				r.AddCookie(&http.Cookie{Name: "app_session", Value: "anything"})

				return r
			}(),
			"an empty session cookie and a bearer": func() *http.Request {
				r := bearerRequest(token)
				r.Header.Set("Cookie", "app_session=")

				return r
			}(),
			"no credentials": httptest.NewRequest(http.MethodGet, "/api/things", nil),
			"basic":          func() *http.Request { r := bearerRequest(""); r.Header.Set("Authorization", "Basic eDp5"); return r }(),
			"bearer glued":   func() *http.Request { r := bearerRequest(""); r.Header.Set("Authorization", "Bearer"+token); return r }(),
		} {
			if w := through(g, r); w.Code != 200 || w.Body.String() != "session" {
				t.Errorf("%s answered %d %q", name, w.Code, w.Body.String())
			}
		}
		if len(s.calls) != 0 {
			t.Errorf("asked the server %d times", len(s.calls))
		}
	})

	t.Run("should judge a bearer of any case, beside other cookies, by the bearer alone and set no cookie", func(t *testing.T) {
		g, s, _ := guardAnswering(t, answering(200, userBody), GuardOptions{})
		r := bearerRequest(token)
		r.Header.Set("Authorization", "bEaReR "+token)
		r.AddCookie(&http.Cookie{Name: "other", Value: "x"})

		w := through(g, r)
		if w.Code != 200 || w.Body.String() != "bearer 42" || len(s.calls) != 1 || w.Header().Values("Set-Cookie") != nil {
			t.Errorf("answered %d %q after %d calls, setting %q", w.Code, w.Body.String(), len(s.calls), w.Header().Values("Set-Cookie"))
		}
	})

	t.Run("should need the session cookie's name", func(t *testing.T) {
		if g, err := New(Options{}).Guard(GuardOptions{}); err == nil {
			t.Errorf("made %+v", g)
		}
	})
}

func TestBearerOnly(t *testing.T) {
	t.Run("should hold to the rule forgery skips its check on", func(t *testing.T) {
		for _, c := range []struct {
			authorization, cookie string
			want                  bool
		}{
			{"Bearer x", "", true},
			{"bearer x", "", true},
			{"BEARER", "", true},
			{"Bearer x", "other=1", true},
			{"Bearer x", "app_session=1", false},
			{"Bearer x", "app_session=", false},
			{"Basic x", "", false},
			{"Bearerx", "", false},
			{"", "", false},
		} {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if c.authorization != "" {
				r.Header.Set("Authorization", c.authorization)
			}
			if c.cookie != "" {
				r.Header.Set("Cookie", c.cookie)
			}
			if got := bearerOnly(r, "app_session"); got != c.want {
				t.Errorf("%q with cookie %q is %v", c.authorization, c.cookie, got)
			}
		}
	})
}

func TestGuardCache(t *testing.T) {
	t.Run("should never take one token's entry for another's with the same fingerprint", func(t *testing.T) {
		granted, refused := "example-bearer-token-37026", "example-bearer-token-67629"
		if Fingerprint(granted) != Fingerprint(refused) || sha256.Sum256([]byte(granted)) == sha256.Sum256([]byte(refused)) {
			t.Fatalf("the pair doesn't share a fingerprint alone")
		}
		g, s, _ := guardAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "Bearer "+granted {
				_, _ = io.WriteString(w, userBody)

				return
			}
			w.WriteHeader(401)
		}, GuardOptions{TTL: time.Minute})

		if _, err := g.Check(context.Background(), granted); err != nil {
			t.Fatal(err)
		}
		if w := through(g, bearerRequest(refused)); w.Code != 401 || len(s.calls) != 2 {
			t.Errorf("the second token answered %d after %d calls", w.Code, len(s.calls))
		}
	})

	t.Run("should refuse a revoked token once its entry expires, however often it was hit", func(t *testing.T) {
		var revoked atomic.Bool
		g, s, _ := guardAnswering(t, func(w http.ResponseWriter, _ *http.Request) {
			if revoked.Load() {
				w.WriteHeader(401)

				return
			}
			_, _ = io.WriteString(w, userBody)
		}, GuardOptions{TTL: time.Second})

		if _, err := g.Check(context.Background(), "another-token"); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		if _, err := g.Check(context.Background(), token); err != nil {
			t.Fatal(err)
		}
		primed := time.Now()
		revoked.Store(true)

		hits := 0
		for time.Since(primed) < 1300*time.Millisecond {
			began := time.Since(primed)
			_, err := g.Check(context.Background(), token)
			switch {
			case err == nil && began >= time.Second:
				t.Fatalf("granted %v after the entry was stored", began)
			case err == nil:
				hits++
			case !errors.Is(err, ErrRefused):
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
		}
		if _, err := g.Check(context.Background(), token); !errors.Is(err, ErrRefused) || hits < 5 {
			t.Errorf("after %d hits the token gives %v", hits, err)
		}
		if n := len(s.calls); n < 3 {
			t.Errorf("asked the server %d times", n)
		}
	})

	t.Run("should cache no failure", func(t *testing.T) {
		for _, first := range []http.HandlerFunc{answering(401, ""), answering(403, ""), answering(500, ""), answering(200, "{}")} {
			var calls atomic.Int32
			g, _, _ := guardAnswering(t, func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					first(w, r)

					return
				}
				_, _ = io.WriteString(w, userBody)
			}, GuardOptions{TTL: time.Minute})

			_, err := g.Check(context.Background(), token)
			if user, again := g.Check(context.Background(), token); err == nil || again != nil || user.OAuthID != "42" {
				t.Errorf("a failure %v was followed by %+v, %v", err, user, again)
			}
		}
	})

	t.Run("should cap the TTL at 60 s, and cache nothing at zero or less", func(t *testing.T) {
		for ttl, want := range map[time.Duration]time.Duration{61 * time.Second: time.Minute, time.Hour: time.Minute, 30 * time.Second: 30 * time.Second} {
			if g, _ := New(Options{}).Guard(GuardOptions{SessionCookie: "app_session", TTL: ttl}); g.ttl != want {
				t.Errorf("a TTL of %v is %v", ttl, g.ttl)
			}
		}
		for _, ttl := range []time.Duration{0, -time.Second} {
			g, s, _ := guardAnswering(t, answering(200, userBody), GuardOptions{TTL: ttl})
			_, _ = g.Check(context.Background(), token)
			_, _ = g.Check(context.Background(), token)
			if len(s.calls) != 2 || entries(g) != 0 {
				t.Errorf("a TTL of %v asked %d times and holds %d", ttl, len(s.calls), entries(g))
			}
		}
	})

	t.Run("should ask the server for every token a full cache can't hold", func(t *testing.T) {
		g, s, _ := guardAnswering(t, answering(200, userBody), GuardOptions{TTL: time.Minute, MaxEntries: 1})

		for _, tok := range []string{"first-token", "second-token", "second-token", "first-token"} {
			if _, err := g.Check(context.Background(), tok); err != nil {
				t.Fatal(err)
			}
		}
		if len(s.calls) != 3 || entries(g) != 1 {
			t.Errorf("asked %d times and holds %d", len(s.calls), entries(g))
		}
		if g, _ := New(Options{}).Guard(GuardOptions{SessionCookie: "app_session"}); g.maxEntries != 10_000 {
			t.Errorf("the default bound is %d", g.maxEntries)
		}
	})

	t.Run("should drop expired entries from memory with no further requests", func(t *testing.T) {
		g, _, _ := guardAnswering(t, answering(200, userBody), GuardOptions{TTL: 100 * time.Millisecond})

		_, _ = g.Check(context.Background(), "first-token")
		time.Sleep(50 * time.Millisecond)
		_, _ = g.Check(context.Background(), "second-token")
		if n := entries(g); n != 2 {
			t.Fatalf("holds %d entries", n)
		}
		time.Sleep(350 * time.Millisecond)
		if n := entries(g); n != 0 {
			t.Fatalf("holds %d entries", n)
		}

		_, _ = g.Check(context.Background(), "third-token")
		time.Sleep(250 * time.Millisecond)
		if n := entries(g); n != 0 {
			t.Errorf("holds %d entries after the cache emptied once", n)
		}
	})

	t.Run("should answer a cached token while the server holds another's request", func(t *testing.T) {
		asked, release := make(chan struct{}), make(chan struct{})
		g, _, _ := guardAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "Bearer slow-token" {
				close(asked)
				<-release
			}
			_, _ = io.WriteString(w, userBody)
		}, GuardOptions{TTL: time.Minute, Timeout: 5 * time.Second})
		if _, err := g.Check(context.Background(), token); err != nil {
			t.Fatal(err)
		}

		slow := make(chan error)
		go func() {
			_, err := g.Check(context.Background(), "slow-token")
			slow <- err
		}()
		<-asked
		hit := make(chan error)
		go func() {
			_, err := g.Check(context.Background(), token)
			hit <- err
		}()
		select {
		case err := <-hit:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Error("the cached token waited on the other token's request")
		}
		close(release)
		if err := <-slow; err != nil {
			t.Error(err)
		}
	})

	t.Run("should never let an earlier ask's grant undo a later ask's refusal, however they land", func(t *testing.T) {
		for _, c := range []struct {
			name         string
			second       int
			secondFirst  bool
			want         error
			wantAskCount int32
		}{
			{"a grant, then a later refusal", 401, false, ErrRefused, 3},
			{"a later refusal, then the earlier grant", 401, true, ErrRefused, 3},
			{"a grant, then a later grant", 200, false, nil, 2},
			{"a later grant, then the earlier grant", 200, true, nil, 2},
		} {
			entered := []chan struct{}{make(chan struct{}), make(chan struct{})}
			release := []chan struct{}{make(chan struct{}), make(chan struct{})}
			var calls atomic.Int32
			g, _, _ := guardAnswering(t, func(w http.ResponseWriter, _ *http.Request) {
				n := calls.Add(1)
				if n <= 2 {
					close(entered[n-1])
					<-release[n-1]
				}
				if n > 1 && c.second == 401 {
					w.WriteHeader(401)

					return
				}
				_, _ = io.WriteString(w, userBody)
			}, GuardOptions{TTL: time.Minute, Timeout: 5 * time.Second})

			done := []chan error{make(chan error, 1), make(chan error, 1)}
			for i := range 2 {
				go func() {
					_, err := g.Check(context.Background(), token)
					done[i] <- err
				}()
				<-entered[i]
			}
			order := []int{0, 1}
			if c.secondFirst {
				order = []int{1, 0}
			}
			for _, i := range order {
				close(release[i])
				<-done[i]
			}

			user, err := g.Check(context.Background(), token)
			if !errors.Is(err, c.want) || (err == nil && user.OAuthID != "42") || calls.Load() != c.wantAskCount {
				t.Errorf("%s: the next check gave %+v, %v after %d asks", c.name, user, err, calls.Load())
			}
		}
	})

	t.Run("should never give a later ask an earlier send time, however the two are scheduled", func(t *testing.T) {
		g, _ := New(Options{}).Guard(GuardOptions{SessionCookie: "app_session", TTL: time.Minute})
		reading, resume := make(chan struct{}), make(chan struct{})
		var first atomic.Bool
		g.now = func() time.Time {
			if first.CompareAndSwap(false, true) {
				close(reading)
				<-resume
			}

			return time.Now()
		}

		type begun struct {
			seq   uint64
			asked time.Time
		}
		paused, other := make(chan begun, 1), make(chan begun, 1)
		go func() {
			seq, asked := g.begin()
			paused <- begun{seq, asked}
		}()
		<-reading
		go func() {
			seq, asked := g.begin()
			other <- begun{seq, asked}
		}()
		var b begun
		done := false
		select {
		case b = <-other:
			done = true
		case <-time.After(100 * time.Millisecond):
		}
		time.Sleep(10 * time.Millisecond)
		close(resume)
		a := <-paused
		if !done {
			b = <-other
		}

		if a.seq > b.seq {
			a, b = b, a
		}
		if b.asked.Before(a.asked) {
			t.Errorf("ask %d was sent at %v, before ask %d at %v", b.seq, b.asked, a.seq, a.asked)
		}
	})

	t.Run("should store no earlier ask's grant once a full cache couldn't keep a later refusal", func(t *testing.T) {
		g, _ := New(Options{}).Guard(GuardOptions{SessionCookie: "app_session", TTL: time.Minute, MaxEntries: 1})
		other, key := sha256.Sum256([]byte("other-token")), sha256.Sum256([]byte(token))
		now := time.Now()

		g.store(other, entry{user: User{OAuthID: "7"}, asked: now, seq: 1})
		g.store(key, entry{refused: true, asked: now, seq: 3})
		delete(g.cache, other)
		g.store(key, entry{user: User{OAuthID: "42"}, asked: now, seq: 2})
		if _, ok := g.cached(key); ok {
			t.Errorf("an earlier grant was stored: %+v", g.cache[key])
		}
		g.store(key, entry{user: User{OAuthID: "42"}, asked: now, seq: 4})
		if user, ok := g.cached(key); !ok || user.OAuthID != "42" {
			t.Errorf("a later grant wasn't stored: %+v", g.cache[key])
		}
	})

	t.Run("should serve no refusal it keeps, and drop it once expired", func(t *testing.T) {
		g, s, _ := guardAnswering(t, answering(401, ""), GuardOptions{TTL: 100 * time.Millisecond})

		for range 2 {
			if _, err := g.Check(context.Background(), token); !errors.Is(err, ErrRefused) {
				t.Fatal(err)
			}
		}
		if len(s.calls) != 2 || entries(g) != 1 {
			t.Errorf("asked %d times and holds %d", len(s.calls), entries(g))
		}
		time.Sleep(250 * time.Millisecond)
		if n := entries(g); n != 0 {
			t.Errorf("holds %d entries", n)
		}
	})
}

func entries(g *Guard) int {
	g.mu.Lock()
	defer g.mu.Unlock()

	return len(g.cache)
}

func TestGuardLeaks(t *testing.T) {
	t.Run("should keep the token, its digest and the user out of every log line, error and answer", func(t *testing.T) {
		digest := sha256.Sum256([]byte(token))
		secrets := []string{token, token[:12], hex.EncodeToString(digest[:]), "Ada Example", "ada@example.test"}
		var out strings.Builder

		for _, h := range []http.HandlerFunc{
			answering(200, userBody),
			answering(401, userBody),
			answering(403, userBody),
			answering(500, userBody),
			answering(429, token),
			answering(200, `{"id":42,"name":"Ada Example"}`),
			answering(200, token),
			func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/"+token, http.StatusFound) },
			func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		} {
			g, _, logs := guardAnswering(t, h, GuardOptions{TTL: time.Minute})
			for range 2 {
				_, err := g.Check(context.Background(), token)
				out.WriteString(fmtErr(err))
				w := through(g, bearerRequest(token))
				out.WriteString(w.Body.String() + strings.Join(w.Header().Values("Set-Cookie"), ""))
			}
			out.WriteString(logs.String())
		}

		var logs bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logs, nil))
		listener, _ := net.Listen("tcp", "127.0.0.1:0")
		addr := listener.Addr().String()
		_ = listener.Close()
		for _, url := range []string{"http://" + addr, "http://[::1"} {
			g, _ := New(Options{URL: url, Logger: logger}).Guard(GuardOptions{SessionCookie: "app_session"})
			_, err := g.Check(context.Background(), token)
			out.WriteString(fmtErr(err))
			out.WriteString(through(g, bearerRequest(token)).Body.String())
		}
		cancelled, cancel := context.WithCancel(context.Background())
		cancel()
		g, _, _ := guardAnswering(t, answering(200, userBody), GuardOptions{})
		g.client.logger = logger
		_, err := g.Check(cancelled, token)
		out.WriteString(fmtErr(err))
		_, err = g.Check(context.Background(), token+"\n")
		out.WriteString(fmtErr(err) + logs.String())

		for _, want := range []string{"outcome=granted", "outcome=cached", "outcome=refused", "outcome=unavailable:status", "outcome=unavailable:malformed", "outcome=unavailable:redirect", "outcome=unavailable:timeout", "outcome=unavailable:refused", "outcome=unavailable:request", "outcome=unavailable:cancelled", "outcome=malformed", "token=" + Fingerprint(token)} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("no path logged %s", want)
			}
		}
		for _, secret := range secrets {
			if strings.Contains(out.String(), secret) {
				t.Errorf("%q leaked into %s", secret, out.String())
			}
		}
	})
}

func fmtErr(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}
