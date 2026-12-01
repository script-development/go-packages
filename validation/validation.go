// Package validation reads a JSON request into a typed Input and answers a refused one as
// Laravel 13 does: 422 with {message, errors}, keyed and ordered as Laravel keys and orders them.
//
// An Input is a struct of Field values. Each field names its JSON key in a `json` tag, or a route
// parameter in a `path` tag, and its rules in Laravel's own syntax:
//
//	type Entry struct {
//		Kind   validation.Field[string] `json:"kind" select:"sample,probe" rules:"required|in:sample,probe"`
//		Group  validation.Field[string] `json:"group" rules:"required|string|max:64"`
//		Weight validation.Field[int64]  `json:"weight" rules.sample:"required|integer|min:1|max:5000"`
//	}
//
//	var entries = validation.MustNew[Entry](validation.Policy{})
//
//	in, refusal := entries.Decode(r)
//	if refusal != nil {
//		refusal.Write(w)
//		return
//	}
//
// `rules` hold whatever the request holds. One top-level field may carry `select`: its values name
// rule sets, and a field's `rules.<value>` hold only when the selector is exactly that string, as
// a FormRequest whose rules() matches on it. The rules are the base ones, then the chosen set's.
// A struct field is a nested object whose keys are dotted (mark.code), and a slice of structs a
// list or object whose items each get the item's rules (readings.*.label).
//
// The rules are required, sometimes, nullable, string, integer, numeric, array, in, min, max, date
// and after. They judge the input as Laravel does: after json_decode and the skeleton's TrimStrings
// and ConvertEmptyStringsToNull middleware, on PHP's values, with PHP's comparisons.
package validation

import (
	"io"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/script-development/go-packages/phpjson"
)

const (
	absent uint8 = iota
	null
	present
)

// Field holds one input value as the request gave it: absent, null, or a value.
type Field[T any] struct {
	state uint8
	v     T
}

func (f Field[T]) Absent() bool { return f.state == absent }

func (f Field[T]) Null() bool { return f.state == null }

// Get returns the value, and false when the field is absent or null.
func (f Field[T]) Get() (T, bool) { return f.v, f.state == present }

func (f *Field[T]) setNull() { f.state = null }

func (f *Field[T]) set(v reflect.Value) {
	reflect.ValueOf(&f.v).Elem().Set(v)
	f.state = present
}

func (f *Field[T]) elem() reflect.Type { return reflect.TypeFor[T]() }

type filler interface {
	setNull()
	set(reflect.Value)
	elem() reflect.Type
}

// Number is a value the numeric rule passed, as the request wrote it: a JSON number's literal, or
// a string as the middleware left it.
type Number struct{ text string }

func (n Number) Text() string { return n.text }

// Float64 is the nearest float64, ±Inf past its range.
func (n Number) Float64() float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(n.text), 64)

	return f
}

// Date is a value the date rule passed: its text, and the instant it names. A date without an
// offset is in UTC, Laravel's default timezone.
type Date struct {
	text   string
	unix   int64
	nsec   int32
	offset int32
}

func (d Date) Text() string { return d.text }

func (d Date) Time() time.Time {
	return time.Unix(d.unix, int64(d.nsec)).In(time.FixedZone("", int(d.offset)))
}

// Policy chooses stricter behaviour for one Input. The zero Policy answers as Laravel does.
type Policy struct{}

// Decoder reads requests into T. MustNew builds one; it is safe for concurrent use.
type Decoder[T any] struct {
	schema *compiled
	policy Policy
}

// MustNew reads T's tags and panics on one it can't hold: an unknown rule, a rule set no selector
// value names, or a Go type the rules don't fix. Call it at init, so a bad tag stops the program
// before it serves.
func MustNew[T any](p Policy) *Decoder[T] {
	s, err := compile(reflect.TypeFor[T]())
	if err != nil {
		panic(err)
	}

	return &Decoder[T]{schema: s, policy: p}
}

// Refusal is the answer to a request that doesn't pass.
type Refusal struct {
	Status int
	Body   []byte
}

func (f *Refusal) Write(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.Status)
	_, _ = w.Write(f.Body)
}

// Decode reads r's body and route parameters into a T, or answers why not.
func (d *Decoder[T]) Decode(r *http.Request) (T, *Refusal) {
	var in T
	valid, refusal := d.validate(r)
	if refusal != nil {
		return in, refusal
	}
	fill(reflect.ValueOf(&in).Elem(), d.schema.root, value{k: kArray, a: valid})

	return in, nil
}

var (
	unreadable   = &Refusal{Status: http.StatusBadRequest, Body: []byte("{\n    \"message\": \"The request body could not be read.\"\n}")}
	malformedURL = &Refusal{Status: http.StatusBadRequest, Body: []byte("{\n    \"message\": \"Malformed URL.\"\n}")}
	serverError  = &Refusal{Status: http.StatusInternalServerError, Body: []byte("{\n    \"message\": \"Server Error\"\n}")}
	keysTooLarge = &Refusal{
		Status: http.StatusRequestEntityTooLarge,
		Body:   []byte("{\n    \"message\": \"The cumulative size of the input keys is too large.\"\n}"),
	}
)

// validate is the request as Laravel's kernel takes it: a path that isn't UTF-8 refused as
// ValidatePathEncoding refuses it, the JSON body read as Request::json() reads it, the middleware
// run, the route parameters merged, and the rules judged. It returns what validated() would.
func (d *Decoder[T]) validate(r *http.Request) (*array, *Refusal) {
	if !utf8.ValidString(r.URL.Path) {
		return nil, malformedURL
	}
	var body []byte
	if r.Body != nil {
		var err error
		if body, err = io.ReadAll(r.Body); err != nil {
			return nil, unreadable
		}
	}
	data := newArray()
	if ct := r.Header.Get("Content-Type"); strings.Contains(ct, "/json") || strings.Contains(ct, "+json") {
		data = input(body)
	}
	if middleware(data) {
		return nil, keysTooLarge
	}
	for _, name := range d.schema.params {
		data.set(phpKey(name), value{k: kString, s: r.PathValue(name)})
	}
	v := newValidator(data, d.schema.rulesFor(data))
	if !v.passes() {
		if v.exhausted {
			return nil, serverError
		}

		return nil, unprocessable(v.errors)
	}

	return v.validated(), nil
}

func unprocessable(errors *array) *Refusal {
	var w phpjson.Writer
	w.Raw(`{"message":`)
	w.String(summary(errors))
	w.Raw(`,"errors":`)
	_ = encode(&w, value{k: kArray, a: errors})
	w.Raw("}")

	return &Refusal{Status: http.StatusUnprocessableEntity, Body: []byte(w.Text())}
}

// encode writes v as json_encode does with no flags. It fails only on a float json_encode can't
// write.
func encode(w *phpjson.Writer, v value) error {
	switch v.k {
	case kNull:
		w.Raw("null")
	case kBool:
		w.Raw(strconv.FormatBool(v.b))
	case kInt:
		w.Int(v.i)
	case kFloat:
		return w.Float(v.f)
	case kString:
		w.String(v.s)
	case kArray:
		list := v.a.isList()
		if list {
			w.Raw("[")
		} else {
			w.Raw("{")
		}
		for n, k := range v.a.keys {
			if n > 0 {
				w.Raw(",")
			}
			if !list {
				w.String(k.text())
				w.Raw(":")
			}
			if err := encode(w, v.a.vals[n]); err != nil {
				return err
			}
		}
		if list {
			w.Raw("]")
		} else {
			w.Raw("}")
		}
	}

	return nil
}
