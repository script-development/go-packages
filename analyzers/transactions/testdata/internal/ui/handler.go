package ui

import "database/sql"

func write(db *sql.DB, conn *sql.Conn) {
	_, _ = db.BeginTx(nil, nil)   // want `BeginTx outside the packages that own transactions`
	_, _ = db.Begin()             // want `Begin outside the packages that own transactions`
	_, _ = conn.BeginTx(nil, nil) // want `BeginTx outside the packages that own transactions`
	begin := db.BeginTx           // want `BeginTx outside the packages that own transactions`
	_, _ = begin(nil, nil)
	_ = (*sql.DB).Begin // want `Begin outside the packages that own transactions`
}
