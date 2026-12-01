package reads

import "context"

func (q *Queries) Bump(ctx context.Context) {
	_, _ = q.db.ExecContext(ctx, "UPDATE pears SET picked_at = NOW()") // want `reads.DBTX.ExecContext can run SQL on a \*sql.DB outside the packages that may`
}
