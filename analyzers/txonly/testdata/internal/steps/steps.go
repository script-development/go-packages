package steps

import (
	"context"
	"database/sql"

	"example.test/orchard/internal/ledger/reads"
	"example.test/orchard/internal/ledger/writes"
)

func flagged(tx *sql.Tx) {
	_ = writes.New(tx) // want `writes.New called outside the packages that may run write queries`
}

func outsideOnTheDB(conn *sql.DB) {
	_ = writes.New(conn) // want `writes.New called outside the packages that may run write queries` `writes.New gets \*database/sql.DB, not a \*sql.Tx`
}

func heldAsValue(tx *sql.Tx) {
	build := writes.New // want `writes.New held as a value`
	_ = build(tx)
	callWith(writes.New, tx) // want `writes.New held as a value`
	_ = (writes.New)(tx)     // want `writes.New called outside`
}

func callWith(f func(writes.DBTX) *writes.Queries, tx *sql.Tx) *writes.Queries { return f(tx) }

func clean(q *writes.Queries, tx *sql.Tx) {
	_ = q.WithTx(tx)
	_ = reads.New(tx)
}

func pairOnTheDB(ctx context.Context, conn *sql.DB) (context.Context, *sql.DB) { return ctx, conn }

func pairOnATx(ctx context.Context, tx *sql.Tx) (context.Context, *sql.Tx) { return ctx, tx }

func spread(ctx context.Context, conn *sql.DB, tx *sql.Tx) {
	_, _ = writes.Prepare(pairOnATx(ctx, tx))     // want `writes.Prepare called outside the packages that may run write queries`
	_, _ = writes.Prepare(pairOnTheDB(ctx, conn)) // want `writes.Prepare called outside` `writes.Prepare gets \*database/sql.DB, not a \*sql.Tx`
}
