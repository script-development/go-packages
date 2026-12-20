package validation

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

type StampSet struct {
	Slots Field[[]StampSlot] `json:"slots" rules:"sometimes|array"`
	Pool  Field[[]StampPool] `json:"pool" rules:"sometimes|array"`
	Marks Field[[]int64]     `json:"marks" rules:"sometimes|array" items:"integer|distinct"`
	Keeps Field[[]int64]     `json:"keeps" rules:"sometimes|array" items:"integer|in_array:marks.*"`
}

type StampSlot struct {
	ID   Field[int64]      `json:"id" rules:"integer|distinct"`
	Tag  Field[string]     `json:"tag" rules:"sometimes|string|distinct"`
	Pick Field[int64]      `json:"pick" rules:"sometimes|integer|in_array:pool.*.code_id"`
	Subs Field[[]StampSub] `json:"subs" rules:"sometimes|array"`
}

type StampSub struct {
	Code Field[int64] `json:"code" rules:"integer|distinct"`
}

type StampPool struct {
	CodeID Field[int64] `json:"code_id" rules:"integer"`
}

// StampPicks is StampPickRequest's rules.
type StampPicks struct {
	Slots Field[[]StampPick] `json:"slots" rules:"sometimes|array"`
	Pool  Field[[]StampPool] `json:"pool" rules:"sometimes|array"`
}

type StampPick struct {
	Pick Field[int64] `json:"pick" rules:"sometimes|integer|in_array:pool.*.code_id"`
}

// stampNames is StampSetNamedRequest's attributes().
var stampNames = []Line{{Key: "pool.*.code_id", Text: ":OTHER codes"}}

func TestStampSets(t *testing.T) {
	t.Parallel()

	for _, b := range builds {
		for _, r := range loadFixture(t, "stamp-sets.json").Rows {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerWith(t, r, Policy{MaxBytes: noBound}, b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

type stampTagItem struct {
	Code Field[string] `json:"code" rules:"string|distinct"`
}

// TestStampSetForms holds distinct to Laravel's answers on uploaded files.
func TestStampSetForms(t *testing.T) {
	t.Parallel()

	for _, b := range formBuilds {
		for _, r := range loadFormFile(t, "stamp-set-forms.json") {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

// TestStampPickForms holds in_array to Laravel's answers to form keys that aren't UTF-8.
func TestStampPickForms(t *testing.T) {
	t.Parallel()

	for _, b := range formBuilds {
		for _, r := range loadFormFile(t, "stamp-pick-forms.json") {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

func TestStampSetTags(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		rules string
		want  string
	}{
		{"string|in_array:items.*.code", ""},
		{"string|distinct", "distinct on top needs a list's items"},
		{"string|distinct:strict", "isn't carried"},
		{"string|distinct:ignore_case", "isn't carried"},
		{"string|in_array", "has the wrong parameters"},
		{"string|in_array:items.*.code,items.*.code", "has the wrong parameters"},
		{"string|in_array:items.*.name", "names no list items"},
		{"string|in_array:top", "names no list items"},
		{"string|in_array:items", "names no list items"},
	} {
		_, err := compile(reflect.StructOf([]reflect.StructField{
			{Name: "Items", Type: reflect.TypeFor[Field[[]stampTagItem]](), Tag: `json:"items" rules:"array"`},
			{Name: "Top", Type: reflect.TypeFor[Field[string]](), Tag: reflect.StructTag(`json:"top" rules:"` + c.rules + `"`)},
		}), nil)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.rules, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: %v, want %q", c.rules, err, c.want)
		}
	}
	for _, name := range []string{"distinct", "in_array"} {
		if _, err := compileRules([]Rule{{Name: name, Check: func(string, any, []string) bool { return true }}}, &catalog{}); err == nil || !strings.Contains(err.Error(), "the package's own") {
			t.Errorf("an app rule named %s: %v", name, err)
		}
	}
}

// TestStampSetAdversarialInputs times distinct over lists whose values all fall in one of
// Laravel's groups and none equals another: integer texts past int64, and ints past 2^53.
func TestStampSetAdversarialInputs(t *testing.T) {
	d := MustNew[StampSet](Policy{MaxBytes: noBound})
	for name, item := range map[string]func(int) string{
		"integer texts past int64": func(i int) string {
			return `{"id":` + strconv.Itoa(i) + `,"tag":"` + strings.Repeat("9", 400) + strconv.Itoa(i) + `"}`
		},
		"ints past 2^53": func(i int) string { return `{"id":` + strconv.FormatInt(1<<62+int64(i), 10) + `}` },
	} {
		var b strings.Builder
		b.WriteString(`{"slots":[`)
		for i := range 20000 {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(item(i))
		}
		b.WriteString(`]}`)
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(b.String()))
		req.Header.Set("Content-Type", "application/json")
		start := time.Now()
		if _, refusal := d.Decode(req); refusal != nil {
			t.Errorf("%s: %v", name, refusal)
		}
		if took := time.Since(start); took > 5*time.Second {
			t.Errorf("%s took %v", name, took)
		}
	}
}
