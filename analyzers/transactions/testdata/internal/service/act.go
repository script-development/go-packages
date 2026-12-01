package service

import "database/sql"

func write(db *sql.DB) { _, _ = db.BeginTx(nil, nil) }

type starter interface {
	Begin() (*sql.Tx, error)
}

func through(s starter) { _, _ = s.Begin() }
