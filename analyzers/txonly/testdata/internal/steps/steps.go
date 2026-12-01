package steps

import (
	"database/sql"

	"example.test/orchard/internal/ledger/reads"
	"example.test/orchard/internal/ledger/writes"
)

func red(tx *sql.Tx) {
	_ = writes.New(tx) // want `writes.New called outside the packages that may run write queries`
}

func redBoth(conn *sql.DB) {
	_ = writes.New(conn) // want `writes.New called outside the packages that may run write queries` `writes.New gets \*database/sql.DB, not a \*sql.Tx`
}

func redValue(tx *sql.Tx) {
	build := writes.New // want `writes.New held as a value`
	_ = build(tx)
	apply(writes.New, tx) // want `writes.New held as a value`
	_ = (writes.New)(tx)  // want `writes.New called outside`
}

func apply(f func(writes.DBTX) *writes.Queries, tx *sql.Tx) *writes.Queries { return f(tx) }

func green(q *writes.Queries, tx *sql.Tx) {
	_ = q.WithTx(tx)
	_ = reads.New(tx)
}
