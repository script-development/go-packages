package validation

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type Entry struct {
	Kind     Field[string]    `json:"kind" select:"sample,probe" rules:"required|in:sample,probe"`
	Group    Field[string]    `json:"group" rules:"required|string|max:64"`
	Bay      Field[string]    `json:"bay" rules:"nullable|string|max:64"`
	Weight   Field[int64]     `json:"weight" rules.sample:"required|integer|min:1|max:5000" rules.probe:"sometimes|integer|min:0|max:5000"`
	Readings Field[[]Reading] `json:"readings" rules.sample:"required|array|min:1" rules.probe:"sometimes|array"`
	Mark     Field[Mark]      `json:"mark" rules.probe:"required|array"`
}

type Reading struct {
	Label Field[string] `json:"label" rules.sample:"required|string|max:128"`
	Value Field[Number] `json:"value" rules.sample:"required|numeric"`
}

type Mark struct {
	Code  Field[string] `json:"code" rules.probe:"required|string|max:128"`
	Level Field[Number] `json:"level" rules.probe:"required|numeric"`
}

type Crate struct {
	Crate Field[int64] `path:"crate" rules:"required|integer|min:1"`
}

type Round struct {
	OwnerID    Field[int64]  `json:"owner_id" rules:"required|integer|min:1"`
	Round      Field[int64]  `json:"round" rules:"required|integer|min:1"`
	RoundLabel Field[string] `json:"round_label" rules:"required|string|max:128"`
	OpenedAt   Field[Date]   `json:"opened_at" rules:"required|date"`
	ClosedAt   Field[Date]   `json:"closed_at" rules:"required|date|after:opened_at"`
}

type Account struct {
	Pin      Field[string] `json:"pin" rules:"required|string|confirmed"`
	Code     Field[int64]  `json:"code" rules:"nullable|integer|confirmed"`
	Tag      Field[string] `json:"tag" rules:"sometimes|string|confirmed:tag_repeat"`
	Keys     Field[[]Key]  `json:"keys" rules:"sometimes|array"`
	Password Field[string] `json:"password" rules:"sometimes|string|confirmed"`
}

type Key struct {
	Secret Field[string] `json:"secret" rules:"required|string|confirmed"`
}

type NeverTrimAccount struct {
	Password        Field[string]          `json:"password" rules:"required|string|min:12|confirmed"`
	CurrentPassword Field[string]          `json:"current_password" rules:"sometimes|string|min:12"`
	Label           Field[string]          `json:"label" rules:"sometimes|string"`
	Items           Field[[]NeverTrimItem] `json:"items" rules:"sometimes|array"`
}

type NeverTrimItem struct {
	Password Field[string] `json:"password" rules:"sometimes|string"`
}

type EmailAddress struct {
	Address Field[string] `json:"address" rules:"required|email"`
	Bounded Field[string] `json:"bounded" rules:"sometimes|string|email|max:255"`
}

type fixture struct {
	RecordedWith map[string]string `json:"recorded_with"`
	Rows         []fixtureRow      `json:"rows"`
}

type fixtureRow struct {
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	ContentType *string  `json:"content_type"`
	Body        *string  `json:"body"`
	BodyBase64  *string  `json:"body_base64"`
	BodyParts   [][2]any `json:"body_parts"`
	Status      int      `json:"status"`
	Response    string   `json:"response"`
}

func (r fixtureRow) body(t *testing.T) []byte {
	switch {
	case r.BodyBase64 != nil:
		b, err := base64.StdEncoding.DecodeString(*r.BodyBase64)
		if err != nil {
			t.Fatal(err)
		}

		return b
	case r.BodyParts != nil:
		var b bytes.Buffer
		for _, part := range r.BodyParts {
			b.WriteString(strings.Repeat(part[0].(string), int(part[1].(float64))))
		}

		return b.Bytes()
	}

	return []byte(*r.Body)
}

func loadFixture(t *testing.T, name string) fixture {
	return loadRecorded(t, name, "0")
}

// loadRecorded reads a fixture recorded with PHP's post_max_size at postMax.
func loadRecorded(t *testing.T, name, postMax string) fixture {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"laravel/framework": "v13.46.0", "php": "8.5.12", "pcre2": "10.42", "nesbot/carbon": "3.15.2",
		"brick/math": "1.0.0", "symfony/http-foundation": "v8.2.2", "post_max_size": postMax,
	}
	for k, v := range want {
		if f.RecordedWith[k] != v {
			t.Fatalf("%s was recorded with %s %q, not %q", name, k, f.RecordedWith[k], v)
		}
	}

	return f
}

// answer serves one row as the recorder's routes do: a refusal as it is, and a request that
// passes as {"valid": validated()}, which JsonResponse can't encode when it holds INF. The routes
// under /api/plain and /api/known are the recorder's with PlainText and KnownFields; here every
// route takes p.
func answer(t *testing.T, r fixtureRow, p Policy) (int, string) {
	return answerWith(t, r, p, nil)
}

// answerWith is answer with every Decoder built by MustNewWith and o, or by MustNew when o is nil.
func answerWith(t *testing.T, r fixtureRow, p Policy, o *Options) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	route := func(pattern string, validate func(*http.Request) (*array, *Refusal)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			valid, refusal := validate(req)
			if refusal != nil {
				refusal.Write(w)

				return
			}
			var j phpjson.Writer
			j.Raw(`{"valid":`)
			if err := encode(&j, value{k: kArray, a: valid}); errors.Is(err, phpjson.ErrInfinity) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("{\n    \"message\": \"Server Error\"\n}"))

				return
			}
			j.Raw("}")
			_, _ = w.Write([]byte(j.Text()))
		})
	}
	remarks := loadMessages(t)
	for _, prefix := range []string{"/api", "/api/plain", "/api/known"} {
		if o == nil {
			route("POST "+prefix+"/entries", MustNew[Entry](p).validate)
			route("POST "+prefix+"/crates/{crate}", MustNew[Crate](p).validate)
			route("POST "+prefix+"/rounds", MustNew[Round](p).validate)
			route("POST "+prefix+"/flags", MustNew[Flags](p).validate)
			route("POST "+prefix+"/accounts", MustNew[Account](p).validate)
			route("POST "+prefix+"/never-trim", MustNew[NeverTrimAccount](p).validate)
			route("POST "+prefix+"/remarks", MustNewWith[Remark](p, Options{Messages: remarks}).validate)
			route("POST "+prefix+"/emails", MustNew[EmailAddress](p).validate)
			route("POST "+prefix+"/stamps", MustNew[Stamp](p).validate)
			route("POST "+prefix+"/stamp-sets", MustNew[StampSet](p).validate)
			route("POST "+prefix+"/stamp-sets-named", MustNewWith[StampSet](p, Options{Catalog: Catalog{Attributes: stampNames}}).validate)

			continue
		}
		route("POST "+prefix+"/entries", MustNewWith[Entry](p, *o).validate)
		route("POST "+prefix+"/crates/{crate}", MustNewWith[Crate](p, *o).validate)
		route("POST "+prefix+"/rounds", MustNewWith[Round](p, *o).validate)
		route("POST "+prefix+"/flags", MustNewWith[Flags](p, *o).validate)
		route("POST "+prefix+"/accounts", MustNewWith[Account](p, *o).validate)
		route("POST "+prefix+"/never-trim", MustNewWith[NeverTrimAccount](p, *o).validate)
		route("POST "+prefix+"/emails", MustNewWith[EmailAddress](p, *o).validate)
		route("POST "+prefix+"/stamps", MustNewWith[Stamp](p, *o).validate)
		if !o.Forms {
			route("POST "+prefix+"/stamp-sets", MustNewWith[StampSet](p, *o).validate)
			named := *o
			named.Catalog.Attributes = stampNames
			route("POST "+prefix+"/stamp-sets-named", MustNewWith[StampSet](p, named).validate)
		}
		withRemarks := *o
		withRemarks.Messages = remarks
		route("POST "+prefix+"/remarks", MustNewWith[Remark](p, withRemarks).validate)
	}

	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	ct := "application/json"
	if r.ContentType != nil {
		ct = *r.ContentType
	}
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// builds are the ways to build a Decoder that answer as Laravel's English lines do: MustNew, and
// MustNewWith with no Catalog and with one that holds those lines itself.
var builds = []struct {
	name    string
	options *Options
}{
	{"MustNew", nil},
	{"MustNewWith", &Options{}},
	{"English catalog", &Options{Catalog: Catalog{
		Lines: lines, MoreError: "(and :count more error)", MoreErrors: "(and :count more errors)",
	}}},
}

// TestFixtures holds every recorded row: the same status and the same bytes as Laravel's.
func TestFixtures(t *testing.T) {
	t.Parallel()

	for _, b := range builds {
		for _, name := range []string{"entries.json", "crates.json", "rounds.json", "flags.json", "confirmed.json", "messages.json"} {
			for _, r := range loadFixture(t, name).Rows {
				t.Run(b.name+"/"+strings.TrimSuffix(name, ".json")+"/"+r.Name, func(t *testing.T) {
					status, body := answerWith(t, r, Policy{MaxBytes: noBound}, b.options)
					if status != r.Status || body != r.Response {
						t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
					}
				})
			}
		}
	}
}

// TestNeverTrim holds every row TestFixtures holds, the rows TrimStrings' except list decides and
// the two it makes divergent, with NeverTrim set to the skeleton's list they were recorded under.
func TestNeverTrim(t *testing.T) {
	t.Parallel()

	for _, b := range builds {
		var o Options
		if b.options != nil {
			o = *b.options
		}
		o.NeverTrim = []string{"current_password", "password", "password_confirmation"}
		for _, name := range []string{
			"never-trim.json", "confirmed-divergent.json",
			"entries.json", "crates.json", "rounds.json", "flags.json", "confirmed.json", "messages.json",
		} {
			for _, r := range loadFixture(t, name).Rows {
				t.Run(b.name+"/"+strings.TrimSuffix(name, ".json")+"/"+r.Name, func(t *testing.T) {
					status, body := answerWith(t, r, Policy{MaxBytes: noBound}, &o)
					if status != r.Status || body != r.Response {
						t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
					}
				})
			}
		}
	}
}

// TestDivergent holds the rows where this package's date grammar reads less than PHP's strtotime
// and Carbon do, and where it trims a key TrimStrings leaves: each answers differently, and the
// README names each.
func TestDivergent(t *testing.T) {
	t.Parallel()

	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range builds {
		for _, name := range []string{"dates-divergent.json", "confirmed-divergent.json", "email-divergent.json"} {
			for _, r := range loadFixture(t, name).Rows {
				t.Run(b.name+"/"+r.Name, func(t *testing.T) {
					if status, body := answerWith(t, r, Policy{MaxBytes: noBound}, b.options); status == r.Status && body == r.Response {
						t.Errorf("answers as Laravel does, so it isn't a divergence: %d %s", status, clip(body))
					}
					if !strings.Contains(string(readme), "`"+r.Name+"`") {
						t.Errorf("the README doesn't name %q", r.Name)
					}
				})
			}
		}
	}
}

func clip(s string) string {
	if len(s) > 600 {
		return s[:600] + "…"
	}

	return s
}

// TestPolicyFixtures holds each policy to its Laravel equivalent: PlainText to not_regex after
// each string field's rules, KnownFields to missing on each undeclared key, and MaxBytes to
// post_max_size, recorded at 1K.
func TestPolicyFixtures(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		file, postMax string
		policy        Policy
	}{
		{"plain.json", "0", Policy{PlainText: true, MaxBytes: noBound}},
		{"known.json", "0", Policy{KnownFields: true, MaxBytes: noBound}},
		{"max-bytes.json", "1K", Policy{MaxBytes: 1024}},
	} {
		for _, b := range builds {
			for _, r := range loadRecorded(t, c.file, c.postMax).Rows {
				t.Run(b.name+"/"+strings.TrimSuffix(c.file, ".json")+"/"+r.Name, func(t *testing.T) {
					status, body := answerWith(t, r, c.policy, b.options)
					if status != r.Status || body != r.Response {
						t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
					}
				})
			}
		}
	}
}
