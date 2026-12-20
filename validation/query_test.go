package validation

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// loadQuery reads query.json, recorded through PHP's own server, which parses each query string
// into $_GET.
func loadQuery(t *testing.T) []formRow {
	t.Helper()
	loadRecorded(t, "query.json", "0")
	b, err := os.ReadFile("testdata/query.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		RecordedWith map[string]string `json:"recorded_with"`
		Rows         []formRow         `json:"rows"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{"max_input_vars": "1000", "max_input_nesting_level": "64", "arg_separator.input": "&"} {
		if f.RecordedWith[k] != v {
			t.Fatalf("query.json was recorded with %s %q, not %q", k, f.RecordedWith[k], v)
		}
	}

	return f.Rows
}

var queryBuilds = []struct {
	name    string
	options Options
}{
	{"Query", Options{Query: true}},
	{"Query and Forms", Options{Query: true, Forms: true}},
	{"Query and Forms with an English catalog", Options{Query: true, Forms: true, Catalog: builds[2].options.Catalog}},
	{"Query and Forms with the skeleton's NeverTrim", Options{
		Query: true, Forms: true, NeverTrim: []string{"current_password", "password", "password_confirmation"},
	}},
}

// TestQuery holds every recorded query row to the bytes Laravel answers it with; a form body is
// read only with Forms, and the never-trim rows were recorded under the skeleton's NeverTrim.
func TestQuery(t *testing.T) {
	t.Parallel()

	for _, b := range queryBuilds {
		for _, r := range loadQuery(t) {
			if !b.options.Forms && !strings.Contains(*r.ContentType, "/json") {
				continue
			}
			if b.options.NeverTrim == nil && strings.HasPrefix(r.Path, "/api/never-trim") {
				continue
			}
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

// TestQueryOff holds every query row, with Query off, to the answer it gets without its query.
func TestQueryOff(t *testing.T) {
	t.Parallel()

	for _, b := range []struct {
		name    string
		options Options
	}{{"MustNewWith", Options{}}, {"Forms", Options{Forms: true}}} {
		o := b.options
		for _, r := range loadQuery(t) {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				path, _, _ := strings.Cut(r.Path, "?")
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), o)
				bareStatus, bare := answerForm(t, r.method(), path, *r.ContentType, r.body(t), o)
				if status != bareStatus || body != bare {
					t.Errorf("got %d %s\nwithout the query %d %s", status, clip(body), bareStatus, clip(bare))
				}
			})
		}
	}
}

// TestFixturesWithQuery holds every row recorded without a query string to its answer with Query
// on too.
func TestFixturesWithQuery(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		file, postMax string
		policy        Policy
	}{
		{"entries.json", "0", Policy{MaxBytes: noBound}},
		{"crates.json", "0", Policy{MaxBytes: noBound}},
		{"rounds.json", "0", Policy{MaxBytes: noBound}},
		{"plain.json", "0", Policy{PlainText: true, MaxBytes: noBound}},
		{"known.json", "0", Policy{KnownFields: true, MaxBytes: noBound}},
		{"max-bytes.json", "1K", Policy{MaxBytes: 1024}},
	} {
		for _, r := range loadRecorded(t, c.file, c.postMax).Rows {
			t.Run(strings.TrimSuffix(c.file, ".json")+"/"+r.Name, func(t *testing.T) {
				status, body := answerWith(t, r, c.policy, &Options{Query: true})
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
	for _, r := range loadForms(t) {
		t.Run("forms/"+r.Name, func(t *testing.T) {
			status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), Options{Query: true, Forms: true})
			if status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
			}
		})
	}
}
