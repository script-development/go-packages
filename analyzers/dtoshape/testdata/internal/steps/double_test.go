package steps

import "context"

type Stub struct{}

func (Stub) Execute(_ context.Context, _ any) any { return nil }
