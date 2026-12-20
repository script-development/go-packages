package validation

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type LedgerCap struct {
	Label   Field[string]           `json:"label" rules:"sometimes|string" rules.within:"max:{accounts}"`
	Entries Field[[]LedgerCapEntry] `json:"entries" rules:"nullable|array|max:{accounts}"`
	Note    Field[string]           `json:"note" rules:"sometimes|string|max:3"`
}

type LedgerCapEntry struct {
	Account Field[int64] `json:"account" rules.within:"required|integer|exists:ledger_accounts,id"`
}

type LedgerIds struct {
	Ids   Field[[]int64] `json:"ids" rules:"nullable|array|max:{accounts}" items:"integer" items.within:"exists:ledger_accounts,id"`
	Picks Field[[]int64] `json:"picks" rules:"sometimes|array" items:"integer|exists:ledger_accounts,id"`
}

type LedgerOnly struct {
	Ids   Field[[]int64] `json:"ids" rules:"nullable|array|max:100" items.within:"integer|numeric|exists:ledger_accounts,id"`
	Picks Field[[]int64] `json:"picks" rules:"sometimes|array" items:"integer"`
}

type LedgerMember struct {
	Email Field[string] `json:"email" rules:"sometimes|string|unique:ledger_members,email,{member},id"`
}

// ledgerAccounts is what the recorder's rules() counts in ledger_accounts.
const ledgerAccounts = 3

// ledgerCapOptions are LedgerCapRequest's prepareForValidation and rules(): a form's list of one
// null becomes an empty list, and the item rules and the label's max hold only while the list
// isn't over the count.
func ledgerCapOptions() Options {
	return Options{
		Forms: true,
		Rules: ledgerRules(),
		Sets:  []string{"within"},
		Prepare: func(r *http.Request, in Data) ([]Merge, error) {
			ct := r.Header.Get("Content-Type")
			if list, ok := in.List("entries"); ok && len(list) == 1 && list[0] == nil && !strings.Contains(ct, "/json") && !strings.Contains(ct, "+json") {
				return []Merge{{Key: "entries", Value: []any{}}}, nil
			}

			return nil, nil
		},
		RulesFor: func(_ *http.Request, in Data) (Choice, error) {
			c := Choice{Values: map[string]int64{"accounts": ledgerAccounts}}
			entries, _ := in.Get("entries")
			if list, isArray := entries.([]any); !isArray || len(list) <= ledgerAccounts {
				c.Sets = []string{"within"}
			}

			return c, nil
		},
	}
}

// answerLedgerRules serves one row as the recorder's routes /api/ledger/caps, /api/ledger/ids,
// /api/ledger/only and /api/ledger/members/{member} do.
func answerLedgerRules(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	mux := http.NewServeMux()
	route := func(pattern string, validate func(*http.Request) (*array, *Refusal)) {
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
	route("POST /api/ledger/caps", MustNewWith[LedgerCap](Policy{MaxBytes: noBound}, ledgerCapOptions()).validate)
	route("POST /api/ledger/ids", MustNewWith[LedgerIds](Policy{MaxBytes: noBound}, Options{
		Rules: ledgerRules(),
		Sets:  []string{"within"},
		RulesFor: func(_ *http.Request, in Data) (Choice, error) {
			c := Choice{Values: map[string]int64{"accounts": ledgerAccounts}}
			ids, _ := in.Get("ids")
			if list, isArray := ids.([]any); !isArray || len(list) <= ledgerAccounts {
				c.Sets = []string{"within"}
			}

			return c, nil
		},
	}).validate)
	route("POST /api/ledger/only", MustNewWith[LedgerOnly](Policy{MaxBytes: noBound}, Options{
		Rules: ledgerRules(),
		Sets:  []string{"within"},
		RulesFor: func(_ *http.Request, in Data) (Choice, error) {
			ids, _ := in.Get("ids")
			if list, _ := ids.([]any); len(list) > 100 {
				return Choice{}, nil
			}

			return Choice{Sets: []string{"within"}}, nil
		},
	}).validate)
	route("POST /api/ledger/members/{member}", MustNewWith[LedgerMember](Policy{MaxBytes: noBound}, Options{
		Rules: ledgerRules(),
		RulesFor: func(r *http.Request, _ Data) (Choice, error) {
			id, err := strconv.ParseInt(r.PathValue("member"), 10, 64)

			return Choice{Values: map[string]int64{"member": id}}, err
		},
	}).validate)
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	ct := "application/json"
	if r.ContentType != nil {
		ct = *r.ContentType
	}
	req.Header.Set("Content-Type", ct)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// TestLedgerRulesRows holds each row of ledger-rules.json, and of ledger-forms.json, recorded
// through PHP's own server, to Laravel's answer.
func TestLedgerRulesRows(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"ledger-rules.json", "ledger-forms.json"} {
		for _, r := range loadRecorded(t, name, "0").Rows {
			t.Run(strings.TrimSuffix(name, ".json")+"/"+r.Name, func(t *testing.T) {
				if status, body := answerLedgerRules(t, r); status != r.Status || body != r.Response {
					t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
				}
			})
		}
	}
}

// TestLedgerRulesFailures holds what the app's hooks can get wrong to Laravel's 500 for an
// exception, with the cause in Err.
func TestLedgerRulesFailures(t *testing.T) {
	t.Parallel()

	errHook := errors.New("hook")
	type Input struct {
		A Field[string] `json:"a" rules:"sometimes|string|max:{n}" rules.extra:"min:1"`
	}
	for _, c := range []struct {
		name string
		o    Options
		want string
	}{
		{"Prepare's error", Options{
			Prepare:  func(*http.Request, Data) ([]Merge, error) { return nil, errHook },
			RulesFor: func(*http.Request, Data) (Choice, error) { return Choice{}, nil },
		}, "hook"},
		{"a merged value of another type", Options{
			Prepare:  func(*http.Request, Data) ([]Merge, error) { return []Merge{{"a", []any{1.5}}}, nil },
			RulesFor: func(*http.Request, Data) (Choice, error) { return Choice{}, nil },
		}, "Prepare merged a float64"},
		{"RulesFor's error", Options{RulesFor: func(*http.Request, Data) (Choice, error) { return Choice{}, errHook }}, "hook"},
		{"a value not given", Options{RulesFor: func(*http.Request, Data) (Choice, error) { return Choice{}, nil }}, "no value for {n}"},
		{"a set not named", Options{RulesFor: func(*http.Request, Data) (Choice, error) {
			return Choice{Sets: []string{"other"}, Values: map[string]int64{"n": 1}}, nil
		}}, `chose the set "other"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			c.o.Sets = []string{"extra"}
			req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"a":"x"}`))
			req.Header.Set("Content-Type", "application/json")
			_, refusal := MustNewWith[Input](Policy{MaxBytes: noBound}, c.o).Decode(req)
			if refusal == nil || refusal.Status != http.StatusInternalServerError || string(refusal.Body) != string(serverError.Body) {
				t.Fatalf("got %+v, want Laravel's 500", refusal)
			}
			if refusal.Err() == nil || !strings.Contains(refusal.Err().Error(), c.want) {
				t.Errorf("Err is %v, want %q", refusal.Err(), c.want)
			}
		})
	}
}

// TestLedgerRulesPrepare holds Prepare to $request->input() and merge(): it reads the query
// under the body, merges into the body alone, sets a dotted key as Arr::set does, and merges
// each value as PHP holds it.
func TestLedgerRulesPrepare(t *testing.T) {
	t.Parallel()

	type Inner struct {
		B Field[string] `json:"b" rules:"sometimes|string"`
		C Field[string] `json:"c" rules:"sometimes|string"`
	}
	type Input struct {
		A     Field[string] `json:"a" rules:"sometimes|string"`
		M     Field[Inner]  `json:"m" rules:"sometimes|array"`
		N     Field[int64]  `json:"n" rules:"sometimes|integer"`
		T     Field[bool]   `json:"t" rules:"sometimes|boolean"`
		Z     Field[string] `json:"z" rules:"sometimes|nullable|string"`
		Q     Field[string] `json:"q" rules:"sometimes|string"`
		Inner Field[Inner]  `json:"inner" rules:"sometimes|array"`
		QM    Field[Inner]  `json:"qm" rules:"sometimes|array"`
	}
	var seen string
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{Query: true, Prepare: func(_ *http.Request, in Data) ([]Merge, error) {
		q, _ := in.Get("q")
		seen, _ = q.(string)

		return []Merge{{"m.b", "set"}, {"n", int64(7)}, {"t", true}, {"z", nil}, {"inner", []any{}}, {"inner.b", "x"}, {"qm.b", "x"}}, nil
	}})
	req := httptest.NewRequest(http.MethodPost, "/?q=from-query&m[c]=1&qm[c]=1", strings.NewReader(`{"a":"x","m":"text"}`))
	req.Header.Set("Content-Type", "application/json")
	var j phpjson.Writer
	valid, refusal := d.validate(req)
	if refusal != nil {
		t.Fatalf("refused: %s", refusal.Body)
	}
	if err := encode(&j, value{k: kArray, a: valid}); err != nil {
		t.Fatal(err)
	}
	if want := `{"a":"x","m":{"b":"set"},"n":7,"t":true,"z":null,"q":"from-query","inner":{"b":"x"},"qm":{"b":"x"}}`; j.Text() != want || seen != "from-query" {
		t.Errorf("got %s, Prepare read q %q\nwant %s", j.Text(), seen, want)
	}
}

func TestLedgerRulesMustNew(t *testing.T) {
	t.Parallel()

	choose := func(*http.Request, Data) (Choice, error) { return Choice{}, nil }
	type Slot struct {
		A Field[string] `json:"a" rules:"string|max:{n}"`
	}
	type Chosen struct {
		A Field[string] `json:"a" rules:"string" rules.extra:"max:3"`
	}
	type Untyped struct {
		A Field[string] `json:"a" rules.extra:"max:3"`
	}
	type Typed struct {
		A Field[string] `json:"a" rules.extra:"max:3" rules.more:"string"`
	}
	type Clash struct {
		A Field[string] `json:"a" rules:"string" rules.extra:"integer"`
	}
	type OnlySet struct {
		A Field[string] `json:"a" rules.extra:"string"`
	}
	type Selected struct {
		K Field[string] `json:"k" select:"extra" rules:"string"`
		A Field[string] `json:"a" rules.extra:"string"`
	}
	type After struct {
		From Field[Date] `json:"from" rules.extra:"date"`
		To   Field[Date] `json:"to" rules:"date|after:from"`
	}
	type ItemsUnknown struct {
		A Field[[]int64] `json:"a" rules:"array" items:"integer" items.other:"min:1"`
	}
	type ItemsOnStruct struct {
		A Field[LedgerCapEntry] `json:"a" rules:"array" items.extra:"min:1"`
	}
	type ItemsNullable struct {
		A Field[[]int64] `json:"a" rules:"array" items:"integer" items.extra:"nullable"`
	}
	type ItemsClash struct {
		A Field[[]int64] `json:"a" rules:"array" items:"integer" items.extra:"string"`
	}
	type ItemsTyped struct {
		A Field[[]string] `json:"a" rules:"array" items:"string" items.extra:"string|max:3"`
	}
	type ItemsOnlyUntyped struct {
		A Field[[]int64] `json:"a" rules:"array" items.extra:"min:1"`
	}
	type ItemsBothUntyped struct {
		A Field[[]int64] `json:"a" rules:"array" items:"min:1" items.extra:"max:3"`
	}
	type ItemsOneSetUntyped struct {
		A Field[[]int64] `json:"a" rules:"array" items.extra:"integer" items.more:"min:1"`
	}
	type ItemsUntyped struct {
		A Field[[]int64] `json:"a" rules:"array" items:"min:1"`
	}
	type ItemsSetTyped struct {
		A Field[[]int64] `json:"a" rules:"array" items:"min:1" items.extra:"integer"`
	}
	type BadSlot struct {
		A Field[string] `json:"a" rules:"string|max:{N}"`
	}
	for _, c := range []struct {
		name string
		f    func()
		want string
	}{
		{"a {name} without RulesFor", func() { MustNewWith[Slot](Policy{MaxBytes: noBound}, Options{}) }, "needs RulesFor"},
		{"Sets without RulesFor", func() { MustNewWith[Chosen](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}}) }, "needs RulesFor"},
		{"a set's tag without Sets", func() { MustNewWith[OnlySet](Policy{MaxBytes: noBound}, Options{RulesFor: choose}) }, "nor a set of Options.Sets"},
		{"a field whose tags fix no type", func() {
			MustNewWith[Untyped](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "exactly one of"},
		{"a set fixing another type", func() {
			MustNewWith[Clash](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "don't fit a Field[string]"},
		{"a set name that is a select value", func() {
			MustNewWith[Selected](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "is a select value and a set"},
		{"a set given twice", func() {
			MustNewWith[Chosen](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra", "extra"}, RulesFor: choose})
		}, "given twice"},
		{"items.<set> naming no set", func() {
			MustNewWith[ItemsUnknown](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "items.other names no set of Options.Sets"},
		{"items.<set> on a field that isn't a scalar list", func() {
			MustNewWith[ItemsOnStruct](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "and nothing else does"},
		{"nullable in items.<set>", func() {
			MustNewWith[ItemsNullable](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "nullable has no form in a Go slice"},
		{"items.<set> fixing another type", func() {
			MustNewWith[ItemsClash](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "items.extra: "},
		{"items fixing no type, and no set", func() {
			MustNewWith[ItemsUntyped](Policy{MaxBytes: noBound}, Options{})
		}, "items: its rules need exactly one of"},
		{"a set alone fixing no item type", func() {
			MustNewWith[ItemsOnlyUntyped](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "items.extra: its rules need exactly one of"},
		{"items and a set both fixing no type", func() {
			MustNewWith[ItemsBothUntyped](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
		}, "items.extra: its rules need exactly one of"},
		{"one set fixing no item type", func() {
			MustNewWith[ItemsOneSetUntyped](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra", "more"}, RulesFor: choose})
		}, "items.more: its rules need exactly one of"},
		{"a placeholder that isn't snake case", func() { MustNewWith[BadSlot](Policy{MaxBytes: noBound}, Options{RulesFor: choose}) }, "needs a number"},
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
	MustNewWith[Typed](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra", "more"}, RulesFor: choose})
	MustNewWith[After](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
	MustNewWith[ItemsTyped](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
	MustNewWith[ItemsSetTyped](Policy{MaxBytes: noBound}, Options{Sets: []string{"extra"}, RulesFor: choose})
}

type LedgerLoose struct {
	Ids    Field[[]int64]       `json:"ids" rules:"sometimes|array" items.within:"integer"`
	Names  Field[[]string]      `json:"names" rules:"sometimes|array" items.within:"string"`
	Groups Field[[]LedgerGroup] `json:"groups" rules:"sometimes|array"`
	Meta   Field[LedgerGroup]   `json:"meta" rules:"sometimes|array"`
}

type LedgerGroup struct {
	Ids Field[[]int64] `json:"ids" rules:"sometimes|array" items.within:"integer"`
}

// TestLedgerRulesUnjudged holds Decode to a 500 for an item that no chosen set judged and the
// list's Go type can't hold, where Laravel's validated() hands the item on as it came.
func TestLedgerRulesUnjudged(t *testing.T) {
	t.Parallel()

	d := MustNewWith[LedgerLoose](Policy{MaxBytes: noBound}, Options{
		Sets:     []string{"within"},
		RulesFor: func(*http.Request, Data) (Choice, error) { return Choice{}, nil },
	})
	decode := func(body string) (LedgerLoose, *Refusal) {
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		return d.Decode(req)
	}
	for _, c := range []struct{ body, want string }{
		{`{"ids":[1,"x"]}`, "ids.1 holds a string, which no rule judged and a []int64 can't hold"},
		{`{"ids":[null]}`, "ids.0 holds null, which no rule judged and a []int64 can't hold"},
		{`{"ids":[2.5]}`, "ids.0 holds a float, which no rule judged and a []int64 can't hold"},
		{`{"ids":[[1]]}`, "ids.0 holds an array, which no rule judged and a []int64 can't hold"},
		{`{"names":["a",5]}`, "names.1 holds an int, which no rule judged and a []string can't hold"},
		{`{"groups":[{"ids":[1]},{"ids":["x"]}]}`, "groups.1.ids.0 holds a string"},
		{`{"meta":{"ids":[false]}}`, "meta.ids.0 holds a bool"},
	} {
		t.Run(c.body, func(t *testing.T) {
			_, refusal := decode(c.body)
			if refusal == nil || refusal.Status != http.StatusInternalServerError || string(refusal.Body) != string(serverError.Body) ||
				refusal.Err() == nil || !strings.Contains(refusal.Err().Error(), c.want) {
				t.Errorf("got %+v, want a 500 holding %q", refusal, c.want)
			}
		})
	}
	in, refusal := decode(`{"ids":[1,"2",true],"names":["a"]}`)
	if ids, _ := in.Ids.Get(); refusal != nil || !slices.Equal(ids, []int64{1, 2, 1}) {
		t.Errorf("got %v %+v, want the ids filled as integer takes them", ids, refusal)
	}
}

// TestLedgerRulesChoice holds RulesFor to rules() as it reads the request: the input without its
// files, and each chosen set once, however often it is named.
func TestLedgerRulesChoice(t *testing.T) {
	t.Parallel()

	type Input struct {
		Doc  Field[string] `json:"doc" rules:"sometimes|nullable|string"`
		Code Field[string] `json:"code" rules:"sometimes|string" rules.extra:"ledger_seen"`
	}
	var seen []string
	var doc []bool
	d := MustNewWith[Input](Policy{MaxBytes: noBound}, Options{
		Forms: true,
		Sets:  []string{"extra"},
		Rules: []Rule{{Name: "ledger_seen", Check: func(a string, _ any, _ []string) bool {
			seen = append(seen, a)

			return true
		}}},
		RulesFor: func(_ *http.Request, in Data) (Choice, error) {
			_, ok := in.Get("doc")
			doc = append(doc, ok)

			return Choice{Sets: []string{"extra", "extra"}}, nil
		},
	})
	form := "--b\r\nContent-Disposition: form-data; name=\"code\"\r\n\r\nx\r\n" +
		"--b\r\nContent-Disposition: form-data; name=\"doc\"; filename=\"f\"\r\n\r\nhello\r\n--b--\r\n"
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=b")
	d.validate(req)
	if len(seen) != 1 || len(doc) != 1 || doc[0] {
		t.Errorf("the chosen rule ran for %q, and RulesFor saw the file: %v", seen, doc)
	}
}
