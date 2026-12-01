package keeper

import (
	"database/sql"

	"example.test/grove/internal/store"
)

func flagged(conn *sql.DB) {
	_ = store.Open(conn) // want `store.Open called outside the packages that may run write queries` `store.Open gets \*database/sql.DB, not a \*sql.Tx`
	_ = &store.Store{}   // want `store.Store built without store.Open, so no transaction is behind it`
	open := store.Open   // want `store.Open held as a value`
	_ = open
}

func clean(conn *sql.DB) {
	store.Legacy(conn)
	_ = store.Queries{}
}
