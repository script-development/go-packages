package validation

import (
	"bytes"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"
)

// TestPoliciesOnlyAddRefusals runs every recorded row under each policy alone, and AllowDateOnly
// with ISODates: no row Laravel refused passes, and the rows whose answer changes are the ones the
// README names for it. For ISODates the README names the rows it leaves as they are.
func TestPoliciesOnlyAddRefusals(t *testing.T) {
	t.Parallel()

	readme, err := os.ReadFile("../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name   string
		policy Policy
		kept   bool
	}{
		{"MaxBytes", Policy{MaxBytes: 4096}, false},
		{"ISODates", Policy{ISODates: true, MaxBytes: noBound}, true},
		{"AllowDateOnly", Policy{ISODates: true, AllowDateOnly: true, MaxBytes: noBound}, false},
		{"PlainText", Policy{PlainText: true, MaxBytes: noBound}, false},
		{"KnownFields", Policy{KnownFields: true, MaxBytes: noBound}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var changed, kept []string
			for _, f := range []string{"entries.json", "crates.json", "rounds.json", "flags.json", "confirmed.json"} {
				for _, r := range loadFixture(t, f).Rows {
					name := strings.TrimSuffix(f, ".json") + "/" + r.Name
					status, body := answer(t, r, c.policy)
					if status == http.StatusOK && r.Status != http.StatusOK {
						t.Errorf("%s passes, and Laravel refuses it %d", name, r.Status)
					}
					switch {
					case status != r.Status || body != r.Response:
						changed = append(changed, name)
					case f == "rounds.json":
						kept = append(kept, name)
					}
				}
			}
			want := changed
			if c.kept {
				want = kept
			}
			if got := readmeNames(string(readme), c.name); !slices.Equal(got, want) {
				t.Errorf("the README names\n%q\nand the rows are\n%q", got, want)
			}
		})
	}
}

// readmeNames is the rows a README bullet starting with the policy's name lists, in backticks.
func readmeNames(readme, policy string) []string {
	for _, line := range strings.Split(readme, "\n") {
		if strings.HasPrefix(line, "- `"+policy+"`") {
			var names []string
			for _, m := range regexp.MustCompile("`([a-z]+/[^`]+)`").FindAllStringSubmatch(line, -1) {
				names = append(names, m[1])
			}

			return names
		}
	}

	return nil
}

// TestISODates holds ISODates to its form: what it changes has no Laravel equivalent to record.
// after keeps Laravel's timestamps, whole seconds as Carbon reads them.
func TestISODates(t *testing.T) {
	t.Parallel()

	ok := func(opened, closed string) string {
		return `{"valid":{"owner_id":1,"round":1,"round_label":"r","opened_at":"` + opened + `","closed_at":"` + closed + `"}}`
	}
	date := map[string]string{"opened_at": "The opened at field must be a valid date.", "closed_at": "The closed at field must be a valid date."}
	after := "The closed at field must be a date after opened at."
	bad := func(opened bool, closed ...string) string {
		var errs, all []string
		if opened {
			errs, all = append(errs, `"opened_at":["`+date["opened_at"]+`"]`), append(all, date["opened_at"])
		}
		if len(closed) > 0 {
			errs, all = append(errs, `"closed_at":["`+strings.Join(closed, `","`)+`"]`), append(all, closed...)
		}
		message := all[0]
		switch len(all) {
		case 1:
		case 2:
			message += " (and 1 more error)"
		default:
			message += " (and 2 more errors)"
		}

		return `{"message":"` + message + `","errors":{` + strings.Join(errs, ",") + `}}`
	}
	closedDate := date["closed_at"]
	for _, c := range []struct {
		opened, closed, want string
	}{
		{"2026-01-01T10:00:00", "2026-01-01 10:00:01", ok("2026-01-01T10:00:00", "2026-01-01 10:00:01")},
		{"2026-01-01T10:00:00Z", "2026-01-01T12:00:01+02:00", ok("2026-01-01T10:00:00Z", "2026-01-01T12:00:01+02:00")},
		{"2026-01-01T10:00:00.123456789Z", "2026-01-01T10:00:01.1-00:30", ok("2026-01-01T10:00:00.123456789Z", "2026-01-01T10:00:01.1-00:30")},
		{"2024-02-29T23:59:59", "2024-03-01T00:00:00", ok("2024-02-29T23:59:59", "2024-03-01T00:00:00")},
		{"2026-01-01T10:00:00.1", "2026-01-01T10:00:00.9", bad(false, after)},
		{"2026-01-01", "2026-01-02T00:00:00", bad(true)},
		{"2026-01-01t10:00:00", "2026-01-01T10:00:01z", bad(true, closedDate)},
		{"2026-01-01T10:00", "2026-1-2T10:00:00", bad(true, closedDate)},
		{"2026-01-01T24:00:00", "2026-01-02T10:00:60", bad(true, closedDate)},
		{"2026-02-29T10:00:00", "2026-02-30T10:00:00", bad(true, closedDate)},
		{"2026-01-01T10:60:00", "2026-01-01T25:00:00", bad(true, closedDate, after)},
		{"2026-01-01T10:00:00+24:00", "2026-01-01T10:00:00+02:60", bad(true, closedDate, after)},
		{"2026-01-01T10:00:00+0200", "2026-01-01T10:00:00+02", bad(true, closedDate, after)},
		{"2026-01-01T10:00:00.1234567890", "2026-01-01T10:00:00.", bad(true, closedDate, after)},
		{"0000-01-01T00:00:00", "@1700000000", bad(true, closedDate)},
		{"2026-01-01T10:00:00 Z", "2026-01-01 10:00:00 +02:00", bad(true, closedDate, after)},
	} {
		body := `{"owner_id":1,"round":1,"round_label":"r","opened_at":"` + c.opened + `","closed_at":"` + c.closed + `"}`
		_, got := answer(t, fixtureRow{Name: c.opened, Path: "/api/rounds", Body: &body}, Policy{ISODates: true, MaxBytes: noBound})
		if got != c.want {
			t.Errorf("%s, %s:\n got  %s\n want %s", c.opened, c.closed, got, c.want)
		}
	}
}

// TestAllowDateOnly holds AllowDateOnly to Laravel's answer where it takes a date-only value, and
// to ISODates' answer where it refuses one.
func TestAllowDateOnly(t *testing.T) {
	t.Parallel()

	laravel, iso, on := Policy{MaxBytes: noBound}, Policy{ISODates: true, MaxBytes: noBound}, Policy{ISODates: true, AllowDateOnly: true, MaxBytes: noBound}
	for _, c := range []struct {
		opened, closed string
		status         int
		as             Policy
	}{
		{"2026-01-01", "2026-01-02", http.StatusOK, laravel},
		{"2026-01-01", "2026-01-01", http.StatusUnprocessableEntity, laravel},
		{"2026-01-01", "2026-01-01T00:00:01Z", http.StatusOK, laravel},
		{"2026-01-01", "2026-01-01T00:00:00Z", http.StatusUnprocessableEntity, laravel},
		{"2026-01-01", "2026-01-01T02:00:01+02:00", http.StatusOK, laravel},
		{"2026-01-01", "2026-01-01T01:59:59+02:00", http.StatusUnprocessableEntity, laravel},
		{"2026-01-01", "2025-12-31T19:00:01-05:00", http.StatusOK, laravel},
		{"2026-01-01", "2025-12-31T18:59:59-05:00", http.StatusUnprocessableEntity, laravel},
		{"2025-12-31T23:59:59Z", "2026-01-01", http.StatusOK, laravel},
		{"2026-01-01T00:00:00Z", "2026-01-01", http.StatusUnprocessableEntity, laravel},
		{"2026-03-29", "2026-03-29T01:00:01+01:00", http.StatusOK, laravel},
		{"2026-03-29", "2026-03-29T00:59:59+01:00", http.StatusUnprocessableEntity, laravel},
		{"2026-03-29", "2026-03-29T02:00:01+02:00", http.StatusOK, laravel},
		{"2026-03-29", "2026-03-29T01:59:59+02:00", http.StatusUnprocessableEntity, laravel},
		{"2026-10-25", "2026-10-25T02:00:01+02:00", http.StatusOK, laravel},
		{"2026-10-25", "2026-10-25T01:59:59+02:00", http.StatusUnprocessableEntity, laravel},
		{"2026-10-25", "2026-10-25T01:00:01+01:00", http.StatusOK, laravel},
		{"2026-10-25", "2026-10-25T00:59:59+01:00", http.StatusUnprocessableEntity, laravel},
		{"0001-01-01", "9999-12-31", http.StatusOK, laravel},
		{"2026-01-01 ", " 2026-01-02", http.StatusOK, laravel},
		{"0000-01-01", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-02-29", "2026-03-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-1-1", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-01-01T", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-01-01Z", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-01-01+02:00", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-01-01T10:00", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"2026-01-01T10:00:00+0200", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
		{"@1700000000", "2026-01-02T00:00:00Z", http.StatusUnprocessableEntity, iso},
	} {
		body := `{"owner_id":1,"round":1,"round_label":"r","opened_at":"` + c.opened + `","closed_at":"` + c.closed + `"}`
		row := fixtureRow{Name: c.opened, Path: "/api/rounds", Body: &body}
		status, got := answer(t, row, on)
		if _, want := answer(t, row, c.as); status != c.status || got != want {
			t.Errorf("%s, %s: %d\n got  %s\n want %s", c.opened, c.closed, status, got, want)
		}
	}

	in, refusal := MustNew[Round](on).Decode(post(`{"owner_id":1,"round":1,"round_label":"r","opened_at":"2026-03-29","closed_at":"2026-03-30"}`))
	opened, _ := in.OpenedAt.Get()
	if refusal != nil || opened.Text() != "2026-03-29" || !opened.Time().Equal(time.Date(2026, 3, 29, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("%q %v, refusal %+v", opened.Text(), opened.Time(), refusal)
	}
}

// TestMaxBytesLength holds the cap where the Content-Length doesn't say the size: without one
// the bytes read decide, and one past the cap is refused before reading, as Laravel refuses it.
func TestMaxBytesLength(t *testing.T) {
	t.Parallel()

	overstated := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{}"))
	overstated.ContentLength = 1025
	overstated.Header.Set("Content-Type", "application/json")
	if _, refusal := MustNew[Entry](Policy{MaxBytes: 1024}).Decode(overstated); refusal == nil || refusal.Status != http.StatusRequestEntityTooLarge {
		t.Errorf("an overstated length: %+v", refusal)
	}

	d := MustNew[Entry](Policy{MaxBytes: 1024})
	for size, want := range map[int]int{1024: http.StatusUnprocessableEntity, 1025: http.StatusRequestEntityTooLarge, 1 << 20: http.StatusRequestEntityTooLarge} {
		req := httptest.NewRequest(http.MethodPost, "/", io.MultiReader(bytes.NewReader(bytes.Repeat([]byte(" "), size))))
		req.ContentLength = -1
		req.Header.Set("Content-Type", "application/json")
		if _, refusal := d.Decode(req); refusal == nil || refusal.Status != want {
			t.Errorf("%d bytes: %+v, want %d", size, refusal, want)
		}
	}
}

// TestMaxBytesAtTheTop holds the largest caps to the rule that a policy only adds refusals: a
// small body is read whole, its value kept, and a value Laravel refuses still refused.
func TestMaxBytesAtTheTop(t *testing.T) {
	t.Parallel()

	type in struct {
		Group Field[string] `json:"group" rules:"sometimes|string"`
	}
	for _, max := range []int64{math.MaxInt64, math.MaxInt64 - 1} {
		d := MustNew[in](Policy{MaxBytes: max})
		kept, refusal := d.Decode(post(`{"group":"kept"}`))
		if g, ok := kept.Group.Get(); refusal != nil || !ok || g != "kept" {
			t.Errorf("cap %d: %q %v, refusal %+v", max, g, ok, refusal)
		}
		if _, refusal := d.Decode(post(`{"group":12}`)); refusal == nil || refusal.Status != http.StatusUnprocessableEntity {
			t.Errorf("cap %d: a number for a string field answered %+v", max, refusal)
		}
	}
}

func post(body string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")

	return r
}

// TestPlainText holds what the recorded rows can't show: text that isn't UTF-8 is refused, as
// preg_match fails on it and not_regex with it, and Unicode is Go's 17.0.0, where PHP's PCRE2
// 10.42 has 14.0.0 and calls a character assigned since, such as U+1F6DC, unassigned.
func TestPlainText(t *testing.T) {
	t.Parallel()

	if unicode.Version != "17.0.0" {
		t.Errorf("Unicode %s: the README names 17.0.0", unicode.Version)
	}
	for s, want := range map[string]bool{"a\xffb": false, "a\U0001F6DCb": true, "a\U000E0001b": false, "a\u0378b": false, "plain é 😀": true} {
		if plain(s) != want {
			t.Errorf("plain(%q) = %v", s, !want)
		}
	}
}
