package steps

import (
	"context"
	"database/sql"
	"database/sql/driver"

	"example.test/orchard/internal/ledger/reads"
	"example.test/orchard/internal/ledger/writes"
	"example.test/orchard/internal/vault"
)

type runner interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

type rawish interface {
	Raw(func(driverConn any) error) error
}

type driverish interface {
	Driver() driver.Driver
}

type boxed struct{ *sql.DB }

func flagged(ctx context.Context, d *sql.DB, tx *sql.Tx, c *sql.Conn, s *sql.Stmt, q reads.DBTX, r runner, raw rawish, b boxed) {
	_, _ = d.ExecContext(ctx, "UPDATE crates SET full = 1")  // want `\(\*sql.DB\).ExecContext runs SQL outside the packages that may`
	_, _ = d.Exec("UPDATE crates SET full = 1")              // want `\(\*sql.DB\).Exec runs SQL`
	_, _ = d.QueryContext(ctx, "UPDATE crates SET full = 1") // want `\(\*sql.DB\).QueryContext runs SQL`
	_, _ = d.Query("SELECT 1")                               // want `\(\*sql.DB\).Query runs SQL`
	_ = d.QueryRow("SELECT 1")                               // want `\(\*sql.DB\).QueryRow runs SQL`
	_ = d.QueryRowContext(ctx, "SELECT 1")                   // want `\(\*sql.DB\).QueryRowContext runs SQL`
	_, _ = d.Prepare("SELECT 1")                             // want `\(\*sql.DB\).Prepare runs SQL`
	_, _ = d.PrepareContext(ctx, "SELECT 1")                 // want `\(\*sql.DB\).PrepareContext runs SQL`
	_, _ = tx.ExecContext(ctx, "UPDATE crates SET full = 1") // want `\(\*sql.Tx\).ExecContext runs SQL`
	_, _ = c.ExecContext(ctx, "UPDATE crates SET full = 1")  // want `\(\*sql.Conn\).ExecContext runs SQL`
	_ = c.Raw(func(any) error { return nil })                // want `\(\*sql.Conn\).Raw runs SQL`
	_, _ = s.ExecContext(ctx, "x")                           // want `\(\*sql.Stmt\).ExecContext runs SQL`
	_, _ = q.ExecContext(ctx, "UPDATE crates SET full = 1")  // want `reads.DBTX.ExecContext can run SQL on a \*sql.DB`
	_, _ = r.ExecContext(ctx, "UPDATE crates SET full = 1")  // want `runner.ExecContext can run SQL on a \*sql.DB`
	_ = raw.Raw(func(any) error { return nil })              // want `rawish.Raw can run SQL on a \*sql.Conn`
	_, _ = b.ExecContext(ctx, "UPDATE crates SET full = 1")  // want `\(\*sql.DB\).ExecContext runs SQL`

	f := d.ExecContext // want `\(\*sql.DB\).ExecContext runs SQL`
	_, _ = f(ctx, "UPDATE crates SET full = 1")
	g := (*sql.DB).ExecContext // want `\(\*sql.DB\).ExecContext runs SQL`
	_, _ = g(d, ctx, "UPDATE crates SET full = 1")
	h := reads.DBTX.ExecContext // want `reads.DBTX.ExecContext can run SQL`
	_, _ = h(q, ctx, "UPDATE crates SET full = 1")
}

func reachDriver(d *sql.DB, dr driverish) {
	conn, _ := d.Driver().Open("orchard") // want `\(\*sql.DB\).Driver runs SQL`
	_ = conn
	open := d.Driver // want `\(\*sql.DB\).Driver runs SQL`
	_ = open()
	_ = dr.Driver() // want `driverish.Driver can run SQL on a \*sql.DB`
}

func viaTypeParam[T runner](ctx context.Context, t T) {
	_, _ = t.ExecContext(ctx, "UPDATE crates SET full = 1") // want `ExecContext can run SQL on a \*sql.DB`
}

type fakeDriver struct{}

type lookalike interface {
	Exec(string) error
	Query(string) []string
	Begin()
	Raw(func(any)) error
	ExecContext(context.Context) (sql.Result, error)
	BeginTx(context.Context) (*sql.Tx, error)
	Driver() fakeDriver
}

func clean(ctx context.Context, d *sql.DB, n lookalike) error {
	_ = reads.New(d).Pear(ctx, 1)
	_ = n.Exec("x")
	_ = n.Query("x")
	n.Begin()
	_ = n.Raw(func(any) {})
	_, _ = n.ExecContext(ctx)
	_, _ = n.BeginTx(ctx)
	_ = n.Driver()
	_ = d.PingContext(ctx)
	_ = d.Stats()
	return vault.Within(ctx, d, func(q *writes.Queries) error { return q.PickPear(ctx, 1) })
}
