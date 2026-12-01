package ui

import (
	"context"
	"database/sql"
	"database/sql/driver"

	"example.test/orchard/internal/ledgerdb"
)

type starter interface {
	Begin() (*sql.Tx, error)
}

type ctxStarter interface {
	BeginTx(context.Context, *sql.TxOptions) (*sql.Tx, error)
}

type ledgerStarter interface {
	Begin() (*ledgerdb.Tx, error)
}

type notAHandle interface {
	Begin() error
	BeginTx(context.Context) (*sql.Tx, error)
}

func through(ctx context.Context, s starter, cs ctxStarter, d driver.ConnBeginTx, l ledgerStarter, n notAHandle) {
	_, _ = s.Begin()            // want `Begin outside the packages that own transactions`
	_, _ = cs.BeginTx(ctx, nil) // want `BeginTx outside the packages that own transactions`
	held := starter.Begin       // want `Begin outside the packages that own transactions`
	_, _ = held(s)
	_, _ = d.BeginTx(ctx, driver.TxOptions{})
	_, _ = l.Begin()
	_ = n.Begin()
	_, _ = n.BeginTx(ctx)
}

func viaTypeParam[T ctxStarter](ctx context.Context, t T) {
	_, _ = t.BeginTx(ctx, nil) // want `BeginTx outside the packages that own transactions`
}
