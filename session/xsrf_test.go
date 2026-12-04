package session

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func cookieTestManager(t *testing.T) *Manager {
	t.Helper()
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)

	return &Manager{
		sealer:     testSealer(t, 1),
		cookieName: testCookieName,
		domain:     ".example.test",
		lifetime:   lifetime,
		secure:     func(r *http.Request) bool { return r.Header.Get("X-Forwarded-Proto") == "https" },
		now:        func() time.Time { return now },
	}
}

func TestCookieName(t *testing.T) {
	t.Run("should be the cookie name the options gave", func(t *testing.T) {
		if got := cookieTestManager(t).CookieName(); got != testCookieName {
			t.Errorf("cookie name %q", got)
		}
	})
}

func TestXSRFToken(t *testing.T) {
	m := cookieTestManager(t)

	t.Run("should carry the session's XSRF cookie under the session cookie's attributes, readable by scripts", func(t *testing.T) {
		s := &Session{m: m, data: payload{CSRF: newCSRF()}}
		r := httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil)
		r.Header.Set("X-Forwarded-Proto", "https")
		r = r.WithContext(context.WithValue(r.Context(), contextKey{}, s))

		got := m.XSRFToken(r)
		want := &http.Cookie{
			Name:     "XSRF-TOKEN",
			Value:    s.XSRFCookie(),
			Path:     "/",
			Domain:   ".example.test",
			MaxAge:   int(lifetime.Seconds()),
			Expires:  m.now().Add(lifetime),
			Secure:   true,
			HttpOnly: false,
			SameSite: http.SameSiteLaxMode,
		}
		if got == nil || got.String() != want.String() {
			t.Fatalf("cookie %v, want %v", got, want)
		}
	})

	t.Run("should be nil when no Around wraps the request", func(t *testing.T) {
		if got := m.XSRFToken(httptest.NewRequest(http.MethodGet, "/", nil)); got != nil {
			t.Errorf("cookie %v", got)
		}
	})
}

func TestSetXSRFToken(t *testing.T) {
	request := func(m *Manager) *http.Request {
		s := &Session{m: m, data: payload{CSRF: newCSRF()}}
		r := httptest.NewRequest(http.MethodGet, "https://app.example.test/", nil)

		return r.WithContext(context.WithValue(r.Context(), contextKey{}, s))
	}

	t.Run("should set XSRFToken's cookie as http.SetCookie does", func(t *testing.T) {
		m := cookieTestManager(t)
		r := request(m)
		w := httptest.NewRecorder()
		m.SetXSRFToken(w, r)
		if got, want := w.Header().Values("Set-Cookie"), m.XSRFToken(r).String(); len(got) != 1 || got[0] != want {
			t.Errorf("Set-Cookie %q, want %q", got, want)
		}
	})

	t.Run("should write the SameSite attribute as Laravel does with SameSiteLowerCase", func(t *testing.T) {
		m := cookieTestManager(t)
		m.lowerCase = true
		r := request(m)
		w := httptest.NewRecorder()
		m.SetXSRFToken(w, r)
		want := strings.TrimSuffix(m.XSRFToken(r).String(), "; SameSite=Lax") + "; samesite=lax"
		if got := w.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != want {
			t.Errorf("Set-Cookie %q, want %q", got, want)
		}
	})

	t.Run("should set nothing when no Around wraps the request", func(t *testing.T) {
		m := cookieTestManager(t)
		m.lowerCase = true
		w := httptest.NewRecorder()
		m.SetXSRFToken(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if got := w.Header().Values("Set-Cookie"); len(got) != 0 {
			t.Errorf("Set-Cookie %q", got)
		}
	})
}
