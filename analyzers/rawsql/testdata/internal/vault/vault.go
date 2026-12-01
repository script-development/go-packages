package vault

import (
	"context"
	"database/sql"

	"example.test/orchard/internal/ledger/writes"
)

func Within(ctx context.Context, d *sql.DB, fn func(*writes.Queries) error) error {
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "SET @picker = 1"); err != nil {
		return err
	}
	if err := fn(writes.New(tx)); err != nil {
		return err
	}
	return tx.Commit()
}
