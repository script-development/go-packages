package steps

import (
	"context"
	"database/sql"
)

func plant(ctx context.Context, d *sql.DB) {
	_, _ = d.ExecContext(ctx, "INSERT INTO crates (id) VALUES (1)")
}
