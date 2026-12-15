package validation

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type TrimFormBody struct {
	TrimForm Field[[]TrimFormItem] `json:"trimform" rules:"required|array"`
}

type TrimFormItem struct {
	Text Field[string] `json:"text" rules:"required|string"`
}

// trimFormNeverTrim is the recorder's except list: the skeleton's, and trimform.* beside it.
var trimFormNeverTrim = []string{"current_password", "password", "password_confirmation", "trimform.*"}

func loadTrimForms(t *testing.T) []fixtureRow {
	t.Helper()
	loadRecorded(t, "trim-forms.json", "0")
	b, err := os.ReadFile("testdata/trim-forms.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		RecordedWith map[string]string `json:"recorded_with"`
		Rows         []fixtureRow      `json:"rows"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	for k, v := range map[string]string{
		"max_input_vars": "1000", "max_input_nesting_level": "64", "upload_max_filesize": "2M",
		"max_file_uploads": "20", "max_multipart_body_parts": "-1", "display_errors": "",
	} {
		if f.RecordedWith[k] != v {
			t.Fatalf("trim-forms.json was recorded with %s %q, not %q", k, f.RecordedWith[k], v)
		}
	}

	return f.Rows
}

// trimFormHex hexes every key and string, as the recorder's /api/trimform/hex does, so a key that
// isn't UTF-8 can be read in its JSON.
func trimFormHex(a *array) *array {
	out := newArray()
	for i, k := range a.keys {
		v := a.vals[i]
		switch v.k {
		case kString:
			v = value{k: kString, s: hex.EncodeToString([]byte(v.s))}
		case kArray:
			v = value{k: kArray, a: trimFormHex(v.a)}
		}
		out.set(phpKey(hex.EncodeToString([]byte(k.text()))), v)
	}

	return out
}

// trimFormAnswer serves one row as the recorder's /api/never-trim and /api/trimform/hex do.
func trimFormAnswer(t *testing.T, r fixtureRow, o Options) (int, string) {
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
				valid = trimFormHex(valid)
			}
			var j phpjson.Writer
			if err := encode(&j, value{k: kArray, a: valid}); err != nil {
				serverError.Write(w)

				return
			}
			_, _ = w.Write([]byte(`{"valid":` + j.Text() + "}"))
		})
	}
	p := Policy{MaxBytes: math.MaxInt64}
	route("POST /api/never-trim", MustNewWith[NeverTrimAccount](p, o).validate, false)
	route("POST /api/trimform/hex", MustNewWith[TrimFormBody](p, o).validate, true)
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	req.Header.Set("Content-Type", *r.ContentType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// TestTrimForms holds every urlencoded and multipart row of trim-forms.json to the bytes Laravel
// answers it with under the recorder's except list.
func TestTrimForms(t *testing.T) {
	t.Parallel()

	for _, r := range loadTrimForms(t) {
		t.Run(r.Name, func(t *testing.T) {
			status, body := trimFormAnswer(t, r, Options{Forms: true, NeverTrim: trimFormNeverTrim})
			if status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
			}
		})
	}
}
