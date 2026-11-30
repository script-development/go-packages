package ui

import "database/sql"

func open(db *sql.DB) { _, _ = db.BeginTx(nil, nil) }
