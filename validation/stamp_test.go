package validation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type Stamp struct {
	Code  Field[string]      `json:"code" rules:"required|uuid"`
	Ref   Field[string]      `json:"ref" rules:"nullable|uuid"`
	Day   Field[string]      `json:"day" rules:"sometimes|date_format:Y-m-d"`
	Count Field[int64]       `json:"count" rules:"sometimes|integer|numeric"`
	Tally Field[int64]       `json:"tally" rules:"sometimes|numeric|integer"`
	Level Field[int64]       `json:"level" rules:"sometimes|integer|between:1,7"`
	Ratio Field[Number]      `json:"ratio" rules:"sometimes|numeric|between:0.5,2.5"`
	Shift Field[Number]      `json:"shift" rules:"sometimes|numeric|between:-1,1"`
	Label Field[string]      `json:"label" rules:"sometimes|string|between:2,4"`
	Marks Field[[]StampMark] `json:"marks" rules:"sometimes|array|between:1,3"`
}

type StampMark struct {
	Day Field[string] `json:"day" rules:"required|date_format:Y-m-d"`
}

// TestStamp holds every row of stamp.json to Laravel's answer.
func TestStamp(t *testing.T) {
	t.Parallel()

	for _, b := range builds {
		for _, r := range loadFixture(t, "stamp.json").Rows {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerWith(t, r, Policy{MaxBytes: noBound}, b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

// TestStampForms holds every row of stamp-forms.json, a file under each size rule's field, to
// Laravel's answer.
func TestStampForms(t *testing.T) {
	t.Parallel()

	for _, b := range formBuilds {
		for _, r := range loadFormFile(t, "stamp-forms.json") {
			t.Run(b.name+"/"+r.Name, func(t *testing.T) {
				status, body := answerForm(t, r.method(), r.Path, *r.ContentType, r.body(t), b.options)
				if status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, clip(body), r.Status, clip(r.Response))
				}
			})
		}
	}
}

// TestStampDates holds isYMD to Laravel's date_format:Y-m-d on every text of stamp-dates.json:
// its rows, the grid of every YYYY-MM-DD with months to 19 and days to 39, and the draws of the
// generator date-format.php runs.
func TestStampDates(t *testing.T) {
	t.Parallel()

	var f struct {
		RecordedWith map[string]string `json:"recorded_with"`
		GridSHA256   string            `json:"grid_sha256"`
		GridPasses   int               `json:"grid_passes"`
		DrawsSHA256  string            `json:"draws_sha256"`
		DrawsPasses  int               `json:"draws_passes"`
		Rows         []struct {
			Value  string `json:"value"`
			Passes bool   `json:"passes"`
		} `json:"rows"`
	}
	read(t, "testdata/stamp-dates.json", &f)
	if f.RecordedWith["laravel/framework"] != "v13.46.0" || f.RecordedWith["php"] != "8.5.12" {
		t.Fatalf("stamp-dates.json was recorded with %v", f.RecordedWith)
	}
	for _, r := range f.Rows {
		if got := isYMD(r.Value); got != r.Passes {
			t.Errorf("%q: %v, Laravel %v", r.Value, got, r.Passes)
		}
	}

	verdicts := func(texts func(yield func(string) bool)) (string, int) {
		var b bytes.Buffer
		passes := 0
		for s := range texts {
			if isYMD(s) {
				b.WriteByte('1')
				passes++
			} else {
				b.WriteByte('0')
			}
		}
		sum := sha256.Sum256(b.Bytes())

		return hex.EncodeToString(sum[:]), passes
	}
	grid := func(yield func(string) bool) {
		b := []byte("0000-00-00")
		for y := range 10000 {
			b[0], b[1], b[2], b[3] = byte('0'+y/1000), byte('0'+y/100%10), byte('0'+y/10%10), byte('0'+y%10)
			for m := range 20 {
				b[5], b[6] = byte('0'+m/10), byte('0'+m%10)
				for d := range 40 {
					b[8], b[9] = byte('0'+d/10), byte('0'+d%10)
					if !yield(string(b)) {
						return
					}
				}
			}
		}
	}
	if sum, passes := verdicts(grid); sum != f.GridSHA256 || passes != f.GridPasses {
		t.Errorf("grid: %s with %d passes, Laravel %s with %d", sum, passes, f.GridSHA256, f.GridPasses)
	}
	if sum, passes := verdicts(dateDraws); sum != f.DrawsSHA256 || passes != f.DrawsPasses {
		t.Errorf("draws: %s with %d passes, Laravel %s with %d", sum, passes, f.DrawsSHA256, f.DrawsPasses)
	}
}

// dateDraws are date-format.php's draws, from its generator.
func dateDraws(yield func(string) bool) {
	const alphabet = "0123456789-+ .:/T\tZ"
	x := 1
	next := func(n int) int {
		x = (x*1103515245 + 12345) & 0x7FFFFFFF

		return (x >> 8) % n
	}
	for range 200000 {
		var s string
		if next(2) == 0 {
			for j := next(14); j > 0; j-- {
				s += string(alphabet[next(len(alphabet))])
			}
		} else {
			y := next(100000)
			s = fmt.Sprintf("%0*d", 1+next(6), y)
			m := next(14)
			s += "-" + fmt.Sprintf("%0*d", 1+next(3), m)
			d := next(33)
			s += "-" + fmt.Sprintf("%0*d", 1+next(3), d)
			if next(4) == 0 {
				s = string(alphabet[next(len(alphabet))]) + s
			}
			if next(4) == 0 {
				s += string(alphabet[next(len(alphabet))])
			}
		}
		if !yield(s) {
			return
		}
	}
}

// TestStampFill holds each field of every row Laravel passed to what its validated() holds there.
func TestStampFill(t *testing.T) {
	t.Parallel()

	filled := 0
	for _, r := range loadFixture(t, "stamp.json").Rows {
		if r.Status != http.StatusOK {
			continue
		}
		var answer struct{ Valid map[string]json.RawMessage }
		if err := json.Unmarshal([]byte(r.Response), &answer); err != nil {
			t.Fatal(err)
		}
		in := decode[Stamp](t, "/x/1", string(r.body(t)))
		check := func(key string, f interface{ Absent() bool }, null bool, got func() (string, bool), want func(string) string) {
			raw, ok := answer.Valid[key]
			switch {
			case !ok:
				if !f.Absent() {
					t.Errorf("%s: %s isn't absent", r.Name, key)
				}
			case string(raw) == "null":
				if !null {
					t.Errorf("%s: %s isn't null", r.Name, key)
				}
			default:
				if s, present := got(); !present || s != want(string(raw)) {
					t.Errorf("%s: %s is %q %v, Laravel's validated() holds %s", r.Name, key, s, present, raw)
				} else {
					filled++
				}
			}
		}
		text := func(raw string) string {
			var s string
			if err := json.Unmarshal([]byte(raw), &s); err != nil {
				t.Fatalf("%s: %s isn't a string", r.Name, raw)
			}

			return s
		}
		integer := func(raw string) string {
			if raw == "true" {
				return "1"
			}
			if strings.HasPrefix(raw, `"`) {
				raw = text(raw)
			}
			n, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				t.Fatalf("%s: %s isn't an integer", r.Name, raw)
			}

			return strconv.FormatInt(n, 10)
		}
		number := func(raw string) string {
			if strings.HasPrefix(raw, `"`) {
				return text(raw)
			}

			return raw
		}
		str := func(f Field[string]) func() (string, bool) { return f.Get }
		num := func(f Field[int64]) func() (string, bool) {
			return func() (string, bool) { n, ok := f.Get(); return strconv.FormatInt(n, 10), ok }
		}
		check("code", in.Code, in.Code.Null(), str(in.Code), text)
		check("ref", in.Ref, in.Ref.Null(), str(in.Ref), text)
		check("day", in.Day, in.Day.Null(), str(in.Day), text)
		check("count", in.Count, in.Count.Null(), num(in.Count), integer)
		check("tally", in.Tally, in.Tally.Null(), num(in.Tally), integer)
		check("level", in.Level, in.Level.Null(), num(in.Level), integer)
		check("ratio", in.Ratio, in.Ratio.Null(), func() (string, bool) { n, ok := in.Ratio.Get(); return n.Text(), ok }, number)
		check("shift", in.Shift, in.Shift.Null(), func() (string, bool) { n, ok := in.Shift.Get(); return n.Text(), ok }, number)
		check("label", in.Label, in.Label.Null(), str(in.Label), text)
		check("marks", in.Marks, in.Marks.Null(), func() (string, bool) {
			marks, ok := in.Marks.Get()
			days := make([]string, len(marks))
			for i, m := range marks {
				days[i], _ = m.Day.Get()
			}

			return strings.Join(days, ","), ok
		}, func(raw string) string {
			var marks []struct{ Day string }
			if err := json.Unmarshal([]byte(raw), &marks); err != nil {
				t.Fatal(err)
			}
			days := make([]string, len(marks))
			for i, m := range marks {
				days[i] = m.Day
			}

			return strings.Join(days, ",")
		})
	}
	if filled < 40 {
		t.Errorf("only %d values filled", filled)
	}
}

func TestStampTags(t *testing.T) {
	t.Parallel()

	str, i64, num := reflect.TypeFor[Field[string]](), reflect.TypeFor[Field[int64]](), reflect.TypeFor[Field[Number]]()
	for _, c := range []struct {
		typ   reflect.Type
		rules string
		want  string
	}{
		{str, "required|uuid", ""},
		{str, "nullable|uuid|string", ""},
		{str, "date_format:Y-m-d", ""},
		{str, "bail|required|date_format:Y-m-d|max:10", ""},
		{i64, "integer|numeric", ""},
		{i64, "numeric|integer|between:1,7", ""},
		{num, "numeric|between:-0.5,2e3", ""},
		{str, "string|between:2,4", ""},
		{i64, "uuid", "don't fit a Field[int64]"},
		{i64, "date_format:Y-m-d", "don't fit a Field[int64]"},
		{num, "integer|numeric", "don't fit a Field[validation.Number]"},
		{str, "integer|numeric", "don't fit a Field[string]"},
		{str, "uuid|integer", "need exactly one of"},
		{str, "date_format:Y-m-d|date", "need exactly one of"},
		{i64, "required|between:1,7", "need exactly one of"},
		{str, "required", "need exactly one of"},
		{str, "uuid:4", "has the wrong parameters"},
		{str, "uuid:", "has the wrong parameters"},
		{str, "date_format", "has the wrong parameters"},
		{str, "date_format:d/m/Y", "only date_format:Y-m-d is"},
		{str, "date_format:Y-m-d,d/m/Y", "has the wrong parameters"},
		{str, "date_format:Y-m-d ", "only date_format:Y-m-d is"},
		{i64, "integer|between:1", "has the wrong parameters"},
		{i64, "integer|between:1,2,3", "has the wrong parameters"},
		{i64, "integer|between", "has the wrong parameters"},
		{i64, "integer|between:a,2", "needs a number"},
		{i64, "integer|between:1, 7", "needs a number"},
		{i64, "integer|between:1,", "needs a number"},
		{i64, "integer|between:{low},7", "needs a number"},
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
	for _, name := range []string{"uuid", "date_format", "between"} {
		if _, err := compileRules([]Rule{{Name: name, Check: func(string, any, []string) bool { return true }}}, &catalog{}); err == nil || !strings.Contains(err.Error(), "the package's own") {
			t.Errorf("an app rule named %s: %v", name, err)
		}
	}
}

// TestStampAdversarialInputs times uuid and date_format on a long run of one character.
func TestStampAdversarialInputs(t *testing.T) {
	for _, s := range []string{strings.Repeat("a", 1<<20), strings.Repeat("-", 1<<20), strings.Repeat("2", 1<<20)} {
		start := time.Now()
		for range 1000 {
			if isUUID(s) || isYMD(s) {
				t.Fatalf("%.8q… passes", s)
			}
		}
		if d := time.Since(start) / 1000; d > time.Millisecond {
			t.Errorf("%.8q… took %v", s, d)
		}
	}
}

// TestStampMaxBytes holds a body past MaxBytes, by its Content-Length and by the bytes read, to
// Laravel's 413 before any rule reads it: a rule beside between counts the values it is given,
// and the body counts the bytes read from it.
func TestStampMaxBytes(t *testing.T) {
	t.Parallel()

	type Bounded struct {
		Label Field[string] `json:"label" rules:"string|between:2,4|counted"`
	}
	var seen atomic.Int64
	counted := Rule{Name: "counted", Check: func(string, any, []string) bool {
		seen.Add(1)

		return true
	}}
	d := MustNewWith[Bounded](Policy{MaxBytes: 64}, Options{Rules: []Rule{counted}})
	long := `{"label":"` + strings.Repeat("a", 1<<20) + `"}`
	for _, c := range []struct {
		name   string
		body   string
		length bool
		status int
		seen   int64
		read   int
	}{
		{"within", `{"label":"abc"}`, true, http.StatusOK, 1, 15},
		{"past by its Content-Length", long, true, http.StatusRequestEntityTooLarge, 0, 0},
		{"past by the bytes read", long, false, http.StatusRequestEntityTooLarge, 0, 65},
	} {
		seen.Store(0)
		body := &countingReader{r: strings.NewReader(c.body)}
		req := httptest.NewRequest(http.MethodPost, "/", body)
		req.Header.Set("Content-Type", "application/json")
		req.ContentLength = int64(len(c.body))
		if !c.length {
			req.ContentLength = -1
		}
		status := http.StatusOK
		if _, refusal := d.Decode(req); refusal != nil {
			status = refusal.Status
		}
		if status != c.status || seen.Load() != c.seen || body.n != c.read {
			t.Errorf("%s: %d with %d values counted and %d bytes read, want %d with %d and %d",
				c.name, status, seen.Load(), body.n, c.status, c.seen, c.read)
		}
	}
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n

	return n, err
}
