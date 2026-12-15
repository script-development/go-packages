package validation

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

type Flags struct {
	Flag   Field[bool] `json:"flag" rules:"required|boolean"`
	Strict Field[bool] `json:"strict" rules:"sometimes|boolean:strict"`
	Loose  Field[bool] `json:"loose" rules:"boolean"`
	Maybe  Field[bool] `json:"maybe" rules:"nullable|boolean"`
}

// TestBooleanFill holds each field of every row Laravel passed to what its validated() holds there.
func TestBooleanFill(t *testing.T) {
	t.Parallel()

	filled := 0
	for _, r := range loadFixture(t, "flags.json").Rows {
		if r.Status != http.StatusOK {
			continue
		}
		var answer struct{ Valid map[string]any }
		if err := json.Unmarshal([]byte(r.Response), &answer); err != nil {
			t.Fatal(err)
		}
		in := decode[Flags](t, "/x/1", string(r.body(t)))
		for key, f := range map[string]Field[bool]{"flag": in.Flag, "strict": in.Strict, "loose": in.Loose, "maybe": in.Maybe} {
			v, ok := answer.Valid[key]
			got, present := f.Get()
			switch want, isBool := map[any]bool{true: true, 1.0: true, "1": true, false: false, 0.0: false, "0": false}[v]; {
			case !ok:
				if !f.Absent() {
					t.Errorf("%s: %s isn't absent", r.Name, key)
				}
			case v == nil:
				if !f.Null() {
					t.Errorf("%s: %s isn't null", r.Name, key)
				}
			case !isBool:
				t.Fatalf("%s: Laravel's validated() holds %v for %s", r.Name, v, key)
			case !present || got != want:
				t.Errorf("%s: %s is %v %v, Laravel's validated() holds %v", r.Name, key, got, present, v)
			default:
				filled++
			}
		}
	}
	if filled < 6 {
		t.Errorf("only %d values filled", filled)
	}
}

func TestBooleanTags(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		typ   reflect.Type
		rules string
		want  string
	}{
		{reflect.TypeFor[Field[bool]](), "required|boolean", ""},
		{reflect.TypeFor[Field[bool]](), "boolean:strict", ""},
		{reflect.TypeFor[Field[bool]](), "boolean|in:0,1", ""},
		{reflect.TypeFor[Field[string]](), "boolean", "don't fit a Field[string]"},
		{reflect.TypeFor[Field[int64]](), "boolean:strict", "don't fit a Field[int64]"},
		{reflect.TypeFor[Field[bool]](), "required|string", "don't fit a Field[bool]"},
		{reflect.TypeFor[Field[bool]](), "required|in:0,1", "need exactly one of"},
		{reflect.TypeFor[Field[bool]](), "boolean|integer", "need exactly one of"},
		{reflect.TypeFor[Field[bool]](), "boolean|in:yes", "need exactly one of"},
		{reflect.TypeFor[Field[bool]](), "boolean:yes", "has the wrong parameters"},
		{reflect.TypeFor[Field[bool]](), "boolean:strict,yes", "has the wrong parameters"},
		{reflect.TypeFor[Field[bool]](), "boolean:", "has the wrong parameters"},
		{reflect.TypeFor[Field[bool]](), "bool", `rule "bool" isn't carried`},
	} {
		tag := reflect.StructTag(`json:"a" rules:"` + c.rules + `"`)
		_, err := compile(reflect.StructOf([]reflect.StructField{{Name: "A", Type: c.typ, Tag: tag}}), nil)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s %s: %v", c.typ, c.rules, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s %s: %v, want %q", c.typ, c.rules, err, c.want)
		}
	}
}
