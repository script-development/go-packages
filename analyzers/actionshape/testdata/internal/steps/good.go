package steps

import (
	"context"

	"example.test/orchard/internal/shapes"
)

type Pick struct{ rows int }

func NewPick(rows int) *Pick { return &Pick{rows: rows} }

func (p *Pick) Execute(ctx context.Context, in shapes.Basket) (int, error) { return p.count(), nil }

func (p *Pick) count() int { return p.rows }

type Sort struct{}

func NewSort() Sort { return Sort{} }

func (Sort) Execute(_ context.Context, _ shapes.Basket) error { return nil }

type Replant struct{ *Pick }

func NewReplant(p *Pick) *Replant { return &Replant{p} }

type ladder struct{}

func (ladder) Climb() {}

type Picker interface{ Pick() }

type Steps = ladder

type Rows int

func (Rows) Sum() int { return 0 }
