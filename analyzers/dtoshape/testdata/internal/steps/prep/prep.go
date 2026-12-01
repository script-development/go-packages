package prep

import (
	"context"

	"example.test/orchard/internal/baskets"
)

type Rinse struct{}

func NewRinse() *Rinse { return nil }

func (*Rinse) Execute(_ context.Context, _ baskets.Seed) error { return nil }
