package steps

import (
	"context"

	"example.test/orchard/internal/shapes"
)

type Prune struct{} // want `action Prune has no Execute method`

func NewPrune() *Prune { return nil }

type Graft struct{} // want `action Graft exports Ungraft, and an action exports only Execute`

func NewGraft() *Graft { return nil }

func (Graft) Execute(_ context.Context, _ shapes.Basket) error { return nil }

func (*Graft) Ungraft() {}

type shears struct{}

func (shears) Sharpen() error { return nil }

type Trim struct { // want `action Trim exports Sharpen`
	shears
}

func NewTrim() Trim { return Trim{} }

func (Trim) Execute(_ context.Context, _ shapes.Basket) error { return nil }

type Water struct{} // want `Water.Execute's parameters must be \(context.Context, input\)`

func NewWater() *Water { return nil }

func (Water) Execute(_ shapes.Basket, _ context.Context) error { return nil }

type Spray struct{} // want `Spray.Execute's parameters must be \(context.Context, input\)`

func NewSpray() *Spray { return nil }

func (Spray) Execute(_ context.Context, _ shapes.Basket, _ int) error { return nil }

type Mulch struct{} // want `action Mulch has no function NewMulch returning it`

func (Mulch) Execute(_ context.Context, _ shapes.Basket) error { return nil }

type Fence struct{} // want `action Fence has no function NewFence returning it`

func NewFence() *Pick { return nil }

func (Fence) Execute(_ context.Context, _ shapes.Basket) error { return nil }

type Hedge struct{} // want `action Hedge has no function NewHedge returning it`

var NewHedge = func() *Hedge { return nil }

func (Hedge) Execute(_ context.Context, _ shapes.Basket) error { return nil }
