package validation

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// The bodies a request could use to make the parser or a rule slow: a long run of one character
// where a number or a label is read, many items, deep nesting, and keys near Laravel's bound.
func BenchmarkBodies(b *testing.B) {
	long := strings.Repeat("1", 100_000)
	items := `{"label":"a","value":"1.5"},`
	for _, c := range []struct {
		name string
		body string
	}{
		{"100 kB numeric value", `{"kind":"sample","group":"g","weight":1,"readings":[{"label":"a","value":"` + long + `"}]}`},
		{"100 kB integer weight", `{"kind":"sample","group":"g","weight":"` + long + `","readings":[{"label":"a","value":1}]}`},
		{"100 kB JSON number", `{"kind":"sample","group":"g","weight":` + long + `,"readings":[{"label":"a","value":` + long + `}]}`},
		{"100 kB label", `{"kind":"sample","group":"g","weight":1,"readings":[{"label":"` + strings.Repeat("a", 100_000) + `","value":1}]}`},
		{"100 kB of spaces", `{"kind":"sample","group":"` + strings.Repeat(" ", 50_000) + `"}`},
		{"100 kB date", `{"owner_id":1,"round":1,"round_label":"r","opened_at":"` + long + `","closed_at":"2026-` + long + `"}`},
		{"100 000 readings", `{"kind":"sample","group":"g","weight":1,"readings":[` + strings.Repeat(items, 100_000) + `{"label":"a","value":1}]}`},
		{"100 000 readings unvalidated", `{"kind":"probe","group":"g","mark":{"code":"c","level":1},"readings":[` + strings.Repeat(items, 100_000) + `1]}`},
		{"511 nested arrays", `{"kind":"probe","group":"g","mark":{"code":"c","level":1},"readings":` + strings.Repeat("[", 510) + strings.Repeat("]", 510) + `}`},
		{"100 000 nested arrays", `{"kind":"probe","readings":` + strings.Repeat("[", 100_000) + strings.Repeat("]", 100_000) + `}`},
		{"20 MiB key", `{"kind":"sample","group":"g","weight":1,"readings":[{"label":"a","value":1}],"` + strings.Repeat("k", maxKeyBytes-65) + `":1}`},
	} {
		decoder := MustNew[Entry](Policy{MaxBytes: noBound})
		if strings.Contains(c.body, "owner_id") {
			b.Run(c.name, func(b *testing.B) { run(b, MustNew[Round](Policy{MaxBytes: noBound}).validate, c.body) })

			continue
		}
		b.Run(c.name, func(b *testing.B) { run(b, decoder.validate, c.body) })
	}
}

func run(b *testing.B, validate func(*http.Request) (*array, *Refusal), body string) {
	b.SetBytes(int64(len(body)))
	for b.Loop() {
		req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		validate(req)
	}
}

// The same, under the policies: the ISO date pattern, the PlainText scan and the KnownFields walk.
func BenchmarkPolicies(b *testing.B) {
	long := strings.Repeat("1", 100_000)
	for _, c := range []struct {
		name   string
		policy Policy
		round  bool
		body   string
	}{
		{"ISODates on 100 kB of digits", Policy{ISODates: true, MaxBytes: noBound}, true, `{"owner_id":1,"round":1,"round_label":"r","opened_at":"` + long + `","closed_at":"2026-` + long + `"}`},
		{"ISODates on a 100 kB fraction", Policy{ISODates: true, MaxBytes: noBound}, true, `{"owner_id":1,"round":1,"round_label":"r","opened_at":"2026-01-01T10:00:00.` + long + `","closed_at":"2026-01-01T10:00:01Z"}`},
		{"PlainText on a 100 kB label", Policy{PlainText: true, MaxBytes: noBound}, false, `{"kind":"sample","group":"g","weight":1,"readings":[{"label":"` + strings.Repeat("é", 50_000) + `","value":1}]}`},
		{"KnownFields on 100 000 keys", Policy{KnownFields: true, MaxBytes: noBound}, false, `{"kind":"sample","group":"g","weight":1,"readings":[{"label":"a","value":1}]` + func() string {
			var s strings.Builder
			for i := range 100_000 {
				s.WriteString(`,"k` + strconv.Itoa(i) + `":1`)
			}

			return s.String()
		}() + `}`},
		{"KnownFields on 100 000 readings", Policy{KnownFields: true, MaxBytes: noBound}, false, `{"kind":"sample","group":"g","weight":1,"readings":[` + strings.Repeat(`{"label":"a","value":1,"x":1},`, 100_000) + `{"label":"a","value":1}]}`},
	} {
		if c.round {
			b.Run(c.name, func(b *testing.B) { run(b, MustNew[Round](c.policy).validate, c.body) })

			continue
		}
		b.Run(c.name, func(b *testing.B) { run(b, MustNew[Entry](c.policy).validate, c.body) })
	}
}
