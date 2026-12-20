package validation

import (
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

type Roster struct {
	Names Field[[]string] `json:"names" rules:"sometimes|array" items:"string|utf8"`
	IDs   Field[[]int64]  `json:"ids" rules:"sometimes|nullable|array|max:3" items:"integer|min:1"`
	Codes Field[[]string] `json:"codes" rules:"sometimes|array" items:"bail|string|max:3|max_bytes:4"`
}

// answerRoster serves one row as the recorder's roster routes do: with RosterRequest::messages(),
// and with PlainText or KnownFields under plain and known.
func answerRoster(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	var src [][2]string
	read(t, "testdata/roster-messages.json", &src)
	o := Options{Rules: appRules()}
	for _, l := range src {
		o.Messages = append(o.Messages, Line{l[0], l[1]})
	}
	for path, p := range map[string]Policy{
		"/api/roster":       {MaxBytes: noBound},
		"/api/plain/roster": {PlainText: true, MaxBytes: noBound},
		"/api/known/roster": {KnownFields: true, MaxBytes: noBound},
	} {
		if r.Path == path {
			return serveBody(t, MustNewWith[Roster](p, o).validate, r.body(t))
		}
	}
	t.Fatalf("no route %s", r.Path)

	return 0, ""
}

// TestRosterRows holds each row of roster.json, lists of strings and integers with item rules, to
// Laravel's answer.
func TestRosterRows(t *testing.T) {
	t.Parallel()

	for _, r := range loadFixture(t, "roster.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerRoster(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestRosterFill holds what Decode fills a list of scalars with: each item converted as a field
// of its kind is, and an object's values in order, without its keys.
func TestRosterFill(t *testing.T) {
	t.Parallel()

	d := MustNewWith[Roster](Policy{MaxBytes: noBound}, Options{Rules: appRules()})
	for _, c := range []struct {
		body  string
		names []string
		ids   []int64
	}{
		{`{"names":[" a ","b"],"ids":["2",true," 3 "]}`, []string{"a", "b"}, []int64{2, 1, 3}},
		{`{"names":{"5":"x","2":"y","k":"z"},"ids":{"9":4}}`, []string{"x", "y", "z"}, []int64{4}},
		{`{"names":[],"ids":{}}`, []string{}, []int64{}},
	} {
		in, refusal := d.Decode(rosterRequest(c.body))
		if refusal != nil {
			t.Fatalf("%s: %s", c.body, refusal.Body)
		}
		names, _ := in.Names.Get()
		ids, _ := in.IDs.Get()
		if !reflect.DeepEqual(names, c.names) || !reflect.DeepEqual(ids, c.ids) {
			t.Errorf("%s: got %q %v, want %q %v", c.body, names, ids, c.names, c.ids)
		}
	}
	in, refusal := d.Decode(rosterRequest(`{"ids":null}`))
	if refusal != nil || !in.IDs.Null() || !in.Names.Absent() {
		t.Errorf("null ids: got %+v %v", in, refusal)
	}
}

func rosterRequest(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")

	return r
}

// TestRosterMustNewRefuses holds the tags a list of scalars can't take.
func TestRosterMustNewRefuses(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		new  func()
		want string
	}{
		{"items on a string", func() {
			MustNew[struct {
				A Field[string] `json:"a" rules:"string" items:"string"`
			}](Policy{MaxBytes: noBound})
		}, "takes an items tag beside rules"},
		{"items on a list of structs", func() {
			MustNew[struct {
				A Field[[]struct {
					B Field[string] `json:"b" rules:"string"`
				}] `json:"a" rules:"array" items:"array"`
			}](Policy{MaxBytes: noBound})
		}, "takes an items tag beside rules"},
		{"items beside a rule set", func() {
			MustNew[struct {
				K Field[string]   `json:"k" select:"x" rules:"string"`
				A Field[[]string] `json:"a" rules.x:"array" items:"string"`
			}](Policy{MaxBytes: noBound})
		}, "takes an items tag beside rules"},
		{"nullable items", func() {
			MustNew[struct {
				A Field[[]string] `json:"a" rules:"array" items:"nullable|string"`
			}](Policy{MaxBytes: noBound})
		}, "items: nullable has no form"},
		{"items of the wrong type", func() {
			MustNew[struct {
				A Field[[]int64] `json:"a" rules:"array" items:"string"`
			}](Policy{MaxBytes: noBound})
		}, "items: its rules don't fit a Field[int64]"},
		{"items with two types", func() {
			MustNew[struct {
				A Field[[]int64] `json:"a" rules:"array" items:"integer|numeric"`
			}](Policy{MaxBytes: noBound})
		}, "items: its rules need exactly one of"},
		{"an empty items tag", func() {
			MustNew[struct {
				A Field[[]string] `json:"a" rules:"array" items:""`
			}](Policy{MaxBytes: noBound})
		}, "items: an empty rules tag"},
		{"a list of booleans", func() {
			MustNew[struct {
				A Field[[]bool] `json:"a" rules:"array" items:"boolean"`
			}](Policy{MaxBytes: noBound})
		}, "don't fit a Field[[]bool]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				got, _ := recover().(error)
				if got == nil || !strings.Contains(got.Error(), c.want) {
					t.Errorf("panicked with %v, want %q", got, c.want)
				}
			}()
			c.new()
		})
	}
}

// TestRosterMaxBytes holds a list of scalars to MaxBytes: a body read past it is answered 413
// before any item is judged.
func TestRosterMaxBytes(t *testing.T) {
	t.Parallel()

	var judged atomic.Int64
	counted := Rule{Name: "counted", Check: func(string, any, []string) bool {
		judged.Add(1)

		return true
	}}
	type list struct {
		Names Field[[]string] `json:"names" rules:"array" items:"string|counted"`
	}
	body := `{"names":[` + strings.Repeat(`"a",`, 999) + `"a"]}`
	for _, c := range []struct {
		max    int64
		status int
		judged int64
	}{
		{noBound, http.StatusOK, 1000},
		{1024, http.StatusRequestEntityTooLarge, 0},
	} {
		judged.Store(0)
		// A body of unknown length, so that only the bytes read can find it too long.
		req := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(strings.NewReader(body)))
		req.Header.Set("Content-Type", "application/json")
		_, refusal := MustNewWith[list](Policy{MaxBytes: c.max}, Options{Rules: []Rule{counted}}).validate(req)
		status := http.StatusOK
		if refusal != nil {
			status = refusal.Status
		}
		if status != c.status || judged.Load() != c.judged {
			t.Errorf("MaxBytes %d: got %d with %d items judged, want %d with %d", c.max, status, judged.Load(), c.status, c.judged)
		}
	}
}
