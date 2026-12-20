package validation

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"
)

// loadInput reads input.json, recorded through PHP's own server at the recorder's /api/input/{name},
// which answers $request->input($name)'s type and, unless it is an array, its string cast as hex.
func loadInput(t *testing.T) []formRow {
	t.Helper()
	loadRecorded(t, "input.json", "0")
	b, err := os.ReadFile("testdata/input.json")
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
		"max_file_uploads": "20", "max_multipart_body_parts": "-1", "arg_separator.input": "&",
	} {
		if f.RecordedWith[k] != v {
			t.Fatalf("input.json was recorded with %s %q, not %q", k, f.RecordedWith[k], v)
		}
	}

	return f.Rows
}

func inputName(t *testing.T, path string) string {
	t.Helper()
	p, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/input/"), "?")
	name, err := url.PathUnescape(p)
	if err != nil {
		t.Fatal(err)
	}

	return name
}

func newRequest(method, path string, contentType *string, body []byte) *http.Request {
	r := httptest.NewRequest(method, path, bytes.NewReader(body))
	ct := "application/json"
	if contentType != nil {
		ct = *contentType
	}
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}

	return r
}

var skeletonNeverTrim = []string{"current_password", "password", "password_confirmation"}

// TestInput holds Input to every recorded row: the string cast, get_debug_type's name, and
// Laravel's 500 where data_get throws. A row is read under each build that reads its sources.
func TestInput(t *testing.T) {
	t.Parallel()

	for _, b := range []struct {
		name    string
		options Options
	}{
		{"MustNewWith", Options{}},
		{"Forms and Query", Options{Forms: true, Query: true}},
		{"Forms and Query with the skeleton's NeverTrim", Options{Forms: true, Query: true, NeverTrim: skeletonNeverTrim}},
	} {
		d := MustNewWith[Entry](Policy{MaxBytes: noBound}, b.options)
		for _, r := range loadInput(t) {
			if !b.options.Forms && !strings.Contains(*r.ContentType, "/json") ||
				!b.options.Query && strings.Contains(r.Path, "?") ||
				b.options.NeverTrim == nil && inputName(t, r.Path) == "password" {
				continue
			}
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				s, typ, refusal := d.Input(newRequest(r.method(), r.Path, r.ContentType, r.body(t)), inputName(t, r.Path))
				if r.Status != http.StatusOK {
					if refusal == nil || refusal.Status != r.Status || string(refusal.Body) != r.Response {
						t.Errorf("got %q %s %v\nLaravel %d %s", s, typ, refusal, r.Status, r.Response)
					}

					return
				}
				var want struct {
					Type string  `json:"type"`
					Hex  *string `json:"hex"`
				}
				if err := json.Unmarshal([]byte(r.Response), &want); err != nil {
					t.Fatal(err)
				}
				var cast []byte
				if want.Hex != nil {
					cast, _ = hex.DecodeString(*want.Hex)
				}
				if refusal != nil || s != string(cast) || typ != want.Type {
					t.Errorf("got %q %s %v\nLaravel %s %q", s, typ, refusal, want.Type, cast)
				}
			})
		}
	}
}

// TestInputThenDecode holds Decode after Input to the answer Decode gives alone, on every recorded
// request, and r.Body to the bytes it held before Input.
func TestInputThenDecode(t *testing.T) {
	t.Parallel()

	type request struct {
		name, method, path string
		contentType        *string
		body               []byte
	}
	var requests []request
	for _, r := range loadInput(t) {
		requests = append(requests, request{"input/" + r.Name, r.method(), r.Path, r.ContentType, r.body(t)})
	}
	for _, name := range []string{"entries.json", "crates.json", "confirmed.json"} {
		for _, r := range loadFixture(t, name).Rows {
			requests = append(requests, request{strings.TrimSuffix(name, ".json") + "/" + r.Name, http.MethodPost, r.Path, r.ContentType, r.body(t)})
		}
	}
	for _, r := range loadForms(t) {
		requests = append(requests, request{"forms/" + r.Name, r.method(), r.Path, r.ContentType, r.body(t)})
	}
	for _, r := range loadQuery(t) {
		requests = append(requests, request{"query/" + r.Name, r.method(), r.Path, r.ContentType, r.body(t)})
	}
	d := MustNewWith[Entry](Policy{MaxBytes: noBound}, Options{Forms: true, Query: true})
	for _, c := range requests {
		t.Run(c.name, func(t *testing.T) {
			want, wantRefusal := d.Decode(newRequest(c.method, c.path, c.contentType, c.body))
			r := newRequest(c.method, c.path, c.contentType, c.body)
			d.Input(r, "group")
			got, refusal := d.Decode(r)
			if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(refusal, wantRefusal) {
				t.Errorf("after Input %+v %v\nalone %+v %v", got, refusal, want, wantRefusal)
			}
			r = newRequest(c.method, c.path, c.contentType, c.body)
			d.Input(r, "group")
			if read, err := io.ReadAll(r.Body); err != nil || !bytes.Equal(read, c.body) {
				t.Errorf("r.Body holds %q, %v after Input, not %q", clip(string(read)), err, clip(string(c.body)))
			}
		})
	}
}

// TestInputFailsValidation reads a key from a body the rules refuse, and the Decode that follows
// answers with Laravel's recorded 422.
func TestInputFailsValidation(t *testing.T) {
	t.Parallel()

	var refused fixtureRow
	for _, r := range loadFixture(t, "entries.json").Rows {
		if r.Name == "sample weight 0" {
			refused = r
		}
	}
	d := MustNew[Entry](Policy{MaxBytes: noBound})
	r := newRequest(http.MethodPost, refused.Path, refused.ContentType, refused.body(t))
	if s, typ, refusal := d.Input(r, "group"); s != "g" || typ != "string" || refusal != nil {
		t.Fatalf("Input: %q %s %v", s, typ, refusal)
	}
	if _, refusal := d.Decode(r); refusal == nil || refusal.Status != refused.Status || string(refusal.Body) != refused.Response {
		t.Errorf("Decode: %v\nLaravel %d %s", refusal, refused.Status, refused.Response)
	}
}

// TestInputRefusals holds Input to what Laravel answers before the throttle: the 400 for a path
// that isn't UTF-8, the 413 for post_max_size and the 413 for keys, each as Decode answers it after.
func TestInputRefusals(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		file, postMax string
		policy        Policy
	}{
		{"max-bytes.json", "1K", Policy{MaxBytes: 1024}},
		{"entries.json", "0", Policy{MaxBytes: noBound}},
	} {
		d := MustNew[Entry](c.policy)
		crates := MustNew[Crate](c.policy)
		for _, r := range loadRecorded(t, c.file, c.postMax).Rows {
			if r.Status != http.StatusBadRequest && r.Status != http.StatusRequestEntityTooLarge {
				continue
			}
			t.Run(strings.TrimSuffix(c.file, ".json")+"/"+r.Name, func(t *testing.T) {
				req := newRequest(http.MethodPost, r.Path, r.ContentType, r.body(t))
				input, decode := d.Input, d.Decode
				if strings.HasPrefix(r.Path, "/api/crates/") {
					input = crates.Input
					decode = func(r *http.Request) (Entry, *Refusal) { _, f := crates.Decode(r); return Entry{}, f }
				}
				if _, _, refusal := input(req, "group"); refusal == nil || refusal.Status != r.Status || string(refusal.Body) != r.Response {
					t.Errorf("Input: %v\nLaravel %d %s", refusal, r.Status, r.Response)
				}
				if _, refusal := decode(req); refusal == nil || refusal.Status != r.Status || string(refusal.Body) != r.Response {
					t.Errorf("Decode after Input: %v\nLaravel %d %s", refusal, r.Status, r.Response)
				}
			})
		}
	}
}

type endless struct{}

func (endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}

	return len(p), nil
}

// TestInputPutsBackPastMaxBytes reads a body of unknown length past MaxBytes: Input refuses it,
// having read MaxBytes+1, and r.Body still holds every byte.
func TestInputPutsBackPastMaxBytes(t *testing.T) {
	t.Parallel()

	const bound = 1024
	r := httptest.NewRequest(http.MethodPost, "/api/entries", io.LimitReader(endless{}, 2*bound))
	r.ContentLength = -1
	r.Header.Set("Content-Type", "application/json")
	if _, _, refusal := MustNew[Entry](Policy{MaxBytes: bound}).Input(r, "group"); refusal != postTooLarge {
		t.Fatalf("Input: %v", refusal)
	}
	if read, err := io.ReadAll(r.Body); err != nil || string(read) != strings.Repeat("a", 2*bound) {
		t.Errorf("r.Body holds %d bytes, %v", len(read), err)
	}
}

type counting struct {
	r io.Reader
	n int
}

func (c *counting) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n

	return n, err
}

// TestInputReadsPastMaxBytesOnce holds Input and the Decode after it to MaxBytes+1 bytes of the source.
func TestInputReadsPastMaxBytesOnce(t *testing.T) {
	t.Parallel()

	const bound = 1024
	var tooLarge fixtureRow
	for _, r := range loadRecorded(t, "max-bytes.json", "1K").Rows {
		if r.Name == "1025 bytes" {
			tooLarge = r
		}
	}
	source := &counting{r: io.LimitReader(endless{}, 4*bound)}
	r := httptest.NewRequest(http.MethodPost, "/api/entries", source)
	r.ContentLength = -1
	r.Header.Set("Content-Type", "application/json")
	d := MustNew[Entry](Policy{MaxBytes: bound})
	if _, _, refusal := d.Input(r, "group"); refusal == nil || refusal.Status != tooLarge.Status || string(refusal.Body) != tooLarge.Response {
		t.Errorf("Input: %v\nLaravel %d %s", refusal, tooLarge.Status, tooLarge.Response)
	}
	if _, refusal := d.Decode(r); refusal == nil || refusal.Status != tooLarge.Status || string(refusal.Body) != tooLarge.Response {
		t.Errorf("Decode after Input: %v\nLaravel %d %s", refusal, tooLarge.Status, tooLarge.Response)
	}
	if source.n > bound+1 {
		t.Errorf("Input and Decode read %d bytes of the source, past %d", source.n, bound+1)
	}
}

// TestInputRouteParameters holds Input to input(), which doesn't read route parameters, where
// Decode merges them.
func TestInputRouteParameters(t *testing.T) {
	t.Parallel()

	d := MustNew[Crate](Policy{MaxBytes: noBound})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /x/{crate}", func(w http.ResponseWriter, r *http.Request) {
		if s, typ, refusal := d.Input(r, "crate"); s != "" || typ != "null" || refusal != nil {
			t.Errorf("Input: %q %s %v", s, typ, refusal)
		}
		if in, refusal := d.Decode(r); refusal != nil {
			t.Errorf("Decode: %s", refusal.Body)
		} else if v, _ := in.Crate.Get(); v != 3 {
			t.Errorf("Decode filled crate %d", v)
		}
	})
	mux.ServeHTTP(httptest.NewRecorder(), newRequest(http.MethodPost, "/x/3", nil, []byte("{}")))
}
