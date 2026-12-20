package validation

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

// answerOf validates body against T as the recorder's routes answer: the refusal, or
// {"valid": validated()}.
func answerOf[T any](t *testing.T, target, body string) string {
	t.Helper()
	mux := http.NewServeMux()
	var got string
	mux.HandleFunc("POST /x/{crate}", func(w http.ResponseWriter, r *http.Request) {
		valid, refusal := MustNew[T](Policy{MaxBytes: noBound}).validate(r)
		if refusal != nil {
			got = string(refusal.Body)

			return
		}
		var j phpjson.Writer
		if err := encode(&j, value{k: kArray, a: valid}); err != nil {
			t.Fatal(err)
		}
		got = `{"valid":` + j.Text() + "}"
	})
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(httptest.NewRecorder(), req)

	return got
}

// TestRulesBeyondTheShapes holds what the recorded shapes can't reach to Laravel 13.46.0's
// answers for the same rules and data.
func TestRulesBeyondTheShapes(t *testing.T) {
	t.Parallel()

	type inArray struct {
		A Field[string] `json:"a" rules:"in:Array"`
	}
	type sometimesRequired struct {
		A Field[string] `json:"a" rules:"sometimes|required|string"`
	}
	type blankParameter struct {
		Crate Field[int64] `path:"crate" rules:"integer|min:1"`
	}
	type item struct {
		X Field[string] `json:"x" rules:"required|string"`
	}
	type numericCrate struct {
		Crate Field[Number] `path:"crate" rules:"numeric"`
	}
	type crateAtLeastTwo struct {
		Crate Field[int64] `path:"crate" rules:"integer|min:2"`
	}
	type confirmedNested struct {
		A Field[string] `json:"a" rules:"string|confirmed:m.x"`
		M Field[struct {
			X Field[string] `json:"x" rules:"string"`
		}] `json:"m" rules:"array"`
	}
	type explicitAfterWildcard struct {
		Items Field[[]item] `json:"items" rules:"array"`
		Later Field[string] `json:"later" rules:"required|string"`
	}
	for _, c := range []struct {
		name, got, want string
	}{
		{"in refuses an array whose text is a value", answerOf[inArray](t, "/x/1", `{"a":["x"]}`),
			`{"message":"The selected a is invalid.","errors":{"a":["The selected a is invalid."]}}`},
		{"in takes the value", answerOf[inArray](t, "/x/1", `{"a":"Array"}`), `{"valid":{"a":"Array"}}`},
		{"sometimes skips required when absent", answerOf[sometimesRequired](t, "/x/1", `{}`), `{"valid":[]}`},
		{"sometimes doesn't skip it when null", answerOf[sometimesRequired](t, "/x/1", `{"a":null}`),
			`{"message":"The a field is required.","errors":{"a":["The a field is required."]}}`},
		{"a blank value skips rules other than required", answerOf[blankParameter](t, "/x/%20", ``), `{"valid":{"crate":" "}}`},
		{"confirmed reads a nested field", answerOf[confirmedNested](t, "/x/1", `{"a":"v","m":{"x":"v"}}`), `{"valid":{"a":"v","m":{"x":"v"}}}`},
		{"confirmed refuses a nested field that differs", answerOf[confirmedNested](t, "/x/1", `{"a":"v","m":{"x":"w"}}`),
			`{"message":"The a field confirmation does not match.","errors":{"a":["The a field confirmation does not match."]}}`},
		{"explicit keys come before the wildcard's", answerOf[explicitAfterWildcard](t, "/x/1", `{"items":[{"x":5}],"later":5}`),
			`{"message":"The later field must be a string. (and 1 more error)","errors":{"later":["The later field must be a string."],"items.0.x":["The items.0.x field must be a string."]}}`},
		// No recorded row carries a vertical tab: these two hold it to ValidatesAttributes::isNumeric.
		{"numeric refuses a vertical tab", answerOf[numericCrate](t, "/x/%0B1", ``),
			`{"message":"The crate field must be a number.","errors":{"crate":["The crate field must be a number."]}}`},
		{"a vertical tab makes the size a string's length", answerOf[crateAtLeastTwo](t, "/x/%0B1", ``), `{"valid":{"crate":"\u000b1"}}`},
	} {
		if c.got != c.want {
			t.Errorf("%s:\n got     %s\n Laravel %s", c.name, c.got, c.want)
		}
	}
}

// TestInputTopLevel holds the array cast Request::json() puts on what json_decode returns.
func TestInputTopLevel(t *testing.T) {
	t.Parallel()

	for body, want := range map[string]string{`5`: `[5]`, `"x"`: `["x"]`, `null`: `[]`, `[1,{"a":2}]`: `[1,{"a":2}]`, `{"0":"a"}`: `["a"]`} {
		var j phpjson.Writer
		if err := encode(&j, value{k: kArray, a: input([]byte(body))}); err != nil || j.Text() != want {
			t.Errorf("%s: %s, PHP %s", body, j.Text(), want)
		}
	}
}
