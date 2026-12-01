package steps

import (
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
