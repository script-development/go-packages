package validation

import (
	"os"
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
		{"/api/tallies", Policy{}, false},
		{"/api/first/tallies", Policy{}, true},
		{"/api/first/plain/tallies", Policy{PlainText: true}, true},
		{"/api/first/known/tallies", Policy{KnownFields: true}, true},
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
	for _, r := range loadFixture(t, "bail.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerTally(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestBailDivergent holds the rows of bail-divergent.json, where bail reads only the attribute's
// own key: each answers differently, and the README names each.
func TestBailDivergent(t *testing.T) {
	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range loadFixture(t, "bail-divergent.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerTally(t, r); status == r.Status && body == r.Response {
				t.Errorf("answers as Laravel does, so it isn't a divergence: %d %s", status, body)
			}
			if !strings.Contains(string(readme), "`"+r.Name+"`") {
				t.Errorf("the README doesn't name %q", r.Name)
			}
		})
	}
}
