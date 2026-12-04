package session

import (
	"bytes"
	"encoding/base64"
	"runtime"
	"strings"
	"testing"
)

func testKey(fill byte) []byte {
	return bytes.Repeat([]byte{fill}, 32)
}

func testSealer(t *testing.T, fill byte) sealer {
	t.Helper()
	s, err := newSealer(testKey(fill), testLabel)
	if err != nil {
		t.Fatal(err)
	}

	return s
}

func TestSeal(t *testing.T) {
	s := testSealer(t, 1)

	t.Run("should never give an XSRF cookie equal to its CSRF token", func(t *testing.T) {
		for range 1000 {
			csrf := newCSRF()
			if len(csrf) != csrfLength || s.xsrf(csrf) == csrf {
				t.Fatalf("token %q gave the cookie %q", csrf, s.xsrf(csrf))
			}
		}
	})

	t.Run("should derive the XSRF cookie from the key, the same for the same token", func(t *testing.T) {
		csrf := newCSRF()
		first, second := s.xsrf(csrf), s.xsrf(csrf)
		if first != second {
			t.Fatal("the cookie changed for the same token, so X-XSRF-TOKEN could never match it")
		}
		if testSealer(t, 2).xsrf(csrf) == s.xsrf(csrf) {
			t.Fatal("another key gave the same cookie, so the cookie follows from the token alone")
		}
	})

	t.Run("should open what it sealed, for the same row", func(t *testing.T) {
		user := int64(7)
		sealed, err := s.seal("row-a", payload{UserID: &user, CSRF: newCSRF(), AccessToken: "access-example"})
		if err != nil {
			t.Fatal(err)
		}
		p, err := s.open("row-a", sealed)
		if err != nil || p.UserID == nil || *p.UserID != 7 || p.AccessToken != "access-example" {
			t.Fatalf("got %+v, %v", p, err)
		}
	})

	t.Run("should not open a payload moved onto another row", func(t *testing.T) {
		sealed, _ := s.seal("row-a", payload{CSRF: newCSRF()})
		if _, err := s.open("row-b", sealed); err == nil {
			t.Fatal("row-a's payload opened as row-b's")
		}
	})

	t.Run("should not open a payload sealed under another key", func(t *testing.T) {
		sealed, _ := testSealer(t, 2).seal("row-a", payload{CSRF: newCSRF()})
		if _, err := s.open("row-a", sealed); err == nil {
			t.Fatal("another key's payload opened")
		}
	})

	t.Run("should keep the tokens out of the stored payload in clear", func(t *testing.T) {
		sealed, _ := s.seal("row-a", payload{CSRF: newCSRF(), AccessToken: "access-example", RefreshToken: "refresh-example"})
		raw, _ := base64.StdEncoding.DecodeString(sealed)
		for _, token := range []string{"access-example", "refresh-example"} {
			if strings.Contains(sealed, token) || bytes.Contains(raw, []byte(token)) {
				t.Fatalf("the payload shows %s", token)
			}
		}
	})

	t.Run("should refuse a payload past its bound before decoding it", func(t *testing.T) {
		huge := strings.Repeat("A", 8<<20)
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := s.open("row-a", huge)
		runtime.ReadMemStats(&after)
		if err == nil {
			t.Fatal("an 8 MiB payload opened")
		}
		if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<10 {
			t.Fatalf("refusing it allocated %d bytes", grew)
		}
	})

	t.Run("should refuse a key that isn't 32 bytes", func(t *testing.T) {
		for _, n := range []int{0, 16, 31, 33} {
			if _, err := newSealer(make([]byte, n), testLabel); err == nil {
				t.Errorf("a %d-byte key was taken", n)
			}
		}
	})
}

func TestCookieValue(t *testing.T) {
	t.Run("should issue a cookie of 32 random bytes and keep only its hash as the row id", func(t *testing.T) {
		c := newCookie()
		if !validCookie(c) || len(rowID(c)) != 64 || strings.Contains(rowID(c), c) || newCookie() == c {
			t.Fatalf("cookie %q, id %q", c, rowID(c))
		}
	})

	t.Run("should take no cookie that isn't one of its own", func(t *testing.T) {
		for _, v := range []string{"", "eyJpdiI6IkVtYmVyZmFsbCJ9", "ExampleLaravelSessionId00000000000000000", strings.Repeat("A", 42), strings.Repeat("A", 44), strings.Repeat("!", 43)} {
			if validCookie(v) {
				t.Errorf("%q was taken", v)
			}
		}
	})

	t.Run("should name a row in lowercase hex only", func(t *testing.T) {
		if id := rowID(newCookie()); id != strings.ToLower(id) {
			t.Fatalf("id %q", id)
		}
	})
}

func TestTheLabel(t *testing.T) {
	t.Run("should open a payload only under the label it was sealed with", func(t *testing.T) {
		sealed, err := testSealer(t, 1).seal("row-a", payload{CSRF: newCSRF()})
		if err != nil {
			t.Fatal(err)
		}
		other, err := newSealer(testKey(1), "another")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.open("row-a", sealed); err == nil {
			t.Error("opened under another label")
		}
	})
}

// Known answers for the key of 1s and the label "example": a change to how the keys are derived, or
// to what a payload is bound to, opens no session sealed before it.
func TestTheSealStaysPut(t *testing.T) {
	s := testSealer(t, 1)
	csrf := strings.Repeat("c", csrfLength)

	t.Run("should open a payload sealed before", func(t *testing.T) {
		p, err := s.open("row-a", "/hzoTWBRaJ0MTV0p+NqVJROai3DAEw9e0Hkgn7cyQgQ1KJcTp/wY+/xBjGW4JBMwkUu1mWOBu83OSBJkabXr0KWwZMlRyWd008cLCeQxZHsM2EeBlQ==")
		if err != nil || p.CSRF != csrf {
			t.Errorf("opened %+v, %v", p, err)
		}
	})

	t.Run("should give the XSRF cookie it gave before", func(t *testing.T) {
		if got := s.xsrf(csrf); got != "3TFjgz6d1VFj1aMPqKwCez3kPR3F0mInx3avaqc2Hs4" {
			t.Errorf("xsrf %s", got)
		}
	})
}
