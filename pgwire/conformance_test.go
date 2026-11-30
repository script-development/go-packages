package pgwire

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The conformance suite drives database/sql, so it asks what the pool does after a failure: whether
// a connection goes back, is discarded, or is retried. Its tests are named TestConformance….

const testGrace = 200 * time.Millisecond

func proxiedDB(t *testing.T, newRule func() rule) (*sql.DB, *proxy) {
	t.Helper()
	cfg := roleConfig(t, "pgwire_test_scram", testServer.password)
	p := startProxy(t, net.JoinHostPort(cfg.Host, cfg.Port), newRule)
	cfg.Host, cfg.Port = p.addr()
	// The proxy's rules read plaintext messages.
	cfg.SSLMode = SSLDisable
	k := NewConnector(cfg).(*connector)
	k.cancelGrace = testGrace
	db := sql.OpenDB(k)
	t.Cleanup(func() { _ = db.Close() })

	return db, p
}

func mustExec(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func answers42(t *testing.T, db *sql.DB) {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(context.Background(), "SELECT 42").Scan(&n); err != nil || n != 42 {
		t.Fatalf("the next query read %d, %v", n, err)
	}
}

func discarded(t *testing.T, db *sql.DB) {
	t.Helper()
	if s := db.Stats(); s.OpenConnections != 0 {
		t.Fatalf("stats %+v: the pool kept the connection", s)
	}
}

// within runs f and fails the test if f takes longer than limit, so a path that blocks for good fails
// instead of hanging: the proxy, stopped at cleanup, then lets f return.
func within(t *testing.T, limit time.Duration, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("still blocked after %v", limit)
	}

	return nil
}

func notBadConn(t *testing.T, err error) {
	t.Helper()
	if err == nil || errors.Is(err, driver.ErrBadConn) {
		t.Fatalf("got %v, want the failure itself: once anything was sent, ErrBadConn would have database/sql run it again", err)
	}
}

func TestConformanceSQLErrorLeavesTheConnUsable(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	pid := backendPID(t, db)

	var e *Error
	if _, err := db.ExecContext(context.Background(), "SELECT * FROM no_such_table"); !errors.As(err, &e) || e.Code != "42P01" {
		t.Fatalf("got %v, want 42P01", err)
	}
	answers42(t, db)
	if backendPID(t, db) != pid {
		t.Fatal("the pool discarded a connection an SQL error left at ReadyForQuery")
	}
}

func TestConformanceErrorInATransactionRollsItBack(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	mustExec(t, db, "CREATE TABLE aborted (n int)")
	pid := backendPID(t, db)

	for _, end := range []string{"Rollback", "Commit"} {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO aborted VALUES (1)"); err != nil {
			t.Fatal(err)
		}
		var e *Error
		if _, err := tx.ExecContext(ctx, "SELECT 1/0"); !errors.As(err, &e) || e.Code != "22012" {
			t.Fatalf("got %v, want 22012", err)
		}
		if _, err := tx.ExecContext(ctx, "SELECT 1"); !errors.As(err, &e) || e.Code != "25P02" {
			t.Fatalf("got %v after the error, want 25P02: the transaction is aborted", err)
		}
		if end == "Rollback" {
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		} else if err := tx.Commit(); err == nil || errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("Commit of an aborted transaction gave %v, want the rollback it answered with", err)
		}

		var n int64
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM aborted").Scan(&n); err != nil || n != 0 {
			t.Fatalf("after %s: %d rows, %v", end, n, err)
		}
		if backendPID(t, db) != pid {
			t.Fatalf("after %s the pool discarded the connection instead of taking it back clean", end)
		}
	}
}

func TestConformanceEarlyCloseLeavesTheConnAtReadyForQuery(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	pid := backendPID(t, db)

	rows, err := db.QueryContext(context.Background(), "SELECT generate_series(1, 100000)")
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	answers42(t, db)
	if backendPID(t, db) != pid {
		t.Fatal("the pool discarded a connection an early Close drained to ReadyForQuery")
	}
}

func TestConformanceDeadlineAndCancelLeaveTheConnReady(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	pid := backendPID(t, db)

	cancelled, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	deadline, cancelDeadline := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancelDeadline()

	for _, tc := range []struct {
		ctx  context.Context
		want error
	}{{cancelled, context.Canceled}, {deadline, context.DeadlineExceeded}} {
		start := time.Now()
		var v string
		err := db.QueryRowContext(tc.ctx, "SELECT pg_sleep(10)::text").Scan(&v)
		if !errors.Is(err, tc.want) || time.Since(start) > time.Second {
			t.Fatalf("got %v after %v, want %v within 1 s", err, time.Since(start), tc.want)
		}
		answers42(t, db)
		if backendPID(t, db) != pid {
			t.Fatalf("after %v the pool discarded a connection the server's 57014 left at ReadyForQuery", tc.want)
		}
	}
}

func TestConformanceCancelMidRowsLeavesTheConnReadyOrDiscarded(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(context.Background())
	// Each row outgrows Postgres's 8 KB output buffer, so rows arrive as they are made.
	rows, err := db.QueryContext(ctx, "SELECT n, repeat('x', 9000), pg_sleep(0.01) FROM generate_series(1, 1000) n")
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() {
		t.Fatal(rows.Err())
	}
	cancel()
	for rows.Next() {
	}
	if !errors.Is(rows.Err(), context.Canceled) {
		t.Fatalf("got %v, want the cancel", rows.Err())
	}
	_ = rows.Close()
	answers42(t, db)
}

func TestConformanceStalledServerIsBoundedByTheDeadline(t *testing.T) {
	db, _ := proxiedDB(t, func() rule {
		stalled := false

		return func(dir, typ byte, body []byte) action {
			if dir == toServer && strings.Contains(statement(typ, body), "stall-me") {
				stalled = true
			}
			if dir == toClient && stalled {
				return stall
			}

			return forward
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	err := within(t, 300*time.Millisecond+testGrace+time.Second, func() error {
		var v string

		return db.QueryRowContext(ctx, "SELECT 'stall-me'").Scan(&v)
	})
	notBadConn(t, err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the deadline", err)
	}
	discarded(t, db)
}

const (
	cutCommitOnItsWay = iota
	cutBeforeCommitComplete
	cutBeforeReadyForQuery
)

func TestConformanceCommitCutReportsOutcomeUnknown(t *testing.T) {
	direct := openDB(t)
	mustExec(t, direct, "CREATE TABLE commit_runs (run int)")

	var mode, commits atomic.Int32
	db, p := proxiedDB(t, func() rule {
		committing := false

		return func(dir, typ byte, body []byte) action {
			switch {
			case dir == toServer && statement(typ, body) == "COMMIT":
				commits.Add(1)
				committing = true
				if mode.Load() == cutCommitOnItsWay {
					return cutBefore
				}
			case dir == toClient && committing && isTag(typ, body, "COMMIT") && mode.Load() == cutBeforeCommitComplete:
				return cutBefore
			case dir == toClient && committing && typ == 'Z' && mode.Load() == cutBeforeReadyForQuery:
				return cutBefore
			}

			return forward
		}
	})
	db.SetMaxOpenConns(1)

	const runs = 100
	start := time.Now()
	for run := range runs {
		mode.Store(int32(run % 3))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO commit_runs VALUES ($1)", int64(run)); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		err = tx.Commit()
		cancel()
		if !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("run %d, cut %d: got %v, want the outcome unknown", run, run%3, err)
		}
		notBadConn(t, err)
	}
	t.Logf("%d runs in %v", runs, time.Since(start))

	rows, err := direct.QueryContext(context.Background(), "SELECT run, count(*) FROM commit_runs GROUP BY run")
	if err != nil {
		t.Fatal(err)
	}
	landed := map[int64]int64{}
	for _, r := range scanAll(t, rows) {
		landed[r[0].(int64)] = r[1].(int64)
	}
	for run := range int64(runs) {
		want := int64(1)
		if run%3 == cutCommitOnItsWay {
			want = 0
		}
		if landed[run] != want {
			t.Errorf("run %d, cut %d: the write landed %d times, want %d", run, run%3, landed[run], want)
		}
	}
	if commits.Load() != runs || p.accepted.Load() != runs {
		t.Fatalf("%d COMMITs over %d connections for %d runs: something was retried", commits.Load(), p.accepted.Load(), runs)
	}
}

func TestConformanceStalledCommitAndRollbackAreBoundedByTheTxContext(t *testing.T) {
	direct := openDB(t)
	mustExec(t, direct, "CREATE TABLE stalled_ends (n int)")

	for _, end := range []string{"COMMIT", "ROLLBACK"} {
		t.Run("should bound a stalled "+end+" by the transaction's context", func(t *testing.T) {
			db, _ := proxiedDB(t, func() rule {
				return func(dir, typ byte, body []byte) action {
					if dir == toClient && isTag(typ, body, end) {
						return stall
					}

					return forward
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO stalled_ends VALUES (1)"); err != nil {
				t.Fatal(err)
			}

			err = within(t, 500*time.Millisecond+testGrace+time.Second, func() error {
				if end == "COMMIT" {
					return tx.Commit()
				}

				return tx.Rollback()
			})
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("got %v, want the transaction's deadline", err)
			}
			if end == "COMMIT" && !errors.Is(err, ErrOutcomeUnknown) {
				t.Fatalf("got %v, want the outcome unknown", err)
			}
			discarded(t, db)
		})
	}

	var n int64
	if err := direct.QueryRowContext(context.Background(), "SELECT count(*) FROM stalled_ends").Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d rows, %v: want the stalled COMMIT's row only", n, err)
	}
}

func TestConformanceErrBadConnOnlyWhenNothingWasSent(t *testing.T) {
	if badConn(ErrBusy) != driver.ErrBadConn || badConn(ErrBroken) != driver.ErrBadConn {
		t.Fatal("ErrBusy and ErrBroken must reach database/sql as ErrBadConn")
	}

	direct := openDB(t)
	mustExec(t, direct, "CREATE TABLE sent_once (n int)")
	db, p := proxiedDB(t, func() rule {
		inserting := ""

		return func(dir, typ byte, body []byte) action {
			if q := statement(typ, body); dir == toServer && strings.HasPrefix(q, "INSERT INTO sent_once") {
				inserting = q
				if strings.HasSuffix(q, "(1)") {
					return cutBefore
				}
			}
			if dir == toClient && typ == 'Z' && strings.HasSuffix(inserting, "(2)") {
				return cutBefore
			}

			return forward
		}
	})

	for _, n := range []int{1, 2} {
		_, err := db.ExecContext(context.Background(), fmt.Sprintf("INSERT INTO sent_once VALUES (%d)", n))
		notBadConn(t, err)
	}
	if got := p.accepted.Load(); got != 2 {
		t.Fatalf("%d connections for 2 inserts: database/sql retried one", got)
	}
	var lost, ran int64
	if err := direct.QueryRowContext(context.Background(), "SELECT count(*) FILTER (WHERE n = 1), count(*) FILTER (WHERE n = 2) FROM sent_once").Scan(&lost, &ran); err != nil || lost != 0 || ran != 1 {
		t.Fatalf("the insert cut on its way landed %d times, the one cut on its answer %d times (%v)", lost, ran, err)
	}
}

func TestConformanceTruncatedOrOversizedMessageDiscardsTheConn(t *testing.T) {
	for _, tc := range []struct {
		name string
		do   action
		want error
	}{{"should discard the conn after a truncated message", truncate, io.ErrUnexpectedEOF}, {"should discard the conn after an oversized message", oversize, errProtocol}} {
		t.Run(tc.name, func(t *testing.T) {
			db, _ := proxiedDB(t, func() rule {
				bad := false

				return func(dir, typ byte, body []byte) action {
					if dir == toServer && strings.Contains(statement(typ, body), "bad-frame") {
						bad = true
					}
					if dir == toClient && bad && typ == 'D' {
						return tc.do
					}

					return forward
				}
			})
			var v string
			err := db.QueryRowContext(context.Background(), "SELECT 'bad-frame' || repeat('x', 100)").Scan(&v)
			notBadConn(t, err)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			discarded(t, db)
		})
	}
}

func TestConformanceCommitTheServerRefusesIsNotUnknown(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	mustExec(t, db, "CREATE TABLE deferred_names (spot text UNIQUE DEFERRABLE INITIALLY DEFERRED)")
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := tx.ExecContext(ctx, "INSERT INTO deferred_names VALUES ('row-7@1.00,2.00,3.00')"); err != nil {
			t.Fatal(err)
		}
	}
	err = tx.Commit()
	var e *Error
	if !errors.As(err, &e) || e.Code != UniqueViolation || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("got %v, want the server's unique violation, which says the COMMIT failed", err)
	}
}

func TestConformanceNothingSentIsABadConnEverywhere(t *testing.T) {
	ctx := context.Background()
	d := &driverConn{c: &Conn{state: StateBroken}}
	tx := &driverTx{d: d, ctx: ctx}
	for name, call := range map[string]func() error{
		"QueryContext": func() error { _, err := d.QueryContext(ctx, "SELECT 1", nil); return err },
		"ExecContext":  func() error { _, err := d.ExecContext(ctx, "SELECT 1", nil); return err },
		"BeginTx":      func() error { _, err := d.BeginTx(ctx, driver.TxOptions{}); return err },
		"Commit":       tx.Commit,
		"Rollback":     tx.Rollback,
	} {
		if err := call(); err != driver.ErrBadConn {
			t.Errorf("%s on a broken conn: got %v, want ErrBadConn", name, err)
		}
	}

	ended, cancel := context.WithCancel(ctx)
	cancel()
	late := &driverTx{d: &driverConn{c: &Conn{}}, ctx: ended}
	if err := late.Commit(); err != context.Canceled {
		t.Fatalf("a Commit refused before sending gave %v, want the context's error and not the outcome unknown", err)
	}
}

func TestConformanceDeadPooledConnsAreDiscardedBeforeUse(t *testing.T) {
	var terminated atomic.Bool
	var reused atomic.Int32
	db, p := proxiedDB(t, func() rule {
		openedBefore := !terminated.Load()

		return func(dir, typ byte, body []byte) action {
			if dir == toServer && (typ == 'P' || typ == 'Q') && openedBefore && terminated.Load() {
				reused.Add(1)
			}

			return forward
		}
	})
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(3)
	ctx := context.Background()

	var pids []string
	var held []*sql.Conn
	for range 3 {
		c, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var pid string
		if err := c.QueryRowContext(ctx, "SELECT pg_backend_pid()::text").Scan(&pid); err != nil {
			t.Fatal(err)
		}
		pids, held = append(pids, pid), append(held, c)
	}
	for _, c := range held {
		_ = c.Close()
	}
	if s := db.Stats(); s.Idle != 3 {
		t.Fatalf("stats %+v: want 3 idle connections to terminate", s)
	}

	if err := adminRun("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE pid IN (" + strings.Join(pids, ",") + ")"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var left int
		probe := openDB(t)
		if err := probe.QueryRowContext(ctx, "SELECT count(*) FROM pg_stat_activity WHERE pid IN ("+strings.Join(pids, ",")+")").Scan(&left); err != nil {
			t.Fatal(err)
		}
		if left == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d terminated backends still listed", left)
		}
	}
	terminated.Store(true)
	before := p.accepted.Load()

	for i := range 3 {
		answers42(t, db)
		if i == 0 && p.accepted.Load() == before {
			t.Fatal("the pool answered without opening a new connection, so it used a dead one")
		}
	}
	if n := reused.Load(); n != 0 {
		t.Fatalf("%d queries went out on connections the server had closed", n)
	}
}
