package validation

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type Ledger struct {
	Account Field[int64]         `json:"account" rules:"sometimes|nullable|integer|exists:ledger_accounts,id"`
	Code    Field[int64]         `json:"code" rules:"sometimes|integer|max:5|exists:ledger_accounts,id"`
	Serial  Field[int64]         `json:"serial" rules:"sometimes|integer|exists:ledger_accounts,id|max:2"`
	Bailed  Field[int64]         `json:"bailed" rules:"bail|sometimes|integer|exists:ledger_accounts,id|max:2"`
	Email   Field[string]        `json:"email" rules:"sometimes|string|unique:ledger_members,email"`
	Alias   Field[string]        `json:"alias" rules:"sometimes|string|unique:ledger_members,email,2,id"`
	Broken  Field[int64]         `json:"broken" rules:"sometimes|integer|exists:ledger_nothing,id"`
	Entries Field[[]LedgerEntry] `json:"entries" rules:"sometimes|array"`
}

// LedgerObject is the recorder's LedgerObjectRequest, whose rule object is named exists.
type LedgerObject struct {
	Account Field[int64] `json:"account" rules:"sometimes|integer|exists"`
}

type LedgerEntry struct {
	Account Field[int64] `json:"account" rules:"required|integer|exists:ledger_accounts,id|max:2"`
	Closed  Field[int64] `json:"closed" rules:"sometimes|integer|ledger_span"`
}

var errLedgerTable = errors.New("no such table: ledger_nothing")

// ledgerRules are the recorder's exists, unique and LedgerSpan over its tables: ledger_accounts
// holds ids 1 to 3, and ledger_members one@example.test as 1 and two@example.test as 2.
func ledgerRules() []Rule {
	members := map[string]int64{"one@example.test": 1, "two@example.test": 2}

	return []Rule{
		{Name: "exists", ByName: true, CheckContext: func(_ context.Context, c Call) (bool, error) {
			if c.Params[0] != "ledger_accounts" {
				return false, errLedgerTable
			}
			var id int64
			switch v := c.Value.(type) {
			case int64:
				id = v
			case string:
				id, _ = strconv.ParseInt(v, 10, 64)
			}

			return id >= 1 && id <= 3, nil
		}},
		{Name: "unique", ByName: true, CheckContext: func(_ context.Context, c Call) (bool, error) {
			s, _ := c.Value.(string)
			id, taken := members[s]
			if taken && len(c.Params) > 2 && c.Params[2] == strconv.FormatInt(id, 10) {
				taken = false
			}

			return !taken, nil
		}},
		{Name: "ledger_span", CheckContext: func(_ context.Context, c Call) (bool, error) {
			closed, ok := c.Value.(int64)
			opened, ok2 := c.Data.Get(c.Attribute[:strings.LastIndexByte(c.Attribute, '.')] + ".opened")
			o, ok3 := opened.(int64)

			return ok && ok2 && ok3 && closed >= o, nil
		}},
	}
}

// loadLedgerCatalog reads the lines the recorder's ledger locale holds, and LedgerRequest's
// messages().
func loadLedgerCatalog(t *testing.T) (Catalog, []Line) {
	t.Helper()
	var src struct {
		Lines      map[string]string
		Attributes [][2]string
		Custom     [][2]string
		Messages   [][2]string
	}
	read(t, "testdata/ledger-catalog.json", &src)
	c := Catalog{Lines: src.Lines}
	for _, l := range src.Attributes {
		c.Attributes = append(c.Attributes, Line{l[0], l[1]})
	}
	for _, l := range src.Custom {
		c.Custom = append(c.Custom, Line{l[0], l[1]})
	}
	var messages []Line
	for _, l := range src.Messages {
		messages = append(messages, Line{l[0], l[1]})
	}

	return c, messages
}

// answerLedger serves one row as the recorder's ledger routes do: /api/ledger/catalog in the
// ledger locale, and /api/ledger/object with LedgerObjectRequest.
func answerLedger(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	catalog, messages := loadLedgerCatalog(t)
	o := Options{Messages: messages, Rules: ledgerRules()}
	localized := o
	localized.Catalog = catalog
	mux := http.NewServeMux()
	for pattern, opts := range map[string]Options{"POST /api/ledger": o, "POST /api/ledger/catalog": localized} {
		validate := MustNewWith[Ledger](Policy{MaxBytes: noBound}, opts).validate
		mux.HandleFunc(pattern, func(w http.ResponseWriter, req *http.Request) {
			valid, refusal := validate(req)
			if refusal != nil {
				refusal.Write(w)

				return
			}
			var j phpjson.Writer
			if err := encode(&j, value{k: kArray, a: valid}); err != nil {
				t.Fatal(err)
			}
			_, _ = w.Write([]byte(`{"valid":` + j.Text() + "}"))
		})
	}
	object := MustNewWith[LedgerObject](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "exists", Check: func(string, any, []string) bool { return false }}}})
	mux.HandleFunc("POST /api/ledger/object", func(w http.ResponseWriter, req *http.Request) {
		if _, refusal := object.validate(req); refusal != nil {
			refusal.Write(w)
		}
	})
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// TestLedgerRows holds each row of ledger.json to Laravel's answer.
func TestLedgerRows(t *testing.T) {
	t.Parallel()

	for _, r := range loadFixture(t, "ledger.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerLedger(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestLedgerError holds a CheckContext's error to Decode's answer: Laravel's 500, the error in
// Err, and no rule run after it.
func TestLedgerError(t *testing.T) {
	t.Parallel()

	type Input struct {
		A Field[int64] `json:"a" rules:"integer|ledger_fail|ledger_seen"`
		B Field[int64] `json:"b" rules:"integer|ledger_seen"`
	}
	var seen []string
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Rules: []Rule{
		{Name: "ledger_fail", CheckContext: func(context.Context, Call) (bool, error) { return false, errLedgerTable }},
		{Name: "ledger_seen", Check: func(a string, _ any, _ []string) bool {
			seen = append(seen, a)

			return true
		}},
	}})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":1,"b":2}`))
	req.Header.Set("Content-Type", "application/json")
	_, refusal := d.Decode(req)
	if refusal == nil || refusal.Status != http.StatusInternalServerError || string(refusal.Body) != "{\n    \"message\": \"Server Error\"\n}" {
		t.Fatalf("got %+v, want Laravel's 500", refusal)
	}
	if !errors.Is(refusal.Err(), errLedgerTable) {
		t.Errorf("Err is %v, want the CheckContext's error", refusal.Err())
	}
	if seen != nil {
		t.Errorf("rules ran after the error: %q", seen)
	}
	req = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"b":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	if _, refusal := d.Decode(req); refusal == nil || refusal.Status != http.StatusUnprocessableEntity || refusal.Err() != nil {
		t.Errorf("got %+v, want a 422 without Err", refusal)
	}
}

type ledgerKey struct{}

// TestLedgerCall holds what a CheckContext is given: the request's context, the dotted
// attribute, the value and parameters as Check gets them, and the input.
func TestLedgerCall(t *testing.T) {
	t.Parallel()

	type Item struct {
		V Field[string] `json:"v" rules:"sometimes|string|ledger_seen:a,b"`
	}
	type Input struct {
		Items Field[[]Item] `json:"items" rules:"sometimes|array"`
	}
	var calls []string
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "ledger_seen", Params: []string{"x", "y"}, CheckContext: func(ctx context.Context, c Call) (bool, error) {
		other, ok := c.Data.Get("items.1.w")
		_, star := c.Data.Get("items.*.w")
		calls = append(calls, strings.Join([]string{
			ctx.Value(ledgerKey{}).(string), c.Attribute, c.Value.(string), strings.Join(c.Params, ","),
			strconv.FormatBool(ok), strconv.FormatBool(star), reflect.ValueOf(other).Kind().String(),
		}, " "))

		return true, nil
	}}}})
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"items":[{"v":"s"},{"w":[1,{"k":"x"}]}]}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(context.WithValue(req.Context(), ledgerKey{}, "request"))
	if _, refusal := d.Decode(req); refusal != nil {
		t.Fatalf("refused: %s", refusal.Body)
	}
	if want := []string{"request items.0.v s a,b true false slice"}; !slices.Equal(calls, want) {
		t.Errorf("got %q, want %q", calls, want)
	}
}

func TestLedgerMustNew(t *testing.T) {
	t.Parallel()

	check := func(string, any, []string) bool { return true }
	checkContext := func(context.Context, Call) (bool, error) { return true, nil }
	type Bare struct {
		A Field[string] `json:"a" rules:"string|exists"`
	}
	type Quoted struct {
		A Field[string] `json:"a" rules:"string|unique:t,c,\"7\",id"`
	}
	type Escaped struct {
		A Field[string] `json:"a" rules:"string|exists:t,c\\,d"`
	}
	type Starred struct {
		A Field[string] `json:"a" rules:"string|unique:t,c,NULL,id,g,*"`
	}
	type ExistsStarred struct {
		A Field[string] `json:"a" rules:"string|exists:t,c,g,*"`
	}
	for _, c := range []struct {
		name string
		f    func()
		want string
	}{
		{"exists without a table", func() {
			MustNewWith[Bare](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "exists", ByName: true, Check: check}}})
		}, `rule "exists" needs a table`},
		{"a quote", func() {
			MustNewWith[Quoted](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "unique", ByName: true, Check: check}}})
		}, "holds a quote or a backslash"},
		{"a backslash", func() {
			MustNewWith[Escaped](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "exists", ByName: true, Check: check}}})
		}, "holds a quote or a backslash"},
		{"a star in unique", func() {
			MustNewWith[Starred](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "unique", ByName: true, Check: check}}})
		}, "holds a *"},
		{"both Check and CheckContext", func() {
			MustNewWith[Bare](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "exists", ByName: true, Check: check, CheckContext: checkContext}}})
		}, "needs one of Check and CheckContext"},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func() {
				err, _ := recover().(error)
				if err == nil || !strings.Contains(err.Error(), c.want) {
					t.Errorf("got %v, want %q", err, c.want)
				}
			}()
			c.f()
		})
	}
	MustNewWith[ExistsStarred](Policy{MaxBytes: noBound}, Options{Rules: []Rule{{Name: "exists", ByName: true, Check: check}}})
}
