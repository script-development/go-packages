package ledgerdb

type Tx struct{}

type DB struct{}

func (*DB) Begin() (*Tx, error) { return nil, nil }
