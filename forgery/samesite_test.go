package forgery_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func recordedSetCookies(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile("testdata/samesite.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Rows []struct {
			SetCookie map[string]string `json:"set_cookie"`
		} `json:"rows"`
		RecordedWith map[string]string `json:"recorded_with"`
	}
	if err := json.Unmarshal(b, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.RecordedWith["laravel/framework"] != "v13.44.1" || len(fixture.Rows) != 1 || len(fixture.Rows[0].SetCookie) != 2 {
		t.Fatalf("samesite.json: recorded with %v, rows %v", fixture.RecordedWith, fixture.Rows)
	}

	return fixture.Rows[0].SetCookie
}

func (a *app) setCookies() map[string]string {
	a.t.Helper()
	res := a.do(newRequest(a.t, http.MethodGet, a.server.URL+"/token", nil))
	set := map[string]string{}
	for _, h := range res.Header.Values("Set-Cookie") {
		switch name, _, _ := strings.Cut(h, "="); name {
		case cookieName:
			set["session"] = h
		case "XSRF-TOKEN":
			set["xsrf"] = h
		}
	}
	if len(set) != 2 {
		a.t.Fatalf("Set-Cookie %v", res.Header.Values("Set-Cookie"))
	}

	return set
}

func sameSite(t *testing.T, header string) (attribute string, others []string) {
	t.Helper()
	parts := strings.Split(header, "; ")
	for _, part := range parts[1:] {
		if strings.HasPrefix(strings.ToLower(part), "samesite=") {
			if attribute != "" {
				t.Fatalf("two SameSite attributes in %q", header)
			}
			attribute = part

			continue
		}
		others = append(others, part)
	}

	return attribute, others
}

func TestSameSite(t *testing.T) {
	laravel := recordedSetCookies(t)
	standard := newApp(t).setCookies()
	lower := newAppWith(t, true).setCookies()

	for _, cookie := range []string{"session", "xsrf"} {
		t.Run("should write the "+cookie+" cookie's SameSite as Go does by default", func(t *testing.T) {
			if got, _ := sameSite(t, standard[cookie]); got != "SameSite=Lax" {
				t.Errorf("SameSite attribute %q in %q", got, standard[cookie])
			}
		})

		t.Run("should write the "+cookie+" cookie's SameSite as Laravel does with SameSiteLowerCase", func(t *testing.T) {
			got, _ := sameSite(t, lower[cookie])
			want, _ := sameSite(t, laravel[cookie])
			if got != want {
				t.Errorf("SameSite attribute %q, Laravel's %q", got, want)
			}
		})

		t.Run("should leave the "+cookie+" cookie's other attributes as they are with SameSiteLowerCase", func(t *testing.T) {
			_, got := sameSite(t, lower[cookie])
			_, want := sameSite(t, standard[cookie])
			if strings.Join(got, "; ") != strings.Join(want, "; ") {
				t.Errorf("attributes %q, without SameSiteLowerCase %q", got, want)
			}
		})
	}
}
