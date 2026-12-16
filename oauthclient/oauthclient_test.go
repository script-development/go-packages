package oauthclient

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const token = "a-very-secret-access-token"

type seen struct {
	mu    sync.Mutex
	calls []*http.Request
	forms []string
}

func (s *seen) record(r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, r.Clone(context.Background()))
	s.forms = append(s.forms, string(body))
}

func serverAnswering(t *testing.T, h http.HandlerFunc) (*Client, *seen, *bytes.Buffer) {
	t.Helper()
	s := &seen{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.record(r)
		h(w, r)
	}))
	t.Cleanup(server.Close)

	var logs bytes.Buffer
	c := New(Options{
		URL: server.URL, ClientID: "example-app", ClientSecret: "the-client-secret", RedirectURI: "http://127.0.0.1:8000/auth/callback",
		Logger: slog.New(slog.NewTextHandler(&logs, nil)), CheckTimeout: 300 * time.Millisecond, SignInTimeout: 300 * time.Millisecond,
	})

	return c, s, &logs
}

func answering(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func TestAuthorizeURL(t *testing.T) {
	t.Run("should send a user to the configured server's authorize endpoint, with its parameters in order", func(t *testing.T) {
		c := New(Options{URL: "https://auth.example.test", ClientID: "example-app", RedirectURI: "https://app.example.test/auth/callback"})

		want := "https://auth.example.test/oauth/authorize?client_id=example-app&redirect_uri=https%3A%2F%2Fapp.example.test%2Fauth%2Fcallback&response_type=code&state=abcDEF123"
		if got := c.AuthorizeURL("abcDEF123"); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	})
}

func TestExchange(t *testing.T) {
	t.Run("should post the code as a form, and take the tokens", func(t *testing.T) {
		c, s, _ := serverAnswering(t, answering(200, `{"access_token":"`+token+`","refresh_token":"the-refresh"}`))

		tokens, err := c.Exchange(context.Background(), "code-1")
		if err != nil || tokens != (Tokens{Access: token, Refresh: "the-refresh"}) {
			t.Fatalf("got %+v, %v", tokens, err)
		}
		r := s.calls[0]
		if r.Method != "POST" || r.URL.Path != "/oauth/token" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" || r.Header.Get("Accept") != "" {
			t.Errorf("sent %s %s %q accept %q", r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("Accept"))
		}
		if s.forms[0] != "client_id=example-app&client_secret=the-client-secret&code=code-1&grant_type=authorization_code&redirect_uri=http%3A%2F%2F127.0.0.1%3A8000%2Fauth%2Fcallback" {
			t.Errorf("sent the form %s", s.forms[0])
		}
	})

	t.Run("should fail on any answer but a 2xx object with a string access_token", func(t *testing.T) {
		for name, h := range map[string]http.HandlerFunc{
			"a 500":                  answering(500, `{"access_token":"x"}`),
			"a 400":                  answering(400, `{"error":"invalid_grant"}`),
			"a page":                 answering(200, `<html>not json</html>`),
			"no access_token":        answering(200, `{"refresh_token":"r"}`),
			"an access_token number": answering(200, `{"access_token":12}`),
			"a list":                 answering(200, `["x"]`),
			"null":                   answering(200, `null`),
			"too long":               answering(200, `{"access_token":"`+strings.Repeat("x", maxAnswer)+`"}`),
			"too long, though it starts as a good answer": answering(200, `{"access_token":"x"}`+strings.Repeat(" ", maxAnswer)),
			"a hang": func(w http.ResponseWriter, r *http.Request) {
				<-r.Context().Done()
			},
		} {
			c, _, _ := serverAnswering(t, h)
			if tokens, err := c.Exchange(context.Background(), "code-1"); err == nil {
				t.Errorf("%s gave %+v", name, tokens)
			}
		}
	})
}

func TestFetchUser(t *testing.T) {
	t.Run("should fetch the user with the bearer and no Accept", func(t *testing.T) {
		c, s, _ := serverAnswering(t, answering(200, `{"id":42,"name":"Ada Example","email":"ada@example.test","extra":true}`))

		user, err := c.FetchUser(context.Background(), token)
		if err != nil || user != (User{OAuthID: "42", Name: "Ada Example", Email: "ada@example.test"}) {
			t.Fatalf("got %+v, %v", user, err)
		}
		if r := s.calls[0]; r.URL.Path != "/api/user" || r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Accept") != "" {
			t.Errorf("sent %s with %q, accept %q", r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("Accept"))
		}
	})

	t.Run("should take the id as PHP's string cast does", func(t *testing.T) {
		for id, want := range map[string]string{`"abc"`: "abc", `42`: "42", `123456789012345678`: "123456789012345678", `7.5`: "7.5", `1e15`: "1.0E+15", `true`: "1", `false`: "", `null`: ""} {
			c, _, _ := serverAnswering(t, answering(200, `{"id":`+id+`,"name":"N","email":"n@example.test"}`))
			user, err := c.FetchUser(context.Background(), token)
			if err != nil || user.OAuthID != want {
				t.Errorf("id %s gave %q, %v; want %q", id, user.OAuthID, err, want)
			}
		}
	})

	t.Run("should fail on a user it can't take", func(t *testing.T) {
		for name, body := range map[string]string{
			"no id":          `{"name":"N","email":"n@example.test"}`,
			"an id list":     `{"id":[1],"name":"N","email":"n@example.test"}`,
			"no email":       `{"id":9,"name":"N"}`,
			"a number name":  `{"id":9,"name":5,"email":"n@example.test"}`,
			"a null email":   `{"id":9,"name":"N","email":null}`,
			"not an object":  `"not an object"`,
			"a refused user": ``,
		} {
			status := 200
			if body == "" {
				status = 401
			}
			c, _, _ := serverAnswering(t, answering(status, body))
			if user, err := c.FetchUser(context.Background(), token); err == nil {
				t.Errorf("%s gave %+v", name, user)
			}
		}
	})
}

func TestStillGrants(t *testing.T) {
	t.Run("should sign out only on a 401 or a 403, asking with the bearer and JSON", func(t *testing.T) {
		for status, want := range map[int]bool{200: true, 401: false, 403: false, 404: true, 500: true, 503: true} {
			c, s, _ := serverAnswering(t, answering(status, `{}`))
			if got := c.StillGrants(context.Background(), token); got != want {
				t.Errorf("a %d grants %v, want %v", status, got, want)
			}
			if r := s.calls[0]; r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Accept") != "application/json" {
				t.Errorf("asked with %q and Accept %q", r.Header.Get("Authorization"), r.Header.Get("Accept"))
			}
		}
	})

	t.Run("should let a user through when the server hangs past the check's timeout", func(t *testing.T) {
		c, _, logs := serverAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			w.WriteHeader(401)
		})

		started := time.Now()
		if !c.StillGrants(context.Background(), token) || time.Since(started) > 2*time.Second || !strings.Contains(logs.String(), "outcome=open:timeout") {
			t.Errorf("a hang took %v and logged %s", time.Since(started), logs.String())
		}
	})

	t.Run("should let a user through when the server refuses the connection", func(t *testing.T) {
		listener, _ := net.Listen("tcp", "127.0.0.1:0")
		addr := listener.Addr().String()
		_ = listener.Close()
		var logs bytes.Buffer
		c := New(Options{URL: "http://" + addr, Logger: slog.New(slog.NewTextHandler(&logs, nil))})

		if !c.StillGrants(context.Background(), token) || !strings.Contains(logs.String(), "outcome=open:refused") {
			t.Errorf("logged %s", logs.String())
		}
	})

	t.Run("should follow a redirect on the same host, as Guzzle does, and stop after 5", func(t *testing.T) {
		c, s, _ := serverAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/user" {
				http.Redirect(w, r, "/elsewhere", http.StatusFound)

				return
			}
			w.WriteHeader(401)
		})
		if c.StillGrants(context.Background(), token) || s.calls[1].Header.Get("Authorization") != "Bearer "+token {
			t.Errorf("a redirect to a 401 granted, or lost its bearer on the same host")
		}

		hops := 0
		c, _, logs := serverAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			hops++
			http.Redirect(w, r, "/again", http.StatusFound)
		})
		if !c.StillGrants(context.Background(), token) || hops != 6 || !strings.Contains(logs.String(), "outcome=open:redirects") {
			t.Errorf("a redirect loop made %d requests and logged %s", hops, logs.String())
		}
	})

	t.Run("should never send the bearer to another host a redirect names", func(t *testing.T) {
		var elsewhere http.Header
		other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			elsewhere = r.Header.Clone()
			w.WriteHeader(200)
		}))
		t.Cleanup(other.Close)
		otherURL := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)

		c, _, _ := serverAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, otherURL+"/api/user", http.StatusFound)
		})
		c.StillGrants(context.Background(), token)

		if elsewhere == nil || elsewhere.Get("Authorization") != "" {
			t.Errorf("the other host got Authorization %q (reached: %v)", elsewhere.Get("Authorization"), elsewhere != nil)
		}
	})

	t.Run("should log each outcome with the token's fingerprint, and never the token", func(t *testing.T) {
		for status, outcome := range map[int]string{200: "granted", 401: "revoked", 500: "open:status"} {
			c, _, logs := serverAnswering(t, answering(status, token))
			c.StillGrants(context.Background(), token)

			if !strings.Contains(logs.String(), "outcome="+outcome) || !strings.Contains(logs.String(), "token="+Fingerprint(token)) {
				t.Errorf("a %d logged %s", status, logs.String())
			}
			if strings.Contains(logs.String(), token) || strings.Contains(logs.String(), token[:12]) {
				t.Errorf("a %d logged the token: %s", status, logs.String())
			}
		}
		if len(Fingerprint(token)) != 8 {
			t.Errorf("the fingerprint is %q", Fingerprint(token))
		}
	})
}

func TestSentOnce(t *testing.T) {
	dropping := func(t *testing.T, hop bool) (*Client, *seen) {
		t.Helper()
		c, s, _ := serverAnswering(t, func(w http.ResponseWriter, r *http.Request) {
			if hop && r.URL.Path == "/api/user" {
				http.Redirect(w, r, "/hop", http.StatusFound)

				return
			}
			if r.Header.Get("Authorization") == "Bearer drop" {
				conn, _, _ := w.(http.Hijacker).Hijack()
				_ = conn.Close()

				return
			}
			_, _ = io.WriteString(w, userBody)
		})

		return c, s
	}
	sent := func(s *seen) []string {
		s.mu.Lock()
		defer s.mu.Unlock()
		var paths []string
		for _, r := range s.calls {
			paths = append(paths, r.URL.Path)
		}

		return paths
	}
	traced := func() (context.Context, func() []bool) {
		var mu sync.Mutex
		var reused []bool
		ctx := httptrace.WithClientTrace(context.Background(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
			mu.Lock()
			defer mu.Unlock()
			reused = append(reused, i.Reused)
		}})

		return ctx, func() []bool {
			mu.Lock()
			defer mu.Unlock()

			return reused
		}
	}
	sentOnce := func(t *testing.T, call func(*Client) func(context.Context, string) string, answered, dropped string) {
		t.Helper()
		c, s := dropping(t, false)
		ask := call(c)
		for i, wantReused := range []bool{false, true} {
			ctx, reused := traced()
			if got := ask(ctx, token); got != answered || len(reused()) != 1 || reused()[0] != wantReused {
				t.Fatalf("answered call %d gave %q on connections reused %v", i+1, got, reused())
			}
		}

		ctx, reused := traced()
		got := ask(ctx, "drop")
		if got != dropped || len(sent(s)) != 3 || len(reused()) != 1 || !reused()[0] {
			t.Errorf("a drop on the reused connection gave %q after GETs %v, on connections reused %v", got, sent(s), reused())
		}
	}

	t.Run("should send StillGrants' check once when a reused connection closes unanswered, and let the user through", func(t *testing.T) {
		sentOnce(t, func(c *Client) func(context.Context, string) string {
			return func(ctx context.Context, access string) string { return strconv.FormatBool(c.StillGrants(ctx, access)) }
		}, "true", "true")
	})

	t.Run("should send the guard's check once when a reused connection closes unanswered, and be unavailable", func(t *testing.T) {
		sentOnce(t, func(c *Client) func(context.Context, string) string {
			g, err := c.Guard(GuardOptions{})
			if err != nil {
				t.Fatal(err)
			}

			return func(ctx context.Context, bearer string) string {
				user, err := g.Check(ctx, bearer)
				if errors.Is(err, ErrUnavailable) {
					return "unavailable"
				}
				if err != nil {
					return err.Error()
				}

				return user.OAuthID
			}
		}, "42", "unavailable")
	})

	t.Run("should fetch the user once when a reused connection closes unanswered, and fail", func(t *testing.T) {
		sentOnce(t, func(c *Client) func(context.Context, string) string {
			return func(ctx context.Context, access string) string {
				user, err := c.FetchUser(ctx, access)
				if err != nil {
					return "error"
				}

				return user.OAuthID
			}
		}, "42", "error")
	})

	t.Run("should send a redirect's hop once when its reused connection closes unanswered", func(t *testing.T) {
		c, s := dropping(t, true)
		c.StillGrants(context.Background(), token)

		ctx, reused := traced()
		granted := c.StillGrants(ctx, "drop")
		if paths := sent(s); !granted || len(paths) != 4 || paths[3] != "/hop" || len(reused()) != 2 || !reused()[1] {
			t.Errorf("a drop on the hop gave GETs %v, on connections reused %v", paths, reused())
		}
	})

	t.Run("should leave the code exchange to net/http's own retries", func(t *testing.T) {
		if c := New(Options{}); c.signIn.Transport != nil {
			t.Errorf("the exchange's client goes through %T", c.signIn.Transport)
		}
	})
}
