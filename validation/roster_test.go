package validation

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

type Roster struct {
	Names Field[[]string] `json:"names" rules:"sometimes|array" items:"string|utf8"`
	IDs   Field[[]int64]  `json:"ids" rules:"sometimes|nullable|array|max:3" items:"integer|min:1"`
	Codes Field[[]string] `json:"codes" rules:"sometimes|array" items:"bail|string|max:3|max_bytes:4"`
}

type RosterTeams struct {
	Teams Field[[]RosterTeam] `json:"teams" rules:"sometimes|array"`
}

type RosterTeam struct {
	Name  Field[string]       `json:"name" rules:"required|string"`
	Days  Field[[]int64]      `json:"days" rules:"sometimes|array|max:7" items:"integer|min:1|max:7"`
	Slots Field[[]RosterSlot] `json:"slots" rules:"sometimes|array"`
}

type RosterSlot struct {
	Day  Field[string] `json:"day" rules:"bail|required|string|max:10"`
	Open Field[bool]   `json:"open" rules:"required|boolean"`
}

// answerRoster serves one row as the recorder's roster routes do: with RosterRequest::messages(),
// and with PlainText or KnownFields under plain and known; the roster-teams routes with lists
// inside a list's items.
func answerRoster(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	var src [][2]string
	read(t, "testdata/roster-messages.json", &src)
	o := Options{Rules: appRules()}
	for _, l := range src {
		o.Messages = append(o.Messages, Line{l[0], l[1]})
	}
	for path, p := range map[string]Policy{
		"/api/roster": {}, "/api/plain/roster": {PlainText: true}, "/api/known/roster": {KnownFields: true},
	} {
		if r.Path == path {
			return serveBody(t, MustNewWith[Roster](p, o).validate, r.body(t))
		}
	}
	for path, p := range map[string]Policy{"/api/roster-teams": {}, "/api/known/roster-teams": {KnownFields: true}} {
		if r.Path == path {
			return serveBody(t, MustNewWith[RosterTeams](p, o).validate, r.body(t))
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

// TestRosterTeamRows holds each row of roster-nested.json, lists inside a list's items, to
// Laravel's answer.
func TestRosterTeamRows(t *testing.T) {
	t.Parallel()

	for _, r := range loadFixture(t, "roster-nested.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerRoster(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestRosterTeamFill holds what Decode fills lists inside a list's items with.
func TestRosterTeamFill(t *testing.T) {
	t.Parallel()

	in, refusal := MustNew[RosterTeams](Policy{}).Decode(rosterRequest(
		`{"teams":{"q":{"name":"a","days":{"k":2,"0":"5"},"slots":[{"day":"mon","open":"1"},{"day":"tue","open":false}]},"r":{"name":"b"}}}`))
	if refusal != nil {
		t.Fatal(string(refusal.Body))
	}
	teams, _ := in.Teams.Get()
	if len(teams) != 2 {
		t.Fatalf("got %d teams", len(teams))
	}
	days, _ := teams[0].Days.Get()
	slots, _ := teams[0].Slots.Get()
	if !reflect.DeepEqual(days, []int64{2, 5}) || len(slots) != 2 {
		t.Fatalf("got days %v, %d slots", days, len(slots))
	}
	day, _ := slots[1].Day.Get()
	open, ok := slots[0].Open.Get()
	if day != "tue" || !open || !ok || !teams[1].Days.Absent() || !teams[1].Slots.Absent() {
		t.Errorf("got %+v", teams)
	}
}

// TestRosterFill holds what Decode fills a list of scalars with: each item converted as a field
// of its kind is, and an object's values in order, without its keys.
func TestRosterFill(t *testing.T) {
	t.Parallel()

	d := MustNewWith[Roster](Policy{}, Options{Rules: appRules()})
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
			}](Policy{})
		}, "takes an items tag beside rules"},
		{"items on a list of structs", func() {
			MustNew[struct {
				A Field[[]struct {
					B Field[string] `json:"b" rules:"string"`
				}] `json:"a" rules:"array" items:"array"`
			}](Policy{})
		}, "takes an items tag beside rules"},
		{"items beside a rule set", func() {
			MustNew[struct {
				K Field[string]   `json:"k" select:"x" rules:"string"`
				A Field[[]string] `json:"a" rules.x:"array" items:"string"`
			}](Policy{})
		}, "takes an items tag beside rules"},
		{"nullable items", func() {
			MustNew[struct {
				A Field[[]string] `json:"a" rules:"array" items:"nullable|string"`
			}](Policy{})
		}, "items: nullable has no form"},
		{"items of the wrong type", func() {
			MustNew[struct {
				A Field[[]int64] `json:"a" rules:"array" items:"string"`
			}](Policy{})
		}, "items: its rules don't fit a Field[int64]"},
		{"items with two types", func() {
			MustNew[struct {
				A Field[[]int64] `json:"a" rules:"array" items:"integer|numeric"`
			}](Policy{})
		}, "items: its rules need exactly one of"},
		{"an empty items tag", func() {
			MustNew[struct {
				A Field[[]string] `json:"a" rules:"array" items:""`
			}](Policy{})
		}, "items: an empty rules tag"},
		{"a list three deep", func() {
			MustNew[struct {
				A Field[[]struct {
					B Field[[]struct {
						C Field[[]string] `json:"c" rules:"array" items:"string"`
					}] `json:"b" rules:"array"`
				}] `json:"a" rules:"array"`
			}](Policy{})
		}, "is a list inside a list inside a list's items"},
		{"a list of booleans", func() {
			MustNew[struct {
				A Field[[]bool] `json:"a" rules:"array" items:"boolean"`
			}](Policy{})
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
