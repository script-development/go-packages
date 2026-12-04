package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/script-development/go-packages/sqldialect"
)

type statements struct {
	read, update, insert, delete, prune, live string
}

func statementsIn(d sqldialect.Dialect) statements {
	p := d.Placeholder

	return statements{
		read:   fmt.Sprintf("SELECT payload FROM sessions WHERE id = %s AND last_activity >= %s", p(1), p(2)),
		update: fmt.Sprintf("UPDATE sessions SET user_id = %s, ip_address = %s, user_agent = %s, payload = %s, last_activity = %s WHERE id = %s", p(1), p(2), p(3), p(4), p(5), p(6)),
		insert: fmt.Sprintf("INSERT INTO sessions (id, user_id, ip_address, user_agent, payload, last_activity) VALUES (%s, %s, %s, %s, %s, %s)", p(1), p(2), p(3), p(4), p(5), p(6)),
		delete: fmt.Sprintf("DELETE FROM sessions WHERE id = %s", p(1)),
		prune:  fmt.Sprintf("DELETE FROM sessions WHERE last_activity < %s", p(1)),
		live:   fmt.Sprintf("SELECT count(*), min(last_activity) FROM sessions WHERE last_activity >= %s", p(1)),
	}
}

// read returns a live row's payload. A row past the cut reads as absent, whatever the prune has done.
func (m *Manager) read(ctx context.Context, id string) (string, bool, error) {
	var stored string
	err := m.db.QueryRowContext(ctx, m.sql.read, id, m.cut()).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}

	return stored, true, nil
}

func (m *Manager) save(r *http.Request, s *Session) error {
	sealed, err := m.sealer.seal(s.id, s.data)
	if err != nil {
		return err
	}
	var user any
	if s.data.UserID != nil {
		user = *s.data.UserID
	}
	var ip any
	if addr := m.clientIP(r); addr != "" && len(addr) <= 45 {
		ip = addr
	}
	if s.loaded {
		// This UPDATE's RowsAffected says nothing about whether the row is gone: MySQL counts the
		// rows an UPDATE changed, not the rows it matched, unless the DSN sets clientFoundRows=true.
		_, err = m.db.ExecContext(r.Context(), m.sql.update, user, ip, userAgent(r), sealed, m.now().Unix(), s.id)

		return err
	}
	_, err = m.db.ExecContext(r.Context(), m.sql.insert, s.id, user, ip, userAgent(r), sealed, m.now().Unix())

	return err
}

func (m *Manager) delete(ctx context.Context, id string) error {
	_, err := m.db.ExecContext(ctx, m.sql.delete, id)

	return err
}

func (m *Manager) Prune(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx, m.sql.prune, m.cut())
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

func (m *Manager) Live(ctx context.Context) (int64, time.Time, error) {
	var n int64
	var oldest sql.NullInt64
	if err := m.db.QueryRowContext(ctx, m.sql.live, m.cut()).Scan(&n, &oldest); err != nil {
		return 0, time.Time{}, err
	}
	if !oldest.Valid {
		return n, time.Time{}, nil
	}

	return n, time.Unix(oldest.Int64, 0).UTC(), nil
}
