package vault

import (
	"context"
	"database/sql"

	"example.test/orchard/internal/ledger/reads"
	"example.test/orchard/internal/ledger/writes"
)

type txName = *sql.Tx

type boxedTx struct{ *sql.Tx }

func Within(ctx context.Context, conn *sql.DB, fn func(*writes.Queries) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	return fn(writes.New(tx))
}

func Reading(ctx context.Context, conn *sql.DB, fn func(*reads.Queries) error) error {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	return fn(reads.New(tx))
}

func clean(ctx context.Context, tx *sql.Tx, alias txName, v any, q *writes.Queries, conn *sql.DB) {
	_ = writes.New(tx)
	_ = writes.New(alias)
	if t, ok := v.(*sql.Tx); ok {
		_ = writes.New(t)
	}
	_, _ = writes.Prepare(ctx, tx)
	_ = q.WithTx(tx)
	_ = reads.New(conn)
	_ = rebuild(conn)
	_ = (writes.New)(tx)
	_ = q.WithTx
}

func heldAsValue() {
	_ = writes.New     // want `writes.New held as a value, so the handle it gets goes unchecked: call it`
	_ = writes.Prepare // want `writes.Prepare held as a value`
}

func flagged(ctx context.Context, conn *sql.DB, c *sql.Conn, tx *sql.Tx) {
	_ = writes.New(conn)             // want `writes.New gets \*database/sql.DB, not a \*sql.Tx: a write query runs only inside a transaction`
	_ = writes.New(c)                // want `writes.New gets \*database/sql.Conn, not a \*sql.Tx`
	_ = writes.New(boxedTx{tx})      // want `writes.New gets boxedTx, not a \*sql.Tx`
	_, _ = writes.Prepare(ctx, conn) // want `writes.Prepare gets \*database/sql.DB`

	var held writes.DBTX = tx
	_ = writes.New(held) // want `writes.New gets example.test/orchard/internal/ledger/writes.DBTX, not a \*sql.Tx`

	_ = &writes.Queries{}   // want `writes.Queries built without writes.New, so no transaction is behind it`
	_ = new(writes.Queries) // want `writes.Queries built without writes.New`
}

func rebuild(db writes.DBTX) *writes.Queries {
	return writes.New(db) // want `writes.New gets example.test/orchard/internal/ledger/writes.DBTX`
}

func pairOnTheDB(ctx context.Context, conn *sql.DB) (context.Context, *sql.DB) { return ctx, conn }

func pairOnATx(ctx context.Context, tx *sql.Tx) (context.Context, *sql.Tx) { return ctx, tx }

func spread(ctx context.Context, conn *sql.DB, tx *sql.Tx) {
	_, _ = writes.Prepare(pairOnATx(ctx, tx))
	_, _ = writes.Prepare(pairOnTheDB(ctx, conn)) // want `writes.Prepare gets \*database/sql.DB, not a \*sql.Tx`
}
