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
//	var entries = validation.MustNew[Entry](validation.Policy{MaxBytes: 8 << 20})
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
// A struct field is a nested object whose keys are dotted (mark.code), a slice of structs a list
// or object whose items each get the item's rules (readings.*.label), and a []string or []int64
// one whose items each get its items tag's rules (names.*). Either list may stand inside a list's
// items (teams.*.days.*). A Field[Upload] takes no type rule and is filled only from a form's file
// part.
//
// The rules are bail, required, sometimes, nullable, string, integer, numeric, boolean, array, in,
// min, max, between, date, date_format, after, confirmed, uuid, distinct and in_array. They judge
// the input as Laravel does: after json_decode and the skeleton's TrimStrings and
// ConvertEmptyStringsToNull middleware, on PHP's values, with PHP's comparisons. MustNewWith also
// takes Options, such as a Catalog of an app's own lines in its locale.
package validation

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"reflect"
	"slices"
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
	keys  []string
	list  bool
}

func (f Field[T]) Absent() bool { return f.state == absent }

func (f Field[T]) Null() bool { return f.state == null }

// Get returns the value, and false when the field is absent or null.
func (f Field[T]) Get() (T, bool) { return f.v, f.state == present }

// Keys returns, for a Field[[]string] or Field[[]int64], the keys of the array validated()
// holds, in Get's order, an int key as its decimal text, and whether that array is a list, as
// PHP's array_is_list asks and json_encode writes it. It returns nil and false for any other
// field, and for one absent or null.
func (f Field[T]) Keys() (keys []string, list bool) { return slices.Clone(f.keys), f.list }

func (f *Field[T]) setNull() { f.state = null }

func (f *Field[T]) setKeys(keys []string, list bool) { f.keys, f.list = keys, list }

func (f *Field[T]) set(v reflect.Value) {
	reflect.ValueOf(&f.v).Elem().Set(v)
	f.state = present
}

func (f *Field[T]) elem() reflect.Type { return reflect.TypeFor[T]() }

type filler interface {
	setNull()
	set(reflect.Value)
	setKeys([]string, bool)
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

// Policy chooses stricter behaviour for one Input. One that sets only MaxBytes answers as Laravel
// does, and each other setting only adds refusals to Laravel's: what Laravel refuses stays refused.
type Policy struct {
	// MaxBytes answers a body longer than it with Laravel's 413 for post_max_size, by its
	// Content-Length and by the bytes read, before anything is parsed. MustNew panics on one that
	// isn't above 0.
	MaxBytes int64
	// ISODates takes a date only as YYYY-MM-DD[T ]hh:mm:ss[.f{1,9}][Z|±hh:mm], a real date and
	// time, in UTC without an offset; anything else gets the date rule's message.
	ISODates bool
	// AllowDateOnly, with ISODates, also takes a real date YYYY-MM-DD, as midnight UTC. MustNew
	// panics on it without ISODates.
	AllowDateOnly bool
	// PlainText refuses, in every field with the string rule, any character of Unicode's
	// categories C, Zl and Zp, with not_regex's message.
	PlainText bool
	// KnownFields refuses each key, at any depth, that the Input type doesn't declare, whatever it
	// holds, with missing's message: as if each were given that rule after the declared ones.
	KnownFields bool
}

// Options holds what an app sets up in its own Laravel beyond the skeleton, so that each answer
// stays the one that app's Laravel gives; the zero Options is the skeleton's.
type Options struct {
	Catalog Catalog
	// Messages are a FormRequest's messages(), in its order. A rule's message is looked up as
	// "<attribute>.<rule>", then "<rule>", then "<attribute>": for each, the first key in order that
	// equals it or whose each "*" matches one segment. A message found here comes before the
	// Catalog's.
	Messages []Line
	// Forms also reads an application/x-www-form-urlencoded or multipart/form-data body, as PHP
	// parses it into $_POST and $_FILES and Laravel merges the files into the input.
	Forms bool
	// MaxUploadBytes is PHP's upload_max_filesize in bytes, where php.ini writes "100M": a file of
	// a Forms body longer than it fails to upload, as PHP's UPLOAD_ERR_INI_SIZE does. Unset, it is
	// PHP's default 2M.
	MaxUploadBytes int64
	// NeverTrim holds TrimStrings' except list: Str::is patterns on the dotted key
	// (items.0.password), whose "*" matches any text, dots included. Laravel's skeleton holds
	// password, password_confirmation and current_password; unset, every string is trimmed. An
	// empty string still becomes null.
	NeverTrim []string
	// Query also reads the query string, as PHP parses it into $_GET, under the body: Laravel's
	// input() keeps each top-level key the body holds, even as null, and fills only the rest.
	Query bool
	// StopOnFirstFailure is a FormRequest's #[StopOnFirstFailure]: once an attribute has a
	// message, no attribute after it, in Laravel's order, is judged.
	StopOnFirstFailure bool
	Rules              []Rule
	// Prepare is a FormRequest's prepareForValidation: it reads the input as $request->input()
	// holds it then, the route parameters merged and without files, and returns what it would
	// merge(), each key set as Arr::set sets it. A value is nil, a bool, an int64, a string or an
	// []any list of these; any other answers 500, as does an error, which the Refusal's Err holds.
	Prepare func(r *http.Request, in Data) ([]Merge, error)
	// RulesFor is what a FormRequest's rules() reads per request: run after Prepare on the input
	// as $request->input() holds it then, it chooses the sets of Sets that hold and fills each
	// {name} parameter. A name it doesn't know, a value it doesn't give and an error answer 500.
	RulesFor func(r *http.Request, in Data) (Choice, error)
	// Sets names the sets of rules RulesFor chooses among: a field's rules.<set> tag, and a scalar
	// list's items.<set>, hold when RulesFor chooses the set, beside its rules and items tags.
	Sets []string
}

// Merge is one key and value a Prepare merges into the input.
type Merge struct {
	Key   string
	Value any
}

// Choice is the rules RulesFor chooses for one request: the sets that hold, in the order rules()
// adds them, and a value for each {name}, which stands for a whole parameter of min, max, and of
// exists and unique run by name.
type Choice struct {
	Sets   []string
	Values map[string]int64
}

// Decoder reads requests into T. MustNew builds one; it is safe for concurrent use.
type Decoder[T any] struct {
	schema    *compiled
	policy    Policy
	catalog   *catalog
	forms     bool
	maxUpload int64
	keep      *neverTrim
	query     bool
	stop      bool
	prepare   func(*http.Request, Data) ([]Merge, error)
	choose    func(*http.Request, Data) (Choice, error)
}

// MustNew reads T's tags and panics on one it can't hold: an unknown rule, a rule set no selector
// value names, or a Go type the rules don't fix. Call it at init, so a bad tag stops the program
// before it serves.
func MustNew[T any](p Policy) *Decoder[T] { return MustNewWith[T](p, Options{}) }

// MustNewWith is MustNew with Options, and panics also on a Catalog, Messages, NeverTrim or
// Rules it can't hold, and on a MaxUploadBytes below 0.
func MustNewWith[T any](p Policy, o Options) *Decoder[T] {
	if p.AllowDateOnly && !p.ISODates {
		panic(errors.New("validation: AllowDateOnly needs ISODates"))
	}
	if p.MaxBytes <= 0 {
		panic(errors.New("validation: MustNew needs MaxBytes above 0"))
	}
	if o.MaxUploadBytes < 0 {
		panic(errors.New("validation: MaxUploadBytes is below 0"))
	}
	maxUpload := o.MaxUploadBytes
	if maxUpload == 0 {
		maxUpload = uploadMaxFilesize
	}
	c, err := compileCatalog(o.Catalog)
	if err != nil {
		panic(err)
	}
	apps, err := compileRules(o.Rules, c)
	if err != nil {
		panic(err)
	}
	s, err := compile(reflect.TypeFor[T](), apps, o.Sets...)
	if err != nil {
		panic(err)
	}
	if (s.slots || len(o.Sets) > 0) && o.RulesFor == nil {
		panic(errors.New("validation: a {name} parameter or Sets needs RulesFor"))
	}
	if c.messages, err = compileMessages(o.Messages); err != nil {
		panic(err)
	}
	keep, err := compileNeverTrim(o.NeverTrim)
	if err != nil {
		panic(err)
	}

	return &Decoder[T]{
		schema: s, policy: p, catalog: c, forms: o.Forms, maxUpload: maxUpload, keep: keep, query: o.Query,
		stop: o.StopOnFirstFailure, prepare: o.Prepare, choose: o.RulesFor,
	}
}

// Refusal is the answer to a request that doesn't pass.
type Refusal struct {
	Status int
	Body   []byte
	errors []byte
	err    error
}

// Errors is the errors value as Body holds it, for an app that builds its own 422 body around it,
// or nil for a refusal that has none. Each call returns a new copy.
func (f *Refusal) Errors() []byte { return bytes.Clone(f.errors) }

// Err is the error a Rule's CheckContext returned, for a refusal that answers 500 for it, or nil.
func (f *Refusal) Err() error { return f.err }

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
	if err := fill(reflect.ValueOf(&in).Elem(), d.schema.root, value{k: kArray, a: valid}, ""); err != nil {
		var zero T

		return zero, failure(err)
	}

	return in, nil
}

var (
	unreadable   = &Refusal{Status: http.StatusBadRequest, Body: []byte("{\n    \"message\": \"The request body could not be read.\"\n}")}
	malformedURL = &Refusal{Status: http.StatusBadRequest, Body: []byte("{\n    \"message\": \"Malformed URL.\"\n}")}
	serverError  = &Refusal{Status: http.StatusInternalServerError, Body: []byte("{\n    \"message\": \"Server Error\"\n}")}
	postTooLarge = &Refusal{Status: http.StatusRequestEntityTooLarge, Body: []byte("{\n    \"message\": \"The POST data is too large.\"\n}")}
	keysTooLarge = &Refusal{
		Status: http.StatusRequestEntityTooLarge,
		Body:   []byte("{\n    \"message\": \"The cumulative size of the input keys is too large.\"\n}"),
	}
)

// validate is the request as Laravel's kernel takes it: a path that isn't UTF-8 refused as
// ValidatePathEncoding refuses it, the JSON body read as Request::json() reads it, the middleware
// run, the route parameters merged, and the rules judged. It returns what validated() would.
func (d *Decoder[T]) validate(r *http.Request) (*array, *Refusal) {
	data, query, files, _, refusal := d.inputs(r)
	if refusal != nil {
		return nil, refusal
	}
	for _, name := range d.schema.params {
		data.set(phpKey(name), value{k: kString, s: r.PathValue(name)})
	}
	if d.prepare != nil {
		in := data
		if query != nil {
			in = &array{keys: slices.Clone(data.keys), vals: slices.Clone(data.vals)}
			join(in, query)
		}
		merges, err := d.prepare(r, Data{in})
		if err != nil {
			return nil, failure(err)
		}
		for _, m := range merges {
			v, err := phpValue(m.Value)
			if err != nil {
				return nil, failure(err)
			}
			set(data, keysOf(strings.Split(m.Key, ".")), v)
		}
	}
	if query != nil {
		join(data, query)
	}
	var choice Choice
	if d.choose != nil {
		var err error
		if choice, err = d.choose(r, Data{data}); err != nil {
			return nil, failure(err)
		}
	}
	if files != nil {
		mergeFiles(data, files)
	}
	rules, err := d.schema.rulesFor(data, choice)
	if err != nil {
		return nil, failure(err)
	}
	if d.policy.PlainText {
		rules = plainText(rules)
	}
	if d.policy.KnownFields {
		rules = append(append([]declared(nil), rules...), d.schema.unknown(data)...)
	}
	v := newValidator(data, rules, d.catalog)
	v.isoDates = d.policy.ISODates
	v.dateOnly = d.policy.AllowDateOnly
	v.firstFailure = d.stop
	v.ctx = r.Context()
	if !v.passes() {
		if v.err != nil {
			return nil, failure(v.err)
		}
		if v.exhausted {
			return nil, serverError
		}

		return nil, unprocessable(v.errors, d.catalog)
	}

	return v.validated(), nil
}

// failure is Laravel's 500 for an exception thrown in the app's code, with the error it holds.
func failure(err error) *Refusal {
	return &Refusal{Status: serverError.Status, Body: serverError.Body, err: err}
}

// phpValue is a value a Prepare merges, as PHP holds it.
func phpValue(x any) (value, error) {
	switch x := x.(type) {
	case nil:
		return value{k: kNull}, nil
	case bool:
		return value{k: kBool, b: x}, nil
	case int64:
		return value{k: kInt, i: x, literal: strconv.FormatInt(x, 10)}, nil
	case string:
		return value{k: kString, s: x}, nil
	case []any:
		a := newArray()
		for i, item := range x {
			v, err := phpValue(item)
			if err != nil {
				return value{}, err
			}
			a.set(key{isInt: true, i: int64(i)}, v)
		}

		return value{k: kArray, a: a}, nil
	}

	return value{}, fmt.Errorf("validation: Prepare merged a %T", x)
}

// inputs is validate up to the route parameters: the input and query as the global middleware
// leaves them, the files, and what was read of r.Body.
func (d *Decoder[T]) inputs(r *http.Request) (data, query, files *array, body []byte, refusal *Refusal) {
	if !utf8.ValidString(r.URL.Path) {
		return nil, nil, nil, nil, malformedURL
	}
	max := d.policy.MaxBytes
	if r.ContentLength > max {
		return nil, nil, nil, nil, postTooLarge
	}
	if r.Body != nil {
		var err error
		reader := io.Reader(r.Body)
		if max < math.MaxInt64 {
			reader = io.LimitReader(r.Body, max+1)
		}
		if body, err = io.ReadAll(reader); err != nil {
			return nil, nil, nil, body, unreadable
		}
		if int64(len(body)) > max {
			return nil, nil, nil, body, postTooLarge
		}
	}
	data = newArray()
	if ct := asciiLower(r.Header.Get("Content-Type")); strings.Contains(ct, "/json") || strings.Contains(ct, "+json") {
		data = input(body)
	} else if d.forms {
		if post, uploads, ok := formInput(r, body, d.maxUpload); ok {
			data, files = post, uploads
		}
	}
	if d.query {
		query = queryVars(r.URL.RawQuery)
	}
	if middleware(query, data, d.keep) {
		return nil, nil, nil, body, keysTooLarge
	}

	return data, query, files, body, nil
}

func unprocessable(errors *array, c *catalog) *Refusal {
	var w phpjson.Writer
	w.Raw(`{"message":`)
	w.String(summary(errors, c))
	w.Raw(`,"errors":`)
	start := len(w.Text())
	if encode(&w, value{k: kArray, a: errors}) != nil {
		return serverError
	}
	end := len(w.Text())
	w.Raw("}")
	body := []byte(w.Text())

	return &Refusal{Status: http.StatusUnprocessableEntity, Body: body, errors: body[start:end]}
}

// errNotUTF8 is json_encode's failure on a string that isn't UTF-8.
var errNotUTF8 = errors.New("validation: a string that isn't UTF-8")

// encode writes v as json_encode does with no flags. It fails on a float json_encode can't write,
// and on a string or key that isn't UTF-8.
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
		if !utf8.ValidString(v.s) {
			return errNotUTF8
		}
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
				if !utf8.ValidString(k.text()) {
					return errNotUTF8
				}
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
	case kFile:
		w.Raw("{}")
	}

	return nil
}
