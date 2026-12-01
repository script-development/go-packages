package store

import (
	"context"
	"database/sql"
)

type Handle interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Open(h Handle) *Store {
	return &Store{h: h}
}

type Store struct {
	h Handle
}

type DBTX interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func Legacy(db DBTX) {}

type Queries struct{}
