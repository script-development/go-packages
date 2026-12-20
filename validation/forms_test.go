package validation

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type Note struct {
	Title Field[string] `json:"title" rules:"required|string|max:40"`
	Flag  Field[string] `json:"flag" rules:"required|string|in:0,1,"`
	Memo  Field[string] `json:"memo" rules:"nullable|string|min:3"`
}

// noBound is the MaxBytes a Decoder needs to read a body of any length, as the rows recorded
// with post_max_size=0 were read.
const noBound = math.MaxInt64

type formRow struct {
	fixtureRow
	Method       string  `json:"method"`
	Twin         *string `json:"twin"`
	TwinStatus   int     `json:"twin_status"`
	TwinResponse string  `json:"twin_response"`
}

// loadForms reads forms.json, recorded through PHP's own server with its default limits on a form.
func loadForms(t *testing.T) []formRow { return loadFormFile(t, "forms.json") }

func loadFormFile(t *testing.T, name string) []formRow {
	t.Helper()
	loadRecorded(t, name, "0")
	b, err := os.ReadFile("testdata/" + name)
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
	for k, v := range map[string]string{
		"max_input_vars": "1000", "max_input_nesting_level": "64", "upload_max_filesize": "2M",
		"max_file_uploads": "20", "max_multipart_body_parts": "-1", "display_errors": "",
	} {
		if f.RecordedWith[k] != v {
			t.Fatalf("%s was recorded with %s %q, not %q", name, k, f.RecordedWith[k], v)
		}
	}

	return f.Rows
}

// answerForm serves one request as the recorder's routes do. /api/hex/entries answers with each
// string of validated() as hex, so bytes that aren't UTF-8 can be read in its JSON.
func answerForm(t *testing.T, method, path, contentType string, body []byte, o Options) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	route := func(pattern string, validate func(*http.Request) (*array, *Refusal), hexed bool) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			valid, refusal := validate(req)
			if refusal != nil {
				refusal.Write(w)

				return
			}
			if hexed {
				valid = hexStrings(valid)
			}
			var j phpjson.Writer
			if err := encode(&j, value{k: kArray, a: valid}); err != nil {
				serverError.Write(w)

				return
			}
			_, _ = w.Write([]byte(`{"valid":` + j.Text() + "}"))
		})
	}
	entries := MustNewWith[Entry](Policy{MaxBytes: noBound}, o).validate
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE", "GET", "OPTIONS", "QUERY"} {
		route(m+" /api/entries", entries, false)
	}
	route("POST /api/known/entries", MustNewWith[Entry](Policy{KnownFields: true, MaxBytes: noBound}, o).validate, false)
	route("POST /api/plain/entries", MustNewWith[Entry](Policy{PlainText: true, MaxBytes: noBound}, o).validate, false)
	route("POST /api/hex/entries", entries, true)
	route("POST /api/notes", MustNewWith[Note](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/emails", MustNewWith[EmailAddress](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/stamps", MustNewWith[Stamp](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/stamp-picks", MustNewWith[StampPicks](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/stamp-sets", MustNewWith[StampSet](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/crates/{crate}", MustNewWith[Crate](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/never-trim", MustNewWith[NeverTrimAccount](Policy{MaxBytes: noBound}, o).validate, false)
	route("POST /api/de/parcels", MustNewWith[Parcel](Policy{MaxBytes: noBound}, Options{Catalog: loadCatalog(t), Forms: o.Forms}).validate, false)

	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

func hexStrings(a *array) *array {
	out := newArray()
	for i, k := range a.keys {
		v := a.vals[i]
		switch v.k {
		case kString:
			v = value{k: kString, s: hex.EncodeToString([]byte(v.s))}
		case kArray:
			v = value{k: kArray, a: hexStrings(v.a)}
		}
		out.set(k, v)
	}

	return out
}

func (r formRow) method() string {
	if r.Method == "" {
		return http.MethodPost
	}

	return r.Method
}

var formBuilds = []struct {
	name    string
	options Options
}{
	{"Forms", Options{Forms: true}},
	{"Forms with an English catalog", Options{Forms: true, Catalog: builds[2].options.Catalog}},
}

// TestForms holds every recorded form row, urlencoded and multipart, to the bytes Laravel answers
// it with, and each row's JSON twin to the answer it shares with the row.
func TestForms(t *testing.T) {
	t.Parallel()

	for _, b := range formBuilds {
		for _, r := range loadForms(t) {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
				if r.Twin == nil {
					return
				}
				if r.TwinStatus != r.Status || r.TwinResponse != r.Response {
					t.Errorf("Laravel answers the JSON twin %d %s", r.TwinStatus, clip(r.TwinResponse))
				}
				if status, body := answerForm(t, http.MethodPost, r.Path, "application/json", []byte(*r.Twin), b.options); status != r.TwinStatus || body != r.TwinResponse {
					t.Errorf("the JSON twin got %d %s", status, clip(body))
				}
			})
		}
	}
}

// TestFormsByQuery holds QUERY to PUT's answers: Symfony parses both bodies alike, and PHP's own
// server answers QUERY with 501, so it can't be recorded.
func TestFormsByQuery(t *testing.T) {
	t.Parallel()

	for _, r := range loadForms(t) {
		if r.Method != http.MethodPut {
			continue
		}
		t.Run(r.Name, func(t *testing.T) {
			status, body := answerForm(t, "QUERY", r.Path, *r.ContentType, r.body(t), Options{Forms: true})
			if status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nPUT %d %s", status, clip(body), r.Status, clip(r.Response))
			}
		})
	}
}

// TestFormsOff holds every form row, with Forms off, to the answer its body gets as text/plain.
func TestFormsOff(t *testing.T) {
	t.Parallel()

	for _, b := range builds {
		var o Options
		if b.options != nil {
			o = *b.options
		}
		for _, r := range loadForms(t) {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), o)
				plainStatus, plain := answerForm(t, r.method(), r.Path, "text/plain", r.body(t), o)
				if status != plainStatus || body != plain {
					t.Errorf("got %d %s\nas text %d %s", status, clip(body), plainStatus, clip(plain))
				}
			})
		}
	}
}

// TestFixturesWithForms holds every JSON row to its recorded answer with Forms on too.
func TestFixturesWithForms(t *testing.T) {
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
				status, body := answerWith(t, r, c.policy, &Options{Forms: true})
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}
