package validation

import (
	"bytes"
	"io"
	"net/http"
	"strings"
)

type inputBody struct {
	io.Reader
	io.Closer
}

// debugTypes are get_debug_type's names for the values an input holds.
var debugTypes = [...]string{kNull: "null", kBool: "bool", kInt: "int", kFloat: "float", kString: "string", kArray: "array"}

// Input reads one input before Decode, as $request->input(name) reads it once the global middleware
// has run: the body and the query as this Decoder reads them, without route parameters or files.
// name is data_get's: dots nest, and "*", "{first}" and "{last}" are its segments. s is PHP's
// string cast, so 5 is "5" and true is "1"; null, a missing key and an array are "". typ is
// get_debug_type's name for the value, "null" for a missing key. Input returns the refusal Decode
// would answer before the rules, and the 500 Laravel answers where "{first}" or "{last}" meets a
// value that isn't an array. It puts back what it read of r.Body for the Decode that follows, so
// call it on the request's own goroutine.
func (d *Decoder[T]) Input(r *http.Request, name string) (s, typ string, refusal *Refusal) {
	data, query, _, body, refusal := d.inputs(r)
	if body != nil {
		r.Body = inputBody{io.MultiReader(bytes.NewReader(body), r.Body), r.Body}
	}
	if refusal != nil {
		return "", "", refusal
	}
	if query != nil {
		join(data, query)
	}
	v, ok := inputGet(value{k: kArray, a: data}, strings.Split(name, "."))
	if !ok {
		return "", "", serverError
	}
	if v.k == kArray {
		return "", debugTypes[kArray], nil
	}

	return phpString(v), debugTypes[v.k], nil
}

// inputGet is data_get with a null default. ok is false where data_get throws: on "{first}" or
// "{last}" at a value that isn't an array.
func inputGet(v value, path []string) (value, bool) {
	for i, segment := range path {
		if segment == "*" {
			if v.k != kArray {
				return value{}, true
			}
			for _, item := range v.a.vals {
				if _, ok := inputGet(item, path[i+1:]); !ok {
					return value{}, false
				}
			}

			return value{k: kArray, a: newArray()}, true
		}
		var k key
		switch segment {
		case `\*`, `\{first}`, `\{last}`:
			k = phpKey(segment[1:])
		case "{first}", "{last}":
			if v.k != kArray {
				return value{}, false
			}
			if v.a.len() == 0 {
				return value{}, true
			}
			k = v.a.keys[0]
			if segment == "{last}" {
				k = v.a.keys[v.a.len()-1]
			}
		default:
			k = phpKey(segment)
		}
		if v.k != kArray {
			return value{}, true
		}
		next, ok := v.a.get(k)
		if !ok {
			return value{}, true
		}
		v = next
	}

	return v, true
}
