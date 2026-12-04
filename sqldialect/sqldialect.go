// Package sqldialect names the database a package's SQL runs on, and writes what differs between
// them.
package sqldialect

import "strconv"

// Dialect is a database's SQL. The empty Dialect is unset: a package that takes one says what that
// means.
type Dialect string

const (
	Postgres Dialect = "postgres"
	MySQL    Dialect = "mysql"
)

// Placeholder is the marker for a statement's n-th argument, counted from 1. MySQL's markers are
// positional, so a statement written for both numbers its markers in the order they appear, uses
// each once, and passes its arguments in that order.
func (d Dialect) Placeholder(n int) string {
	switch d {
	case Postgres:
		return "$" + strconv.Itoa(n)
	case MySQL:
		return "?"
	}
	panic("sqldialect: unknown dialect " + strconv.Quote(string(d)))
}
