package validation

import (
	"strings"
	"testing"
	"time"
)

type Remark struct {
	Contact Field[string]       `json:"contact" rules:"required|string|max:20"`
	Title   Field[string]       `json:"title" rules:"required|string|min:3|max:40"`
	Date    Field[Date]         `json:"date" rules:"sometimes|date|after:due"`
	Due     Field[Date]         `json:"due" rules:"sometimes|date"`
	Count   Field[int64]        `json:"count" rules:"sometimes|integer|min:1|max:9"`
	Kind    Field[string]       `json:"kind" rules:"sometimes|in:a,b"`
	Items   Field[[]RemarkItem] `json:"items" rules:"sometimes|array"`
	Code    Field[string]       `json:"code" rules:"sometimes|string|max:3"`
	Text    Field[string]       `json:"note" rules:"sometimes|string"`
	Memo    Field[string]       `json:"memo" rules:"sometimes|string"`
	Email   Field[string]       `json:"email" rules:"sometimes|email|min:20"`
	Cc      Field[string]       `json:"cc" rules:"sometimes|email"`
}

type RemarkItem struct {
	Label Field[string] `json:"label" rules:"required|string|max:8"`
}

// loadMessages reads the recorder's RemarkRequest::messages().
func loadMessages(t *testing.T) []Line {
	t.Helper()
	var src [][2]string
	read(t, "testdata/messages-remarks.json", &src)
	out := make([]Line, len(src))
	for i, l := range src {
		out[i] = Line{l[0], l[1]}
	}

	return out
}

// TestMessagesGerman holds each row of messages-de.json, under the de catalog, to Laravel's answer.
func TestMessagesGerman(t *testing.T) {
	t.Parallel()

	validate := MustNewWith[Remark](Policy{MaxBytes: noBound}, Options{Catalog: loadCatalog(t), Messages: loadMessages(t)}).validate
	for _, r := range loadFixture(t, "messages-de.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := serveBody(t, validate, r.body(t)); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

type Recast struct {
	Shade Field[string] `json:"shade" rules:"required|string|in:a:VALUES,b"`
}

// TestRecastRows holds each row of recast.json, under RecastRequest::messages(), to Laravel's answer.
func TestRecastRows(t *testing.T) {
	t.Parallel()

	validate := MustNewWith[Recast](Policy{MaxBytes: noBound}, Options{Messages: []Line{{"shade.in", "Pick :values or :Values."}}}).validate
	for _, r := range loadFixture(t, "recast.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := serveBody(t, validate, r.body(t)); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestMessagesPatternsOnALongKey times the patterns once on a 1 MiB key of segments, and once on
// one of a single character.
func TestMessagesPatternsOnALongKey(t *testing.T) {
	validate := MustNewWith[Remark](Policy{MaxBytes: noBound}, Options{Messages: []Line{{"items.*.x.*.label", "a"}, {"*.*.label", "b"}}}).validate
	for _, c := range []struct{ key, want string }{
		{strings.Repeat("x.", 1<<19), `"message":"The items.x.`},
		{strings.Repeat("x", 1<<20), `"message":"b"`},
	} {
		start := time.Now()
		_, got := serveBody(t, validate, []byte(`{"contact":"ann","title":"abc","items":{"`+c.key+`":{}}}`))
		if !strings.Contains(got, c.want) {
			t.Fatalf("%.300s", got)
		}
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("took %v", elapsed)
		}
	}
}

func TestMessagesRefused(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name     string
		messages []Line
		want     string
	}{
		{"a key not UTF-8", []Line{{"title\xff", "x"}}, "isn't UTF-8"},
		{"a text not UTF-8", []Line{{"title", "\xff"}}, "isn't UTF-8"},
		{"a key twice", []Line{{"title", "a"}, {"max", "b"}, {"title", "c"}}, "twice"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				r := recover()
				err, _ := r.(error)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("panicked with %v, not %q", r, c.want)
				}
			}()
			MustNewWith[Remark](Policy{MaxBytes: noBound}, Options{Messages: c.messages})
		})
	}
}
