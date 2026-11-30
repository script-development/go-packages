package session

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"
)

// read returns a live row's payload. A row past the cut reads as absent, whatever the prune has done.
func (m *Manager) read(ctx context.Context, id string) (string, bool, error) {
	var stored string
	err := m.db.QueryRowContext(ctx, "SELECT payload FROM sessions WHERE id = $1 AND last_activity >= $2", id, m.cut()).Scan(&stored)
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
		_, err = m.db.ExecContext(r.Context(), `
UPDATE sessions SET user_id = $2, ip_address = $3, user_agent = $4, payload = $5, last_activity = $6 WHERE id = $1`,
			s.id, user, ip, userAgent(r), sealed, m.now().Unix())

		return err
	}
	_, err = m.db.ExecContext(r.Context(), `
INSERT INTO sessions (id, user_id, ip_address, user_agent, payload, last_activity) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, ip_address = EXCLUDED.ip_address,
  user_agent = EXCLUDED.user_agent, payload = EXCLUDED.payload, last_activity = EXCLUDED.last_activity`,
		s.id, user, ip, userAgent(r), sealed, m.now().Unix())

	return err
}

func (m *Manager) delete(ctx context.Context, id string) error {
	_, err := m.db.ExecContext(ctx, "DELETE FROM sessions WHERE id = $1", id)

	return err
}

func (m *Manager) Prune(ctx context.Context) (int64, error) {
	res, err := m.db.ExecContext(ctx, "DELETE FROM sessions WHERE last_activity < $1", m.cut())
	if err != nil {
		return 0, err
	}

	return res.RowsAffected()
}

func (m *Manager) Live(ctx context.Context) (int64, time.Time, error) {
	var n int64
	var oldest sql.NullInt64
	if err := m.db.QueryRowContext(ctx, "SELECT count(*), min(last_activity) FROM sessions WHERE last_activity >= $1", m.cut()).Scan(&n, &oldest); err != nil {
		return 0, time.Time{}, err
	}
	if !oldest.Valid {
		return n, time.Time{}, nil
	}

	return n, time.Unix(oldest.Int64, 0).UTC(), nil
}
