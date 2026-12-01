package steps

import (
	"context"

	"example.test/orchard/internal/baskets"
	"example.test/orchard/internal/tally"
	"example.test/orchard/internal/yields"
)

type Plant struct{}

func NewPlant() *Plant { return nil }

func (Plant) Execute(_ context.Context, _ *baskets.Seed) error { return nil } // want `Plant.Execute takes \*baskets.Seed, and an input is a struct type declared in an input package`

type Water struct{}

func NewWater() *Water { return nil }

func (Water) Execute(_ baskets.Seed, _ context.Context) error { return nil }

type Spray struct{}

func NewSpray() *Spray { return nil }

func (Spray) Execute(_ context.Context, _ baskets.Seed, _ int) (yields.Crop, int) { // want `Spray.Execute returns \(yields.Crop, int\), and an action returns \(R, error\) or error`
	return yields.Crop{}, 0
}

type Prune struct{}

func NewPrune() *Prune { return nil }

func (Prune) Execute(_ context.Context, _ yields.Crop) error { return nil } // want `Prune.Execute takes yields.Crop, and an input`

type Graft struct{}

func NewGraft() *Graft { return nil }

func (Graft) Execute(_ context.Context, _ baskets.Tags) error { return nil } // want `Graft.Execute takes baskets.Tags, and an input`

type Hoe struct{}

func NewHoe() *Hoe { return nil }

func (Hoe) Execute(_ context.Context, _ tally.Note) error { return nil } // want `Hoe.Execute takes tally.Note, and an input`

type Hull struct{}

func NewHull() *Hull { return nil }

func (Hull) Execute(_ context.Context, _ baskets.Husk) error { return nil } // want `Hull.Execute takes baskets.Husk, and an input`

type Rake struct{}

func NewRake() *Rake { return nil }

func (Rake) Execute(_ context.Context, _ struct{ Rows int }) error { return nil } // want `Rake.Execute takes struct{Rows int}, and an input`

type Thresh struct{}

func NewThresh() *Thresh { return nil }

func (Thresh) Execute(_ context.Context, _ ...baskets.Seed) error { return nil } // want `Thresh.Execute takes \[\]baskets.Seed, and an input`

type Till struct{}

func NewTill() *Till { return nil }

func (Till) Execute(_ context.Context, _ baskets.Seed) (*yields.Crop, error) { return nil, nil } // want `Till.Execute returns \*yields.Crop, and a result is a struct type declared in a result package`

type Sow struct{}

func NewSow() *Sow { return nil }

func (Sow) Execute(_ context.Context, _ baskets.Seed) (baskets.Seed, error) { // want `Sow.Execute returns baskets.Seed, and a result`
	return baskets.Seed{}, nil
}

type Reap struct{}

func NewReap() *Reap { return nil }

func (Reap) Execute(_ context.Context, _ baskets.Seed) {} // want `Reap.Execute returns nothing, and an action returns \(R, error\) or error`

type Mow struct{}

func NewMow() *Mow { return nil }

func (Mow) Execute(_ context.Context, _ baskets.Seed) yields.Crop { return yields.Crop{} } // want `Mow.Execute returns yields.Crop, and an action returns`

type Dig struct{}

func NewDig() *Dig { return nil }

func (Dig) Execute(_ context.Context, _ baskets.Seed) (yields.Crop, error, error) { // want `Dig.Execute returns \(yields.Crop, error, error\), and an action returns`
	return yields.Crop{}, nil, nil
}

type Bale struct{}

func NewBale() *Bale { return nil }

func (Bale) Execute(_ context.Context, _ baskets.Seed) (yields.Crop, *tally.Fault) { // want `Bale.Execute returns \(yields.Crop, \*tally.Fault\), and an action returns`
	return yields.Crop{}, nil
}

type Glean struct{}

func NewGlean() *Glean { return nil }

func (Glean) Execute(_ baskets.Seed) *yields.Crop { return nil } // want `Glean.Execute returns \*yields.Crop, and an action returns`
