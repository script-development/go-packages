package validation

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/script-development/go-packages/phpjson"
)

type LedgerDistinctInput struct {
	Entries Field[[]LedgerDistinctEntry] `json:"entries" rules:"bail|required|array|max:100|ledger_distinct"`
}

type LedgerDistinctEntry struct {
	Date      Field[string] `json:"date" rules:"required|string"`
	IsPresent Field[bool]   `json:"is_present" rules:"required|boolean"`
}

type LedgerKeys struct {
	Names Field[[]string] `json:"names" rules:"required|array|max:100" items:"string"`
}

// ledgerDistinct is the recorder's LedgerDistinct: array_column($value, 'date') holds no date
// twice, whatever keys the items are under.
var ledgerDistinct = Rule{Name: "ledger_distinct", CheckContext: func(_ context.Context, c Call) (bool, error) {
	keys, ok := c.Data.Keys(c.Attribute)
	if !ok {
		return true, nil
	}
	seen := map[any]bool{}
	for _, k := range keys {
		item, ok := c.Data.Item(c.Attribute, k)
		if !ok {
			continue
		}
		date, ok := item.Get("date")
		if !ok {
			continue
		}
		if seen[date] {
			return false, nil
		}
		seen[date] = true
	}

	return true, nil
}}

// answerLedgerKeys serves one row as the recorder's routes /api/ledger/distinct, with the ledger
// locale, and /api/ledger/keys do. /api/ledger/keys rebuilds validated() from the filled field's
// values, keys and list alone.
func answerLedgerKeys(t *testing.T, r fixtureRow) (int, string) {
	t.Helper()
	catalog, _ := loadLedgerCatalog(t)
	distinct := MustNewWith[LedgerDistinctInput](Policy{MaxBytes: noBound}, Options{Catalog: catalog, Rules: []Rule{ledgerDistinct}})
	keyed := MustNew[LedgerKeys](Policy{MaxBytes: noBound})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/ledger/distinct", func(w http.ResponseWriter, req *http.Request) {
		valid, refusal := distinct.validate(req)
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
	mux.HandleFunc("POST /api/ledger/keys", func(w http.ResponseWriter, req *http.Request) {
		in, refusal := keyed.Decode(req)
		if refusal != nil {
			refusal.Write(w)

			return
		}
		names, _ := in.Names.Get()
		keys, list := in.Names.Keys()
		rebuilt, texts := newArray(), newArray()
		for n, k := range keys {
			rebuilt.set(phpKey(k), value{k: kString, s: names[n]})
			texts.set(key{isInt: true, i: int64(n)}, value{k: kString, s: k})
		}
		valid := newArray()
		valid.set(phpKey("names"), value{k: kArray, a: rebuilt})
		var v, ks phpjson.Writer
		if err := encode(&v, value{k: kArray, a: valid}); err != nil {
			t.Fatal(err)
		}
		if err := encode(&ks, value{k: kArray, a: texts}); err != nil {
			t.Fatal(err)
		}
		if list != rebuilt.isList() {
			t.Errorf("Keys says list %v for keys %q", list, keys)
		}
		_, _ = w.Write([]byte(`{"valid":` + v.Text() + `,"keys":` + ks.Text() + `,"list":` + strconv.FormatBool(list) + "}"))
	})
	req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	return rec.Code, rec.Body.String()
}

// TestLedgerKeysRows holds each row of ledger-keys.json to Laravel's answer.
func TestLedgerKeysRows(t *testing.T) {
	t.Parallel()

	for _, r := range loadFixture(t, "ledger-keys.json").Rows {
		t.Run(r.Name, func(t *testing.T) {
			if status, body := answerLedgerKeys(t, r); status != r.Status || body != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", status, body, r.Status, r.Response)
			}
		})
	}
}

// TestLedgerKeysData holds Keys and Item to every key form PHP keeps, through a nested walk, and
// to false where there is no array.
func TestLedgerKeysData(t *testing.T) {
	t.Parallel()

	forms := []string{"1", "-1", "01", "1.5", "a.b", "a*"}
	var body strings.Builder
	body.WriteString(`{"names":{`)
	for n, k := range forms {
		if n > 0 {
			body.WriteString(",")
		}
		body.WriteString(strconv.Quote(k) + `:{"v":` + strconv.Quote(k) + "}")
	}
	body.WriteString(`},"scalar":"x","list":[5],` +
		`"books":{"a.b":{"lines":{"1":{"date":"one"},"x.y":{"date":"two"}}}}}`)
	d := Data{input([]byte(body.String()))}

	keys, ok := d.Keys("names")
	if !ok || !slices.Equal(keys, forms) {
		t.Fatalf("Keys gave %q %v, want %q", keys, ok, forms)
	}
	for _, k := range keys {
		item, ok := d.Item("names", k)
		if v, _ := item.Get("v"); !ok || v != k {
			t.Errorf("Item(names, %q) gave %v %v", k, v, ok)
		}
	}

	outer, ok := d.Item("books", "a.b")
	inner, _ := outer.Keys("lines")
	line, found := outer.Item("lines", "x.y")
	if date, _ := line.Get("date"); !ok || !found || !slices.Equal(inner, []string{"1", "x.y"}) || date != "two" {
		t.Errorf("the nested walk gave %q and %v", inner, date)
	}

	for _, c := range []struct {
		name string
		ok   bool
	}{
		{"Keys of a string", second(d.Keys("scalar"))},
		{"Keys of a missing key", second(d.Keys("nothing"))},
		{"Keys under a star", second(d.Keys("names.a*"))},
		{"Item that is a number", second(d.Item("list", "0"))},
		{"Item under a missing key", second(d.Item("names", "2"))},
		{"Item of a string", second(d.Item("scalar", "0"))},
	} {
		if c.ok {
			t.Errorf("%s found something", c.name)
		}
	}
}

func second[A, B any](_ A, b B) B { return b }

// TestLedgerKeysField holds Keys to nil and false for a struct list, a null list, and a string
// that no type rule judged.
func TestLedgerKeysField(t *testing.T) {
	t.Parallel()

	decode := func(body string) Field[[]string] {
		type Input struct {
			Names   Field[[]string]              `json:"names" rules:"sometimes|nullable|array" items:"string"`
			Entries Field[[]LedgerDistinctEntry] `json:"entries" rules:"sometimes|array"`
		}
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		in, refusal := MustNew[Input](Policy{MaxBytes: noBound}).Decode(req)
		if refusal != nil {
			t.Fatalf("refused %s", refusal.Body)
		}
		if keys, list := in.Entries.Keys(); keys != nil || list {
			t.Errorf("a struct list gave keys %q %v", keys, list)
		}

		return in.Names
	}
	for _, body := range []string{`{"entries":[{"date":"d","is_present":true}]}`, `{"names":null}`} {
		if keys, list := decode(body).Keys(); keys != nil || list {
			t.Errorf("%s gave keys %q %v", body, keys, list)
		}
	}

	keyed := decodeKeys(t, `{"names":{"b":"x","a":"y"}}`)
	keys, _ := keyed.Keys()
	keys[0] = "z"
	if again, _ := keyed.Keys(); !slices.Equal(again, []string{"b", "a"}) {
		t.Errorf("an edit to Keys' slice gave %q on the next call", again)
	}

	for _, c := range []struct {
		body string
		keys []string
		list bool
	}{
		{`{"ids":[5,6]}`, []string{"0", "1"}, true},
		{`{"ids":{"b":1,"a":2}}`, []string{"b", "a"}, false},
	} {
		type Ints struct {
			Ids Field[[]int64] `json:"ids" rules:"required|array" items:"integer"`
		}
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(c.body))
		req.Header.Set("Content-Type", "application/json")
		in, refusal := MustNew[Ints](Policy{MaxBytes: noBound}).Decode(req)
		if keys, list := in.Ids.Keys(); refusal != nil || !slices.Equal(keys, c.keys) || list != c.list {
			t.Errorf("%s gave keys %q %v, refusal %v", c.body, keys, list, refusal)
		}
	}

	type Untyped struct {
		Ids Field[[]int64] `json:"ids" rules.extra:"array" rules.more:"min:1" items.extra:"integer"`
	}
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"ids":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	in, refusal := MustNewWith[Untyped](Policy{MaxBytes: noBound}, Options{
		Sets:     []string{"extra", "more"},
		RulesFor: func(*http.Request, Data) (Choice, error) { return Choice{Sets: []string{"more"}}, nil },
	}).Decode(req)
	if keys, list := in.Ids.Keys(); refusal != nil || !in.Ids.Absent() || keys != nil || list {
		t.Errorf("a string no type rule judged gave keys %q %v, refusal %v", keys, list, refusal)
	}
}

func decodeKeys(t *testing.T, body string) Field[[]string] {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	in, refusal := MustNew[LedgerKeys](Policy{MaxBytes: noBound}).Decode(req)
	if refusal != nil {
		t.Fatalf("refused %s", refusal.Body)
	}

	return in.Names
}
