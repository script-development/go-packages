package tally

import (
	"database/sql"

	"example.test/orchard/internal/ledger/reads"
)

func tallyRows(tx *sql.Tx) *reads.Queries {
	return reads.New(tx)
}
