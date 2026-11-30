package pgwire

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The tests below run against the Postgres that PGWIRE_TEST_URL names, as a role that may
// create roles. That server must load testdata/pg_hba.conf, so that a host connection signs in by
// SCRAM-SHA-256, and pgwire_test_cleartext by cleartext password.
const testURLVariable = "PGWIRE_TEST_URL"

var testServer struct {
	admin    Config
	password string
}

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	raw := os.Getenv(testURLVariable)
	if raw == "" {
		if os.Getenv("CI") != "" {
			fmt.Fprintln(os.Stderr, "pgwire:", testURLVariable, "is unset, and CI runs every database test")

			return 1
		}

		return m.Run()
	}
	admin, err := ParseURL(raw)
	if err != nil {
		fmt.Fprintln(os.Stderr, "pgwire:", testURLVariable, "is not a postgres:// URL:", err)

		return 2
	}
	testServer.admin = admin
	testServer.password = hex.EncodeToString(randomBytes(16))

	// The role's DateStyle is not ISO, so a timestamp reads right only because the connector asks for ISO.
	if err := adminRun(
		"SET password_encryption = 'scram-sha-256'",
		"DROP SCHEMA IF EXISTS pgwire_test CASCADE",
		"DROP ROLE IF EXISTS pgwire_test_scram",
		"DROP ROLE IF EXISTS pgwire_test_cleartext",
		"CREATE ROLE pgwire_test_scram LOGIN PASSWORD '"+testServer.password+"'",
		"CREATE ROLE pgwire_test_cleartext LOGIN PASSWORD '"+testServer.password+"'",
		"CREATE SCHEMA pgwire_test AUTHORIZATION pgwire_test_scram",
		"ALTER ROLE pgwire_test_scram SET search_path = pgwire_test",
		"ALTER ROLE pgwire_test_scram SET DateStyle = 'German, DMY'",
	); err != nil {
		fmt.Fprintln(os.Stderr, "pgwire: can't set up the test roles:", err)

		return 1
	}
	code := m.Run()
	if err := adminRun("DROP SCHEMA pgwire_test CASCADE", "DROP ROLE pgwire_test_scram", "DROP ROLE pgwire_test_cleartext"); err != nil {
		fmt.Fprintln(os.Stderr, "pgwire: can't drop the test roles:", err)
		code = 1
	}

	return code
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)

	return b
}

func adminRun(statements ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := Connect(ctx, testServer.admin)
	if err != nil {
		return err
	}
	defer c.Close()
	for _, s := range statements {
		rows, err := c.SimpleQuery(ctx, s)
		if err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
	}

	return nil
}

func roleConfig(t *testing.T, role, password string) Config {
	t.Helper()
	if testServer.admin.User == "" {
		t.Skip(testURLVariable + " is unset")
	}
	cfg := testServer.admin
	cfg.User, cfg.Password = role, password

	return cfg
}

func connectRole(t *testing.T) *Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := Connect(ctx, roleConfig(t, "pgwire_test_scram", testServer.password))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func rowsOf(t *testing.T, c *Conn, sql string, params ...[]byte) [][]string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var rows *Rows
	var err error
	if params == nil {
		rows, err = c.SimpleQuery(ctx, sql)
	} else {
		rows, err = c.Query(ctx, sql, params)
	}
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	var got [][]string
	for rows.Next() {
		var row []string
		for _, v := range rows.Values() {
			if v == nil {
				row = append(row, "NULL")
			} else {
				row = append(row, string(v))
			}
		}
		got = append(got, row)
	}
	if err := rows.Close(); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}

	return got
}

// closed reads a query's rows to the end: an error can come with the first result or after it.
func closed(rows *Rows, err error) error {
	if err != nil {
		return err
	}

	return rows.Close()
}

func TestSignsInBySCRAM(t *testing.T) {
	c := connectRole(t)
	if got := rowsOf(t, c, "SELECT system_user"); len(got) != 1 || got[0][0] != "scram-sha-256:pgwire_test_scram" {
		t.Fatalf("system_user is %v: the server let the role in without SCRAM-SHA-256, so the sign-in is untested", got)
	}
}

func TestWrongPasswordIsRefused(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := Connect(ctx, roleConfig(t, "pgwire_test_scram", "not-"+testServer.password))
	var e *Error
	if !errors.As(err, &e) || e.Code != "28P01" {
		t.Fatalf("got %v, want SQLSTATE 28P01", err)
	}
}

func TestCleartextRoleIsRefusedWithoutTLS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := roleConfig(t, "pgwire_test_cleartext", testServer.password)
	cfg.SSLMode = SSLDisable
	_, err := Connect(ctx, cfg)
	if !errors.Is(err, errCleartextRefused) {
		t.Fatalf("got %v, want the cleartext refusal", err)
	}
}

func TestSimpleQuery(t *testing.T) {
	c := connectRole(t)
	ctx := context.Background()
	rows, err := c.SimpleQuery(ctx, "SELECT 1 AS one, NULL::text AS nothing, 'Marlowe' AS name; CREATE TEMP TABLE pears (n int); SELECT 2")
	if err != nil {
		t.Fatal(err)
	}
	if f := rows.Fields(); len(f) != 3 || f[0].Name != "one" || f[2].Name != "name" {
		t.Fatalf("fields %+v", f)
	}
	if !rows.Next() || string(rows.Values()[0]) != "1" || rows.Values()[1] != nil || string(rows.Values()[2]) != "Marlowe" {
		t.Fatalf("first row %q, %v", rows.Values(), rows.Err())
	}
	if rows.Next() || rows.CommandTag() != "SELECT 1" {
		t.Fatalf("a second row, or tag %q", rows.CommandTag())
	}
	if !rows.NextResult() || rows.Fields() != nil || rows.CommandTag() != "CREATE TABLE" {
		t.Fatalf("second result: fields %v, tag %q, %v", rows.Fields(), rows.CommandTag(), rows.Err())
	}
	if !rows.NextResult() || !rows.Next() || string(rows.Values()[0]) != "2" {
		t.Fatalf("third result: %v", rows.Err())
	}
	if rows.NextResult() {
		t.Fatal("a fourth result")
	}
	if err := rows.Close(); err != nil || c.State() != StateIdle {
		t.Fatalf("close: %v, state %v", err, c.State())
	}
}

func TestExtendedQuery(t *testing.T) {
	c := connectRole(t)
	ctx := context.Background()
	if got := rowsOf(t, c, "SELECT $1::int + $2::int, $3::text IS NULL", []byte("2"), []byte("3"), nil); fmt.Sprint(got) != "[[5 t]]" {
		t.Fatalf("got %v", got)
	}

	st, err := c.Prepare(ctx, "tree", "SELECT $1::text || ' tree'")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.ParamOIDs) != 1 || st.ParamOIDs[0] != 25 || len(st.Fields) != 1 {
		t.Fatalf("statement %+v", st)
	}
	for _, name := range []string{"Pear", "Quince"} {
		rows, err := c.Execute(ctx, st, [][]byte{[]byte(name)})
		if err != nil {
			t.Fatal(err)
		}
		if !rows.Next() || string(rows.Values()[0]) != name+" tree" {
			t.Fatalf("got %q, %v", rows.Values(), rows.Err())
		}
		if err := rows.Close(); err != nil || rows.CommandTag() != "SELECT 1" {
			t.Fatalf("close: %v, tag %q", err, rows.CommandTag())
		}
	}
	if err := c.CloseStatement(ctx, "tree"); err != nil {
		t.Fatal(err)
	}
	var e *Error
	if err := closed(c.Execute(ctx, st, [][]byte{[]byte("Quince")})); !errors.As(err, &e) || e.Code != "26000" {
		t.Fatalf("got %v from a closed statement, want 26000", err)
	}
	if c.State() != StateIdle {
		t.Fatalf("state %v after a server error, want idle", c.State())
	}
}

func TestUniqueViolationCanBeToldApart(t *testing.T) {
	c := connectRole(t)
	rowsOf(t, c, "CREATE TEMP TABLE tree_names (spot text UNIQUE, name text)")
	insert := "INSERT INTO tree_names VALUES ($1, $2)"
	rowsOf(t, c, insert, []byte("row-7@1.00,2.00,3.00"), []byte("Juniper's"))

	err := closed(c.Query(context.Background(), insert, [][]byte{[]byte("row-7@1.00,2.00,3.00"), []byte("Wren Tally's")}))
	var e *Error
	if !errors.As(err, &e) || e.Code != UniqueViolation || e.Constraint == "" || !strings.Contains(e.Detail, "already exists") {
		t.Fatalf("got %#v, want a unique violation with its constraint and detail", err)
	}
	if c.State() != StateIdle || c.TxStatus() != 'I' {
		t.Fatalf("state %v, tx %q after a unique violation", c.State(), c.TxStatus())
	}
	if got := rowsOf(t, c, "SELECT count(*) FROM tree_names"); got[0][0] != "1" {
		t.Fatalf("count %v", got)
	}
}

func TestCancelStopsARunningQuery(t *testing.T) {
	c := connectRole(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	start := time.Now()
	err := closed(c.SimpleQuery(ctx, "SELECT pg_sleep(10)"))
	elapsed := time.Since(start)
	var e *Error
	if !errors.Is(err, context.Canceled) || !errors.As(err, &e) || e.Code != queryCanceled {
		t.Fatalf("got %v, want the context's error and 57014", err)
	}
	if elapsed > time.Second {
		t.Fatalf("the cancel took %v", elapsed)
	}
	if c.State() != StateIdle {
		t.Fatalf("state %v after the cancel, want idle", c.State())
	}
	if got := rowsOf(t, c, "SELECT 1"); got[0][0] != "1" {
		t.Fatalf("got %v after the cancel", got)
	}
}

func TestDeadlineStopsARunningQuery(t *testing.T) {
	c := connectRole(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := closed(c.Query(ctx, "SELECT pg_sleep($1)", [][]byte{[]byte("10")}))
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got %v, want the deadline", err)
	}
	if elapsed > time.Second {
		t.Fatalf("the deadline took %v", elapsed)
	}
	if c.State() != StateIdle {
		t.Fatalf("state %v after the deadline, want idle", c.State())
	}
	if got := rowsOf(t, c, "SELECT 1"); got[0][0] != "1" {
		t.Fatalf("got %v after the deadline", got)
	}
}
