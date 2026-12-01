package steps

import (
	"context"

	"example.test/orchard/internal/baskets"
	"example.test/orchard/internal/yields"
)

type Pick struct{ rows int }

func NewPick(rows int) *Pick { return &Pick{rows: rows} }

func (p *Pick) Execute(_ context.Context, _ baskets.Seed) (yields.Crop, error) {
	return yields.Crop{}, nil
}

type Sort struct{}

func NewSort() Sort { return Sort{} }

func (Sort) Execute(_ context.Context, _ baskets.Kernel) error { return nil }

type fault = error

type Weigh struct{}

func NewWeigh() *Weigh { return nil }

func (Weigh) Execute(_ context.Context, _ baskets.Seed) (yields.Crop, fault) {
	return yields.Crop{}, nil
}

type Replant struct{ *Pick }

func NewReplant(p *Pick) *Replant { return &Replant{p} }

type sorter struct{}

func (sorter) Execute(_ context.Context, _ any) any { return nil }

type Rows int

func (Rows) Execute(_ context.Context, _ any) any { return nil }

func Execute(_ context.Context, _ any) any { return nil }
