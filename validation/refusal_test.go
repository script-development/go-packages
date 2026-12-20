package validation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func refusal(t *testing.T, r fixtureRow, p Policy) *Refusal {
	t.Helper()
	var got *Refusal
	mux := http.NewServeMux()
	route := func(pattern string, validate func(*http.Request) (*array, *Refusal)) {
		mux.HandleFunc(pattern, func(_ http.ResponseWriter, req *http.Request) {
			_, got = validate(req)
		})
	}
	for _, prefix := range []string{"/api", "/api/plain", "/api/known"} {
		route("POST "+prefix+"/entries", MustNew[Entry](p).validate)
		route("POST "+prefix+"/crates/{crate}", MustNew[Crate](p).validate)
		route("POST "+prefix+"/rounds", MustNew[Round](p).validate)
		route("POST "+prefix+"/flags", MustNew[Flags](p).validate)
		route("POST "+prefix+"/accounts", MustNew[Account](p).validate)
	}
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	ct := "application/json"
	if r.ContentType != nil {
		ct = *r.ContentType
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	mux.ServeHTTP(httptest.NewRecorder(), req)

	return got
}

func TestRefusalErrors(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		file, postMax string
		policy        Policy
	}{
		{"entries.json", "0", Policy{MaxBytes: noBound}},
		{"crates.json", "0", Policy{MaxBytes: noBound}},
		{"rounds.json", "0", Policy{MaxBytes: noBound}},
		{"flags.json", "0", Policy{MaxBytes: noBound}},
		{"confirmed.json", "0", Policy{MaxBytes: noBound}},
		{"plain.json", "0", Policy{PlainText: true, MaxBytes: noBound}},
		{"known.json", "0", Policy{KnownFields: true, MaxBytes: noBound}},
		{"max-bytes.json", "1K", Policy{MaxBytes: 1024}},
	} {
		for _, r := range loadRecorded(t, c.file, c.postMax).Rows {
			t.Run(strings.TrimSuffix(c.file, ".json")+"/"+r.Name, func(t *testing.T) {
				f := refusal(t, r, c.policy)
				switch {
				case f == nil:
					// The recorder's route answers 500 itself when validated() holds INF.
					if r.Status != http.StatusOK && r.Status != http.StatusInternalServerError {
						t.Errorf("passes, and Laravel refuses it %d", r.Status)
					}

					return
				case string(f.Body) != r.Response:
					t.Fatalf("got %s\nLaravel %s", clip(string(f.Body)), clip(r.Response))
				case r.Status != http.StatusUnprocessableEntity:
					if f.Errors() != nil {
						t.Errorf("a %d has errors %s", r.Status, clip(string(f.Errors())))
					}

					return
				}
				var body struct{ Errors json.RawMessage }
				if err := json.Unmarshal(f.Body, &body); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(f.Errors(), body.Errors) {
					t.Errorf("Errors() %s\nBody's errors %s", clip(string(f.Errors())), clip(string(body.Errors)))
				}
			})
		}
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func TestRefusalErrorsNil(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/api/entries", failingReader{})
	req.Header.Set("Content-Type", "application/json")
	if _, f := MustNew[Entry](Policy{MaxBytes: noBound}).Decode(req); f != unreadable || f.Errors() != nil {
		t.Errorf("unreadable body: %v", f)
	}
	if e := (&Refusal{Status: http.StatusUnprocessableEntity, Body: []byte(`{}`)}).Errors(); e != nil {
		t.Errorf("a Refusal built without errors has %s", e)
	}
}

func TestRefusalErrorsMutation(t *testing.T) {
	t.Parallel()

	req := httptest.NewRequest(http.MethodPost, "/api/entries", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	_, f := MustNew[Entry](Policy{MaxBytes: noBound}).Decode(req)
	body, errs := string(f.Body), string(f.Errors())
	e := f.Errors()
	e[0] = 'x'
	_ = append(e[:len(e)-1], 'x', 'x')
	if string(f.Body) != body {
		t.Errorf("a write into Errors() changed Body to %s", f.Body)
	}
	if string(f.Errors()) != errs {
		t.Errorf("a write into Errors() changed the next Errors() to %s", f.Errors())
	}
}

func ExampleRefusal_Errors() {
	type Note struct {
		Title Field[string] `json:"title" rules:"required|string|max:64"`
	}
	req := httptest.NewRequest(http.MethodPost, "/notes", strings.NewReader(`{"title": ""}`))
	req.Header.Set("Content-Type", "application/json")
	if _, refusal := MustNew[Note](Policy{MaxBytes: noBound}).Decode(req); refusal != nil && refusal.Errors() != nil {
		fmt.Printf(`{"errors":%s,"message":"The given data was invalid."}`+"\n", refusal.Errors())
	}
	// Output:
	// {"errors":{"title":["The title field is required."]},"message":"The given data was invalid."}
}
