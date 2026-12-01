package steps

import (
	"context"
	"database/sql"
)

type opener interface {
	Begin() (*sql.Tx, error)
}

type ctxOpener interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

func begin(ctx context.Context, d *sql.DB, c *sql.Conn, o opener, co ctxOpener) {
	_, _ = d.Begin()
	_, _ = d.BeginTx(ctx, nil)
	_, _ = c.BeginTx(ctx, nil)
	_, _ = o.Begin()
	_, _ = co.BeginTx(ctx, nil)
}
