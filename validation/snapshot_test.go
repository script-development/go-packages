package validation

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type Snapshot struct {
	Picture Field[Upload] `json:"picture" rules:"nullable|image|mimes:jpeg,png,jpg,gif|max:2|dimensions:max_width=64,max_height=64"`
	Frame   Field[Upload] `json:"frame" rules:"nullable|dimensions:max_width=64,width,max_width=8"`
	Icon    Field[Upload] `json:"icon" rules:"nullable|image"`
	Cover   Field[Upload] `json:"cover" rules:"nullable|mimes:png"`
}

type SnapshotEcho struct {
	Picture Field[Upload] `json:"picture" rules:"nullable"`
}

// snapshotRules stand in for Laravel's image, mimes and dimensions on the recorder's rows only: a
// test double reading PNG, JPEG and GIF headers, not a port of libmagic or getimagesize.
func snapshotRules() []Rule {
	return []Rule{
		{Name: "image", ByName: true, Check: func(_ string, v any, params []string) bool {
			return snapshotMimes(v, []string{"jpg", "jpeg", "png", "gif", "bmp", "webp", "avif", "heic", "heif"})
		}},
		{Name: "mimes", ByName: true, Check: func(_ string, v any, params []string) bool {
			return snapshotMimes(v, params)
		}},
		{Name: "dimensions", ByName: true, Check: func(_ string, v any, params []string) bool {
			u, ok := v.(Upload)
			if !ok || !u.Uploaded {
				return false
			}
			_, w, h := snapshotSniff(u.Bytes)
			if w == 0 {
				return false
			}
			for _, p := range namedParameters(params) {
				limit, _ := strconv.Atoi(p[1])
				if (p[0] == "max_width" && w > limit) || (p[0] == "max_height" && h > limit) {
					return false
				}
			}

			return true
		}},
	}
}

func snapshotMimes(v any, params []string) bool {
	u, ok := v.(Upload)
	if !ok || !u.Uploaded {
		return false
	}
	if dot := strings.LastIndexByte(u.Name, '.'); dot >= 0 && slices.Contains([]string{"php", "php3", "php4", "php5", "php7", "php8", "phtml", "phar"}, strings.ToLower(u.Name[dot+1:])) {
		return false
	}
	ext, _, _ := snapshotSniff(u.Bytes)
	if slices.Contains(params, "jpeg") {
		params = append(slices.Clone(params), "jpg")
	}

	return ext != "" && slices.Contains(params, ext)
}

// snapshotSniff is the type and size a PNG, GIF or baseline JPEG header declares.
func snapshotSniff(b []byte) (ext string, w, h int) {
	switch {
	case bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) && len(b) >= 24:
		return "png", int(binary.BigEndian.Uint32(b[16:])), int(binary.BigEndian.Uint32(b[20:]))
	case (bytes.HasPrefix(b, []byte("GIF87a")) || bytes.HasPrefix(b, []byte("GIF89a"))) && len(b) >= 10:
		return "gif", int(binary.LittleEndian.Uint16(b[6:])), int(binary.LittleEndian.Uint16(b[8:]))
	case bytes.HasPrefix(b, []byte{0xff, 0xd8, 0xff}):
		for i := 2; i+9 <= len(b) && b[i] == 0xff; i += 2 + int(binary.BigEndian.Uint16(b[i+2:])) {
			if b[i+1] == 0xc0 || b[i+1] == 0xc2 {
				return "jpg", int(binary.BigEndian.Uint16(b[i+7:])), int(binary.BigEndian.Uint16(b[i+5:]))
			}
		}

		return "jpg", 0, 0
	}

	return "", 0, 0
}

// answerSnapshot serves one row as the recorder's snapshot routes do, /api/fr/snapshots with the
// fr locale, and /api/snapshots/echo as the file the Input is filled with.
func answerSnapshot(t *testing.T, r fixtureRow, english Catalog) (int, string) {
	t.Helper()
	p := Policy{MaxBytes: noBound}
	en := Options{Forms: true, Rules: snapshotRules(), Catalog: english}
	fr := en
	fr.Catalog = loadRuleCatalog(t)
	mux := http.NewServeMux()
	for pattern, o := range map[string]Options{"POST /api/snapshots": en, "POST /api/fr/snapshots": fr} {
		validate := MustNewWith[Snapshot](p, o).validate
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			valid, refusal := validate(req)
			if refusal != nil {
				refusal.Write(w)

				return
			}
			var j phpjson.Writer
			if err := encode(&j, value{k: kArray, a: valid}); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"valid":` + j.Text() + "}"))
		})
	}
	echo := MustNewWith[SnapshotEcho](p, en)
	mux.HandleFunc("POST /api/snapshots/echo", func(w http.ResponseWriter, req *http.Request) {
		in, refusal := echo.Decode(req)
		if refusal != nil {
			refusal.Write(w)

			return
		}
		u, ok := in.Picture.Get()
		if !ok {
			_, _ = w.Write([]byte(`{"file":null}`))

			return
		}
		size, sum := "null", "null"
		if u.Uploaded {
			s := sha256.Sum256(u.Bytes)
			size, sum = strconv.FormatInt(u.Size, 10), `"`+hex.EncodeToString(s[:])+`"`
		}
		_, _ = w.Write([]byte(`{"file":{"name":"` + hex.EncodeToString([]byte(u.Name)) + `","uploaded":` +
			strconv.FormatBool(u.Uploaded) + `,"size":` + size + `,"sha256":` + sum + "}}"))
	})
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	req.Header.Set("Content-Type", *r.ContentType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// TestSnapshotRows holds each row of snapshot.json, recorded through PHP's own server, to
// Laravel's answer, with no Catalog and with one holding Laravel's English lines.
func TestSnapshotRows(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		catalog Catalog
	}{{"no catalog", Catalog{}}, {"English catalog", Catalog{Lines: lines}}} {
		for _, r := range loadRecorded(t, "snapshot.json", "0").Rows {
			t.Run(c.name+"/"+r.Name, func(t *testing.T) {
				if status, body := answerSnapshot(t, r, c.catalog); status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

// TestSnapshotBytesCapped holds a file's Bytes to its own length: an append in a Check reaches
// neither the next file's bytes nor the fields filled from them.
func TestSnapshotBytesCapped(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[Upload] `json:"a" rules:"snapshot_append"`
		B Field[Upload] `json:"b" rules:"snapshot_seen"`
	}
	var grown []byte
	var seen string
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Forms: true, Rules: []Rule{
		{Name: "snapshot_append", Check: func(_ string, v any, _ []string) bool {
			grown = append(v.(Upload).Bytes, bytes.Repeat([]byte("X"), 256)...)

			return true
		}},
		{Name: "snapshot_seen", Check: func(_ string, v any, _ []string) bool {
			seen = string(v.(Upload).Bytes)

			return true
		}},
	}})
	form := "--s\r\nContent-Disposition: form-data; name=\"a\"; filename=\"a\"\r\n\r\naaaa\r\n" +
		"--s\r\nContent-Disposition: form-data; name=\"b\"; filename=\"b\"\r\n\r\nbbbb\r\n--s--\r\n"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=s")
	in, refusal := d.Decode(req)
	if refusal != nil {
		t.Fatalf("refused: %s", refusal.Body)
	}
	a, _ := in.A.Get()
	b, _ := in.B.Get()
	if len(grown) != 4+256 || string(a.Bytes) != "aaaa" || seen != "bbbb" || string(b.Bytes) != "bbbb" {
		t.Errorf("a %q, b seen %q and filled %q: an append reached past a's bytes", a.Bytes, seen, b.Bytes)
	}
}

// TestSnapshotRefusals holds the tags image, mimes and dimensions by name can't answer as Laravel
// does, which MustNewWith panics on.
func TestSnapshotRefusals(t *testing.T) {
	t.Parallel()

	type Quoted struct {
		A Field[Upload] `json:"a" rules:"mimes:\"png,gif\""`
	}
	type Empty struct {
		A Field[Upload] `json:"a" rules:"dimensions:"`
	}
	type Typed struct {
		A Field[Upload] `json:"a" rules:"string|image"`
	}
	for _, c := range []struct {
		name string
		f    func()
		want string
	}{
		{"a quote in the parameters", func() { MustNewWith[Quoted](Policy{MaxBytes: noBound}, Options{Rules: snapshotRules()}) }, "holds a quote or a backslash"},
		{"an empty parameter list", func() { MustNewWith[Empty](Policy{MaxBytes: noBound}, Options{Rules: snapshotRules()}) }, "nothing after its colon"},
		{"a type rule on an Upload", func() { MustNewWith[Typed](Policy{MaxBytes: noBound}, Options{Rules: snapshotRules()}) }, "don't fit a Field[validation.Upload]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				err, _ := recover().(error)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("got %v, want %q", err, c.want)
				}
			}()
			c.f()
		})
	}
}

// TestSnapshotUnheldNames holds an app rule named image, mimes or dimensions without ByName to a
// rule object's answers, as Laravel's validateAttribute and validateUsingCustomRule give them: no
// "uploaded" for a file that didn't upload, as hasRule matches only rule names, and a line whose
// :values and named parameters stay as translate() left them.
func TestSnapshotUnheldNames(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[Upload] `json:"a" rules:"nullable|image"`
		B Field[Upload] `json:"b" rules:"nullable|mimes"`
		C Field[Upload] `json:"c" rules:"nullable|dimensions:max_width=9"`
	}
	refuse := func(string, any, []string) bool { return false }
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{
		Forms:   true,
		Rules:   []Rule{{Name: "image", Check: refuse}, {Name: "mimes", Check: refuse}, {Name: "dimensions", Params: []string{"x"}, Check: refuse}},
		Catalog: Catalog{Lines: map[string]string{"dimensions": "At most :max_width (:x)."}},
	})
	form := "--s\r\nContent-Disposition: form-data; name=\"MAX_FILE_SIZE\"\r\n\r\n1\r\n"
	for _, name := range []string{"a", "b", "c"} {
		form += "--s\r\nContent-Disposition: form-data; name=\"" + name + "\"; filename=\"f\"\r\n\r\nxy\r\n"
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form+"--s--\r\n"))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=s")
	_, refusal := d.Decode(req)
	want := `"errors":{"a":["The a field must be an image."],"b":["The b field must be a file of type: :values."],"c":["At most :max_width (max_width=9)."]}`
	if refusal == nil || !strings.Contains(string(refusal.Body), want) {
		t.Errorf("got %v, want %s", refusal, want)
	}
}

// TestSnapshotCancelledSeen holds what a Check is given for a file PHP cancelled: its name, and no
// bytes.
func TestSnapshotCancelledSeen(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[Upload] `json:"a" rules:"snapshot_seen"`
	}
	var seen any
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Forms: true, Rules: []Rule{{Name: "snapshot_seen", Check: func(_ string, v any, _ []string) bool {
		seen = v

		return true
	}}}})
	form := "--s\r\nContent-Disposition: form-data; name=\"MAX_FILE_SIZE\"\r\n\r\n1\r\n" +
		"--s\r\nContent-Disposition: form-data; name=\"a\"; filename=\"d/f.png\"\r\n\r\nxy\r\n--s--\r\n"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=s")
	d.Decode(req)
	if want := (Upload{Name: "f.png"}); !reflect.DeepEqual(seen, want) {
		t.Errorf("got %#v, want %#v", seen, want)
	}
}

// TestSnapshotUploadJSON holds an Upload's bytes out of encoding/json, so an app that logs or
// answers with one doesn't send the file.
func TestSnapshotUploadJSON(t *testing.T) {
	t.Parallel()

	b, err := json.Marshal(Upload{Size: 6, Uploaded: true, Name: "a.png", Bytes: []byte("secret")})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"Size":6,"Uploaded":true,"Name":"a.png"}`; string(b) != want {
		t.Errorf("got %s, want %s", b, want)
	}
}
