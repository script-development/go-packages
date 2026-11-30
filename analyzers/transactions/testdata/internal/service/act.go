package service

import "database/sql"

func write(db *sql.DB) { _, _ = db.BeginTx(nil, nil) }
