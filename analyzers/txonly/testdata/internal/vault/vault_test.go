package vault_test

import (
	"database/sql"

	"example.test/orchard/internal/ledger/writes"
)

func seed(tx *sql.Tx, conn *sql.DB) {
	_ = writes.New(tx)
	_ = writes.New(conn) // want `writes.New gets \*database/sql.DB, not a \*sql.Tx`
}
