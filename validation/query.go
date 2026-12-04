package validation

import "strings"

// queryVars is $_GET as php_default_treat_data fills it: pieces split on "&" with empty ones
// skipped, each counted before it is registered, so the 1001st is dropped.
func queryVars(raw string) *array {
	f := newFormVars()
	for count := 0; raw != ""; {
		var piece string
		piece, raw, _ = strings.Cut(raw, "&")
		if piece == "" {
			continue
		}
		if count++; count > maxInputVars {
			break
		}
		name, val, _ := strings.Cut(piece, "=")
		f.register(urlDecode([]byte(name)), value{k: kString, s: urlDecode([]byte(val))})
	}

	return f.root
}

// join is PHP's body + query, as input() joins them.
func join(body, query *array) {
	for i, k := range query.keys {
		if _, ok := body.get(k); !ok {
			body.set(k, query.vals[i])
		}
	}
}
