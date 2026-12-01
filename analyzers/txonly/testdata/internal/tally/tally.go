package tally

import (
	"database/sql"

	"example.test/orchard/internal/ledger/reads"
)

func count(tx *sql.Tx) *reads.Queries {
	return reads.New(tx)
}
