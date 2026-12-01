package reads

import (
	"context"
	"database/sql"
)

type DBTX interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func New(db DBTX) *Queries {
	return &Queries{db: db}
}

type Queries struct {
	db DBTX
}
