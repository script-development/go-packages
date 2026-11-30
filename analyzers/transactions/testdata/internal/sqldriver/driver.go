package sqldriver

type conn struct{}

func (c conn) BeginTx() {}

func (c conn) Begin() { c.BeginTx() }
