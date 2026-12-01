package probe

import (
	"context"
	"database/sql"
)

func Version(ctx context.Context, d *sql.DB) error {
	return d.QueryRowContext(ctx, "SELECT VERSION()").Err()
}
