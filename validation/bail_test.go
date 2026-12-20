package validation

import (
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

type Tally struct {
	Code    Field[string]  `json:"code" rules:"bail|required|string|max:5"`
	Note    Field[string]  `json:"note" rules:"required|string|max:5"`
	Notches Field[[]Notch] `json:"notches" rules:"sometimes|array|min:1"`
	Size    Field[int64]   `json:"size" rules:"sometimes|integer|min:2|max:9|bail"`
}

type Notch struct {
	Name Field[string] `json:"name" rules:"bail|string|min:3"`
	Qty  Field[int64]  `json:"qty" rules:"sometimes|integer|max:5"`
}

// answerTally serves one row as the recorder's tally routes do: those under /api/first with
// #[StopOnFirstFailure], and with PlainText or KnownFields under plain and known.
func answerTally(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	for _, route := range []struct {
		path   string
		policy Policy
		stop   bool
	}{
		{"/api/tallies", Policy{MaxBytes: noBound}, false},
		{"/api/first/tallies", Policy{MaxBytes: noBound}, true},
		{"/api/first/plain/tallies", Policy{PlainText: true, MaxBytes: noBound}, true},
		{"/api/first/known/tallies", Policy{KnownFields: true, MaxBytes: noBound}, true},
	} {
		if r.Path == route.path {
			d := MustNewWith[Tally](route.policy, Options{StopOnFirstFailure: route.stop})

			return serveBody(t, d.validate, r.body(t))
		}
	}
	t.Fatalf("no route %s", r.Path)

	return 0, ""
}

// TestTallyRows holds bail and StopOnFirstFailure to each row of bail.json.
func TestTallyRows(t *testing.T) {
	t.Parallel()

	for _, r := range loadFixture(t, "bail.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerTally(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestBailScanBound holds what bail compares for item keys holding "*", none matching another, to
// maxScan: just under it the answer is Laravel's 422, past it 500.
func TestBailScanBound(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		items, status int
	}{{6900, http.StatusUnprocessableEntity}, {7000, http.StatusInternalServerError}} {
		var b strings.Builder
		b.WriteString(`{"code":"ok","note":"ok","notches":{`)
		for i := range c.items {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, `"x%07d*":{"name":7}`, i)
		}
		b.WriteString("}}")
		status, body := serveBody(t, MustNew[Tally](Policy{MaxBytes: noBound}).validate, []byte(b.String()))
		if status != c.status {
			t.Fatalf("%d items: got %d %s", c.items, status, clip(body))
		}
		more := fmt.Sprintf("(and %d more errors)", c.items-1)
		if c.status == http.StatusUnprocessableEntity && !strings.Contains(body, more) {
			t.Errorf("%d items: no %q in %s", c.items, more, clip(body))
		}
	}
}

// TestStrIs holds strIs to Str::is's own regular expression on short patterns and subjects.
func TestStrIs(t *testing.T) {
	t.Parallel()

	alphabet := []string{"a", ".", "*", "é", "\n"}
	r := rand.New(rand.NewPCG(34, 1))
	word := func() string {
		var b strings.Builder
		for range r.IntN(7) {
			b.WriteString(alphabet[r.IntN(len(alphabet))])
		}

		return b.String()
	}
	for n := range 5000 {
		pattern, s := word(), word()
		switch n {
		case 0:
			pattern = ""
		case 1:
			pattern = "*"
		}
		want := pattern == s || regexp.MustCompile(`(?s)^`+strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*")+`\z`).MatchString(s)
		if got := strIs(pattern, s); got != want {
			t.Errorf("strIs(%q, %q) = %v, Str::is %v", pattern, s, got, want)
		}
	}
}
