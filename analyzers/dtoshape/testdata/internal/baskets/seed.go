package baskets

import (
	"encoding/json"
	"time"

	"example.test/orchard/internal/tally"
)

type Seed struct {
	Name    string
	Planted time.Time
	Stamp   Stamp
	Count   *int
	Rows    []Row
	Grid    [2][]Row
	Index   map[string]Row
	Tree    tally.Tree
	Size    tally.Opt[int]
	Reading tally.Field[int64]
	Rowed   tally.Field[[]Row]
	Quiet   tally.Quiet
	Parent  *Seed
	Loop    tally.Loop[Row]
	Payload json.RawMessage
	Batch   []*json.RawMessage
	Boxed   tally.Box
	inner
}

type Row struct {
	Label string
	next  *Row
}

type inner struct{ depth int }

type Stamp time.Time

type Hush tally.Quiet // want `dtoshape: rawjson names example.test/orchard/internal/baskets.Hush.Size, which holds no json.RawMessage`

type Measure tally.Field[int64]

type Kernel = Seed

type Husk = tally.Note
