package validation

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/script-development/go-packages/phpjson"
)

type Parcel struct {
	Title  Field[string] `json:"title" rules:"required|string|min:3|max:40"`
	Size   Field[string] `json:"size" rules:"required|in:small,large"`
	Count  Field[int64]  `json:"count" rules:"sometimes|integer|min:1|max:9"`
	Weight Field[Number] `json:"weight" rules:"sometimes|numeric"`
	Tags   Field[[]Tag]  `json:"tags" rules:"sometimes|array|min:1|max:2"`
	SentAt Field[Date]   `json:"sent_at" rules:"sometimes|date"`
	DueAt  Field[Date]   `json:"due_at" rules:"sometimes|date|after:sent_at"`
}

type Tag struct {
	Label Field[string] `json:"label" rules:"required|string|max:8"`
	Count Field[int64]  `json:"count" rules:"sometimes|integer|max:5"`
	Code  Field[string] `json:"code" rules:"sometimes|string"`
}

// loadCatalog reads the catalog the recorder's de locale is built from: testdata/catalog-de.json
// for validation.php, and the recorder's lang/de.json for the summary.
func loadCatalog(t *testing.T) Catalog {
	t.Helper()
	var src struct {
		Lines      map[string]json.RawMessage
		Attributes [][2]string
		Custom     [][2]string
	}
	read(t, "testdata/catalog-de.json", &src)
	var summary map[string]string
	read(t, "testdata/recorder/lang/de.json", &summary)
	c := Catalog{Lines: map[string]string{}, MoreError: summary["(and :count more error)"], MoreErrors: summary["(and :count more errors)"]}
	for k, raw := range src.Lines {
		var typed map[string]string
		if json.Unmarshal(raw, &typed) == nil {
			for typ, text := range typed {
				c.Lines[k+"."+typ] = text
			}

			continue
		}
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			t.Fatal(err)
		}
		c.Lines[k] = text
	}
	for _, l := range src.Attributes {
		c.Attributes = append(c.Attributes, Line{l[0], l[1]})
	}
	for _, l := range src.Custom {
		c.Custom = append(c.Custom, Line{l[0], l[1]})
	}

	return c
}

func read(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// answerParcel serves one row as the recorder's /api/de routes do, with c as the de locale's lines.
func answerParcel(t *testing.T, r fixtureRow, c Catalog) (int, string) {
	t.Helper()
	for _, route := range []struct {
		path   string
		policy Policy
	}{{"/api/de/parcels", Policy{MaxBytes: noBound}}, {"/api/de/plain/parcels", Policy{PlainText: true, MaxBytes: noBound}}, {"/api/de/known/parcels", Policy{KnownFields: true, MaxBytes: noBound}}} {
		if r.Path == route.path {
			return serveBody(t, MustNewWith[Parcel](route.policy, Options{Catalog: c}).validate, r.body(t))
		}
	}
	t.Fatalf("no route %s", r.Path)

	return 0, ""
}

func serveBody(t *testing.T, validate func(*http.Request) (*array, *Refusal), body []byte) (int, string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	valid, refusal := validate(req)
	if refusal != nil {
		return refusal.Status, string(refusal.Body)
	}
	var j phpjson.Writer
	if err := encode(&j, value{k: kArray, a: valid}); err != nil {
		t.Fatal(err)
	}

	return http.StatusOK, `{"valid":` + j.Text() + "}"
}

// TestCatalogRows holds each row of catalog.json, under the de catalog, to Laravel's answer.
func TestCatalogRows(t *testing.T) {
	t.Parallel()

	c := loadCatalog(t)
	for _, r := range loadFixture(t, "catalog.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerParcel(t, r, c); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

func parcelMessages(t *testing.T, c Catalog, body string) string {
	t.Helper()
	_, got := serveBody(t, MustNewWith[Parcel](Policy{MaxBytes: noBound}, Options{Catalog: c}).validate, []byte(body))

	return got
}

// TestCatalogLookups holds what the rows leave open: a "*" in an attribute name matches one
// segment, a typed custom line comes before the plain one, and a summary line takes :count in any
// case.
func TestCatalogLookups(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		catalog Catalog
		body    string
		want    string
	}{
		{
			"a name's * matches one segment", Catalog{Attributes: []Line{{"tags.*.code", "Kennung"}}},
			`{"title":"abc","size":"small","tags":[{"label":"a","code":5}]}`,
			`{"message":"The Kennung field must be a string.","errors":{"tags.0.code":["The Kennung field must be a string."]}}`,
		},
		{
			"a name's * doesn't match a dotted key", Catalog{Attributes: []Line{{"tags.*.code", "Kennung"}}},
			`{"title":"abc","size":"small","tags":{"a.b":{"label":"a","code":5}}}`,
			`{"message":"The tags.a.b.code field must be a string.","errors":{"tags.a.b.code":["The tags.a.b.code field must be a string."]}}`,
		},
		{
			"typed before plain", Catalog{Custom: []Line{{"count.min", "plain"}, {"count.min.numeric", "typed"}}},
			`{"title":"abc","size":"small","count":0}`,
			`{"message":"typed","errors":{"count":["typed"]}}`,
		},
		{
			"count in any case", Catalog{MoreErrors: "(:count, :Count, :COUNT)"},
			`{"count":0,"weight":"x"}`,
			`{"message":"The title field is required. (3, 3, 3)","errors":{"title":["The title field is required."],"size":["The size field is required."],"count":["The count field must be at least 1."],"weight":["The weight field must be a number."]}}`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := parcelMessages(t, c.catalog, c.body); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}
}

// TestCatalogGrowth holds a catalog line's own placeholders out of maxGrowth: a 9 MiB key shown by
// :Attribute and :ATTRIBUTE answers 422, as Laravel does, though the two add 18 MiB.
func TestCatalogGrowth(t *testing.T) {
	t.Parallel()

	key := strings.Repeat("a", 9<<20)
	c := Catalog{Lines: map[string]string{"required": ":Attribute, :ATTRIBUTE"}}
	status, body := serveBody(t, MustNewWith[Parcel](Policy{MaxBytes: noBound}, Options{Catalog: c}).validate,
		[]byte(`{"title":"abc","size":"small","tags":{"`+key+`":{}}}`))
	if status != http.StatusUnprocessableEntity || !strings.Contains(body, strings.ToUpper(key)) {
		t.Fatalf("%d %.300s", status, body)
	}
}

// TestCatalogPatternsOnALongKey times the patterns once on a 1 MiB key of segments, and once on
// one of a single character.
func TestCatalogPatternsOnALongKey(t *testing.T) {
	c := Catalog{
		Attributes: []Line{{"tags.*.x.*", "a"}, {"*.*.label", "b"}},
		Custom:     []Line{{"tags.*.x.*.y", "a"}, {"*.*.*.required", "b"}},
	}
	for _, key := range []string{strings.Repeat("x.", 1<<19), strings.Repeat("x", 1<<20)} {
		start := time.Now()
		got := parcelMessages(t, c, `{"title":"abc","size":"small","tags":{"`+key+`":{}}}`)
		if !strings.Contains(got, `"message":"b"`) {
			t.Fatalf("%.300s", got)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("took %v", elapsed)
		}
	}
}

func TestMustNewWithRefuses(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name    string
		catalog Catalog
		want    string
	}{
		{"an empty line", Catalog{Lines: map[string]string{"required": ""}}, "reads as no line"},
		{"a name of 0", Catalog{Attributes: []Line{{"title", "0"}}}, "reads as no line"},
		{"an empty custom line", Catalog{Custom: []Line{{"title.required", ""}}}, "reads as no line"},
		{"a summary line of 0", Catalog{MoreError: "0"}, "reads as no line"},
		{"a key not UTF-8", Catalog{Lines: map[string]string{"required\xff": "x"}}, "isn't UTF-8"},
		{"a text not UTF-8", Catalog{Attributes: []Line{{"title", "\xff"}}}, "isn't UTF-8"},
		{"a name twice", Catalog{Attributes: []Line{{"title", "a"}, {"title", "b"}}}, "twice"},
		{"a custom line twice", Catalog{Custom: []Line{{"title.required", "a"}, {"title.required", "b"}}}, "twice"},
		{"a custom key after a pattern that matches it", Catalog{Custom: []Line{{"*.required", "a"}, {"title.required", "b"}}}, "after a pattern"},
		{"a plural", Catalog{MoreErrors: "(:count more)|(:count more)"}, "plural syntax"},
		{"a condition", Catalog{MoreError: " {1} one more"}, "plural syntax"},
		{"a range", Catalog{MoreErrors: "[2,*] more"}, "plural syntax"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				r := recover()
				err, _ := r.(error)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("panicked with %v, not %q", r, c.want)
				}
			}()
			MustNewWith[Parcel](Policy{MaxBytes: noBound}, Options{Catalog: c.catalog})
		})
	}
}
