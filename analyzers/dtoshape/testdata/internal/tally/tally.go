package tally // want `dtoshape: rawjson names example.test/orchard/internal/tally.Note.Extra, which is in no input or result package`

import "encoding/json"

type Note struct {
	Count  int
	Extra  any
	hidden any
}

type Tree struct {
	Label string
	Kids  []*Tree
}

type Opt[T any] struct {
	Value T
	set   bool
}

type Thing interface{ Grow() }

type Fault struct{}

func (*Fault) Error() string { return "" }

type wrap struct{ Inner any }

type Wrapped struct{ wrap }

type Field[T any] struct{ v T }

type Quiet struct {
	Size  int
	cache any
}

type Loop[T any] struct {
	Value T
	Next  *Loop[T]
	Kids  map[string][]Loop[T]
}

type Box struct{ Raw json.RawMessage }

type Pair[A, B any] struct {
	First  A
	Second B
}

type Knot struct {
	Self  *Knot
	Peers map[string][]Knot
	Extra any
}
