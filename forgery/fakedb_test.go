package forgery_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

// The statements session runs, as its store writes them. A statement not among them fails the
// test that ran it, so a change to session's SQL shows here rather than passing unread.
var (
	selectPayload = normalize("SELECT payload FROM sessions WHERE id = $1 AND last_activity >= $2")
	updateRow     = normalize(`
UPDATE sessions SET user_id = $2, ip_address = $3, user_agent = $4, payload = $5, last_activity = $6 WHERE id = $1`)
	insertRow = normalize(`
INSERT INTO sessions (id, user_id, ip_address, user_agent, payload, last_activity) VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (id) DO UPDATE SET user_id = EXCLUDED.user_id, ip_address = EXCLUDED.ip_address,
  user_agent = EXCLUDED.user_agent, payload = EXCLUDED.payload, last_activity = EXCLUDED.last_activity`)
	deleteRow = normalize("DELETE FROM sessions WHERE id = $1")
)

func normalize(query string) string {
	return strings.Join(strings.Fields(query), " ")
}

type fakeDB struct {
	mu       sync.Mutex
	payloads map[string]string
	unknown  []string
}

func newFakeDB(t *testing.T) *sql.DB {
	t.Helper()
	f := &fakeDB{payloads: map[string]string{}}
	db := sql.OpenDB(f)
	t.Cleanup(func() {
		_ = db.Close()
		f.mu.Lock()
		defer f.mu.Unlock()
		if len(f.unknown) > 0 {
			t.Errorf("session ran statements the fake doesn't know: %q", f.unknown)
		}
	})

	return db
}

func (f *fakeDB) Connect(context.Context) (driver.Conn, error) { return fakeConn{f}, nil }
func (f *fakeDB) Driver() driver.Driver                        { return f }
func (f *fakeDB) Open(string) (driver.Conn, error)             { return fakeConn{f}, nil }

type fakeConn struct{ f *fakeDB }

func (c fakeConn) Prepare(query string) (driver.Stmt, error) { return nil, c.f.refuse(query) }
func (fakeConn) Close() error                                { return nil }
func (c fakeConn) Begin() (driver.Tx, error)                 { return nil, c.f.refuse("BEGIN") }

func (f *fakeDB) refuse(query string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unknown = append(f.unknown, query)

	return fmt.Errorf("fake: unknown statement %q", query)
}

func (c fakeConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	f := c.f
	switch normalize(query) {
	case updateRow, insertRow:
		f.mu.Lock()
		defer f.mu.Unlock()
		f.payloads[args[0].Value.(string)] = args[4].Value.(string)
	case deleteRow:
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.payloads, args[0].Value.(string))
	default:
		return nil, f.refuse(query)
	}

	return driver.RowsAffected(1), nil
}

func (c fakeConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	f := c.f
	if normalize(query) != selectPayload {
		return nil, f.refuse(query)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	payload, ok := f.payloads[args[0].Value.(string)]
	if !ok {
		return &fakeRows{}, nil
	}

	return &fakeRows{payload: &payload}, nil
}

type fakeRows struct{ payload *string }

func (*fakeRows) Columns() []string { return []string{"payload"} }
func (*fakeRows) Close() error      { return nil }

func (r *fakeRows) Next(dest []driver.Value) error {
	if r.payload == nil {
		return io.EOF
	}
	dest[0], r.payload = *r.payload, nil

	return nil
}
