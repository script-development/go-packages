package baskets // want `dtoshape: rawjson names example.test/orchard/internal/baskets.Sack.Gone, which matches no field`

import (
	"encoding/json"
	"fmt"

	"example.test/orchard/internal/tally"
)

type Tags map[string]any // want `Tags\[value\] holds any: give it a concrete type`

type bag []any // want `bag\[i\] holds any: give it a concrete type`

type Any = any

type pouch struct {
	Loose any // want `pouch.Loose holds any`
}

type Sack struct {
	Loose    any                         // want `Sack.Loose holds any: give it a concrete type`
	Blank    interface{}                 // want `Sack.Blank holds any`
	Via      Any                         // want `Sack.Via holds any`
	Keyed    map[any]string              // want `Sack.Keyed\[key\] holds any`
	Slots    [3]any                      // want `Sack.Slots\[i\] holds any`
	Deep     [][]map[string]*any         // want `Sack.Deep\[i\]\[i\]\[value\] holds any`
	Named    fmt.Stringer                // want `Sack.Named holds fmt.Stringer`
	Thing    tally.Thing                 // want `Sack.Thing holds tally.Thing`
	Note     tally.Note                  // want `Sack.Note.Extra holds any`
	Kept     tally.Wrapped               // want `Sack.Kept.wrap.Inner holds any`
	Maybe    tally.Opt[any]              // want `Sack.Maybe\[T\] holds any`
	Held     tally.Field[any]            // want `Sack.Held\[T\] holds any`
	Heldm    tally.Field[map[string]any] // want `Sack.Heldm\[T\]\[value\] holds any`
	Heldl    tally.Field[[]fmt.Stringer] // want `Sack.Heldl\[T\]\[i\] holds fmt.Stringer`
	Raw      json.RawMessage             // want `Sack.Raw holds json.RawMessage, which only a field the rawjson setting names may`
	Raws     map[string]json.RawMessage  // want `Sack.Raws\[value\] holds json.RawMessage`
	Stale    string                      // want `dtoshape: rawjson names example.test/orchard/internal/baskets.Sack.Stale, which holds no json.RawMessage`
	Mixed    map[string]any              // want `Sack.Mixed\[value\] holds any`
	Bag      bag
	Tags     Tags
	Pouch    pouch
	Pages    Page[any]                                        // want `Sack.Pages\[T\] holds any`
	Knot     tally.Knot                                       // want `Sack.Knot.Extra holds any`
	Envelope struct{ Payload json.RawMessage }                // want `Sack.Envelope.Payload holds json.RawMessage, which only a field the rawjson setting names may`
	Pair     tally.Pair[tally.Box, struct{ Inner tally.Box }] // want `Sack.Pair\[B\].Inner.Raw holds json.RawMessage`
	Meta     struct{ Extra any }                              // want `Sack.Meta.Extra holds any`
	Inner    struct{ deep any }                               // want `Sack.Inner.deep holds any`
	secret   any                                              // want `Sack.secret holds any`
}

type Copied tally.Note // want `Copied.Extra holds any: give it a concrete type`

type Opted tally.Opt[any] // want `Opted\[T\] holds any: give it a concrete type` `Opted.Value holds any: give it a concrete type`

type Lot tally.Field[any] // want `Lot\[T\] holds any: give it a concrete type`

type Page[T any] struct{ Items []T } // want `Page is generic, so what it holds can't be judged: declare it with concrete types`

type Grower interface{ Grow() } // want `Grower is an interface, and an input or result type is concrete`
