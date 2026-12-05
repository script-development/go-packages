package pgwire

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// roundTripTypes are a column of each type the driver decodes, each with a value that tests its edge.
type roundTripType struct {
	sqlType string
	value   any
	want    any
}

var roundTripTypes = []roundTripType{
	{"bigint", int64(math.MaxInt64), int64(math.MaxInt64)},
	{"integer", int64(math.MinInt32), int64(math.MinInt32)},
	{"smallint", int64(math.MaxInt16), int64(math.MaxInt16)},
	{"boolean", false, false},
	{"character varying(255)", "Marlowe ✓", "Marlowe ✓"},
	{"character varying(45)", "2001:db8::1", "2001:db8::1"},
	{"text", "a line\nand 'another'", "a line\nand 'another'"},
	{"double precision", 12.345678901234567, 12.345678901235},
	{"json", []byte(`{"trees":[{"kind":"pear","x":1.5}]}`), []byte(`{"trees":[{"kind":"pear","x":1.5}]}`)},
	{"timestamp(0) without time zone", time.Date(2026, 11, 28, 21, 45, 5, 999_000_000, time.UTC), time.Date(2026, 11, 28, 21, 45, 5, 0, time.UTC)},
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db := sql.OpenDB(NewConnector(roleConfig(t, "pgwire_test_scram", testServer.password)))
	t.Cleanup(func() { _ = db.Close() })

	return db
}

func scanAll(t *testing.T, rows *sql.Rows) [][]any {
	t.Helper()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var got [][]any
	for rows.Next() {
		row := make([]any, len(columns))
		ptrs := make([]any, len(columns))
		for i := range row {
			ptrs[i] = &row[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		got = append(got, row)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}

	return got
}

func TestDriverIsRegistered(t *testing.T) {
	if !slices.Contains(sql.Drivers(), DriverName) {
		t.Fatalf("%s is not among %v", DriverName, sql.Drivers())
	}
	cfg := roleConfig(t, "pgwire_test_scram", testServer.password)
	db, err := sql.Open(DriverName, "postgres://pgwire_test_scram:"+testServer.password+"@"+net.JoinHostPort(cfg.Host, cfg.Port)+"/"+cfg.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.PingContext(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestTypesRoundTrip(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	var columns, placeholders []string
	values := make([]any, len(roundTripTypes))
	nulls := make([]any, len(roundTripTypes))
	for i, st := range roundTripTypes {
		columns = append(columns, fmt.Sprintf("c%d %s", i, st.sqlType))
		placeholders = append(placeholders, fmt.Sprintf("$%d", i+1))
		values[i] = st.value
	}
	if _, err := db.ExecContext(ctx, "CREATE TABLE round_trip (n int, "+strings.Join(columns, ", ")+")"); err != nil {
		t.Fatal(err)
	}
	insert := "INSERT INTO round_trip VALUES (%d, " + strings.Join(placeholders, ", ") + ")"
	if _, err := db.ExecContext(ctx, fmt.Sprintf(insert, 1), values...); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, fmt.Sprintf(insert, 2), nulls...); err != nil {
		t.Fatal(err)
	}

	rows, err := db.QueryContext(ctx, "SELECT * FROM round_trip ORDER BY n")
	if err != nil {
		t.Fatal(err)
	}
	got := scanAll(t, rows)
	if len(got) != 2 {
		t.Fatalf("%d rows", len(got))
	}
	for i, st := range roundTripTypes {
		if !reflect.DeepEqual(got[0][i+1], st.want) {
			t.Errorf("%s: wrote %#v, read %#v, want %#v", st.sqlType, st.value, got[0][i+1], st.want)
		}
		if got[1][i+1] != nil {
			t.Errorf("%s: wrote NULL, read %#v", st.sqlType, got[1][i+1])
		}
	}

	var f float64
	if err := db.QueryRowContext(ctx, "SELECT '0.30000000000000004'::float8").Scan(&f); err != nil || f != 0.30000000000000004 {
		t.Fatalf("read %v (%v), want all 17 digits", f, err)
	}
}

// laravelFloats are what Laravel sent and Postgres stored for each value, measured through
// Laravel's own connection.
var laravelFloats = []struct {
	value  float64
	php    string
	stored string
}{
	{0.30000000000000004, "0.3", "0.3"},
	{12.345678901234567, "12.345678901235", "12.345678901235"},
	{123456789012345.67, "1.2345678901235E+14", "123456789012350"},
	{1e25, "1.0E+25", "1e+25"},
	{0.1, "0.1", "0.1"},
	{2.5, "2.5", "2.5"},
}

func TestFloatsAreStoredAsLaravelStoresThem(t *testing.T) {
	db := openDB(t)
	for _, f := range laravelFloats {
		var stored string
		var same bool
		if err := db.QueryRowContext(context.Background(), "SELECT $1::float8::text, $1::float8 = $2::float8", f.value, f.php).Scan(&stored, &same); err != nil {
			t.Fatal(err)
		}
		if stored != f.stored || !same {
			t.Errorf("%v: Postgres stored %s, the same as PHP's %s: %v; Laravel stored %s", f.value, stored, f.php, same, f.stored)
		}
	}
}

func TestTimestampsAreWholeUTCSeconds(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TABLE stamps (n int, at timestamp(0) without time zone)"); err != nil {
		t.Fatal(err)
	}
	cet := time.FixedZone("CET", 3600)
	if _, err := db.ExecContext(ctx, "INSERT INTO stamps VALUES (1, $1)", time.Date(2026, 11, 28, 22, 45, 5, 999_000_000, cet)); err != nil {
		t.Fatal(err)
	}

	var at time.Time
	if err := db.QueryRowContext(ctx, "SELECT at FROM stamps WHERE n = 1").Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 28, 21, 45, 5, 0, time.UTC); !at.Equal(want) || at.Location() != time.UTC {
		t.Fatalf("wrote 22:45:05.999 CET, read %v, want %v", at, want)
	}

	if err := db.QueryRowContext(ctx, "SELECT '2026-11-28 21:45:05.999'::timestamp(3)").Scan(&at); err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 28, 21, 45, 5, 0, time.UTC); !at.Equal(want) {
		t.Fatalf("read %v from a timestamp(3), want it truncated to %v", at, want)
	}
}

var timestampsBeyondTime = []string{
	"infinity",
	"-infinity",
	"10000-01-01 00:00:00",
	"294276-12-31 23:59:59",
	"10400-02-29 12:00:00.25",
	"12000-02-29 00:00:00",
	"0001-01-01 00:00:00 BC",
	"0001-01-01 00:00:00.5 BC",
	"0001-02-29 00:00:00 BC",
	"0005-02-29 00:00:00 BC",
	"0401-02-29 00:00:00 BC",
	"4714-11-24 00:00:00 BC",
}

func TestTimestampsATimeCantHoldComeAsText(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	ordinary := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, odd := range timestampsBeyondTime {
		t.Run(odd, func(t *testing.T) {
			query := fmt.Sprintf("SELECT 'x' AS a, '%s'::timestamp AS b, '2026-01-02 03:04:05'::timestamp AS c", odd)

			rows, err := db.QueryContext(ctx, query)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for rows.Next() {
				n++
			}
			if err := rows.Err(); err != nil || n != 1 {
				t.Fatalf("read %d rows unscanned, %v", n, err)
			}

			var a string
			var discard any
			var c time.Time
			if err := db.QueryRowContext(ctx, query).Scan(&a, &discard, &c); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(discard, []byte(odd)) || !c.Equal(ordinary) {
				t.Fatalf("read %#v and %v, want the text and %v", discard, c, ordinary)
			}

			var text string
			if err := db.QueryRowContext(ctx, query).Scan(&a, &text, &c); err != nil || text != odd {
				t.Fatalf("read %q, %v", text, err)
			}

			sentinel := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
			b := sentinel
			if err := db.QueryRowContext(ctx, query).Scan(&a, &b, &c); err == nil || !b.Equal(sentinel) {
				t.Fatalf("scanned into a time.Time: %v, %v", b, err)
			}
		})
	}

	for _, edge := range []struct {
		text string
		want time.Time
	}{
		{"0001-01-01 00:00:00", time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"9999-12-31 23:59:59", time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)},
		{"9999-12-31 23:59:59.999999", time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC)},
	} {
		var at time.Time
		if err := db.QueryRowContext(ctx, "SELECT '"+edge.text+"'::timestamp").Scan(&at); err != nil || !at.Equal(edge.want) || at.Location() != time.UTC {
			t.Errorf("%s: read %v, %v", edge.text, at, err)
		}
	}
}

func TestDecodeRefusesOtherTimestampText(t *testing.T) {
	for _, odd := range timestampsBeyondTime {
		if v, err := decode(oidTimestamp, []byte(odd)); err != nil || !reflect.DeepEqual(v, []byte(odd)) {
			t.Errorf("%s: decoded %#v, %v", odd, v, err)
		}
	}
	for _, garbage := range []string{
		"",
		"2026-13-45 00:00:00",
		"infinityx",
		"Infinity",
		"+infinity",
		"10000",
		"10000-01-01",
		"10000-13-01 00:00:00",
		"10001-02-29 00:00:00",
		"10100-02-29 00:00:00",
		"294277-01-01 00:00:00",
		"999999-01-01 00:00:00",
		"1000000-01-01 00:00:00",
		"123456789012345678901234567890-01-01 00:00:00",
		"1a000-01-01 00:00:00",
		"999-01-01 00:00:00",
		"1 BC",
		"0001-01-01 BC",
		"0001-01-01 00:00:00 bc",
		"0001-01-01 00:00:00BC",
		"10000-01-01 00:00:00 BC",
		"0001-02-30 00:00:00 BC",
		"0002-02-29 00:00:00 BC",
		"0101-02-29 00:00:00 BC",
		"0000-01-01 00:00:00 BC",
		"4715-01-01 00:00:00 BC",
		"4714-11-23 23:59:59 BC",
		"04714-12-31 00:00:00 BC",
		"1-01-01 00:00:00 BC",
		"09999-01-01 00:00:00",
		"+10000-01-01 00:00:00",
		"+001-01-01 00:00:00 BC",
	} {
		if v, err := decode(oidTimestamp, []byte(garbage)); err == nil {
			t.Errorf("%q: decoded %#v", garbage, v)
		}
	}
}

func TestBeyondTimeAgreesWithPostgres(t *testing.T) {
	db := openDB(t)
	days := []string{"02-28", "02-29", "02-30", "04-31", "12-31"}
	var candidates []string
	for y := 1; y <= 4714; y++ {
		for _, d := range days {
			candidates = append(candidates, fmt.Sprintf("%04d-%s 00:00:00 BC", y, d))
		}
	}
	years := []int{10800, 12000, 99999, 100000, 294276, 294277}
	for y := 10000; y <= 10400; y++ {
		years = append(years, y)
	}
	for _, y := range years {
		for _, d := range days {
			candidates = append(candidates, fmt.Sprintf("%d-%s 00:00:00", y, d))
		}
	}
	candidates = append(candidates, "0000-12-31 00:00:00 BC", "4715-12-31 00:00:00 BC", "04714-12-31 00:00:00 BC", "100-12-31 00:00:00 BC")

	rows, err := db.QueryContext(context.Background(),
		"SELECT c, CASE WHEN pg_input_is_valid(c, 'timestamp') THEN c::timestamp::text END FROM unnest(string_to_array($1, ',')) c",
		strings.Join(candidates, ","))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	reprinted := map[string]string{
		"04714-12-31 00:00:00 BC": "4714-12-31 00:00:00 BC",
		"100-12-31 00:00:00 BC":   "0100-12-31 00:00:00 BC",
	}
	n, valid := 0, 0
	for rows.Next() {
		var c string
		var printed sql.NullString
		if err := rows.Scan(&c, &printed); err != nil {
			t.Fatal(err)
		}
		n++
		switch {
		case printed.Valid:
			valid++
			want := c
			if r, ok := reprinted[c]; ok {
				want = r
			}
			if printed.String != want {
				t.Errorf("Postgres takes %q and prints %q, want %q", c, printed.String, want)
			}
			if !beyondTime(printed.String) {
				t.Errorf("Postgres takes %q and prints %q, which beyondTime refuses", c, printed.String)
			}
		case beyondTime(c):
			t.Errorf("Postgres refuses %q, which beyondTime takes", c)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if n != len(candidates) {
		t.Fatalf("Postgres answered %d of %d candidates", n, len(candidates))
	}
	t.Logf("%d candidates, %d valid in Postgres", n, valid)
}

func TestPoolHoldsUnder50ConcurrentQueries(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(10)
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, 50)
	for i := range 50 {
		wg.Go(func() {
			var n int64
			if err := db.QueryRowContext(ctx, "SELECT $1::bigint FROM pg_sleep(0.02)", int64(i)).Scan(&n); err != nil {
				errs <- err
			} else if n != int64(i) {
				errs <- fmt.Errorf("query %d read %d", i, n)
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if s := db.Stats(); s.OpenConnections > 10 || s.WaitCount == 0 {
		t.Fatalf("stats %+v: want at most 10 connections, with queries waiting for them", s)
	}
}

func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return errors.Join(err, tx.Rollback())
	}

	return tx.Commit()
}

func backendPID(t *testing.T, db *sql.DB) int64 {
	t.Helper()
	var pid int64
	if err := db.QueryRowContext(context.Background(), "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}

	return pid
}

func TestTransactions(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TABLE visits (guest_name varchar(255) UNIQUE)"); err != nil {
		t.Fatal(err)
	}
	count := func() (n int64) {
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM visits").Scan(&n); err != nil {
			t.Fatal(err)
		}

		return n
	}
	pid := backendPID(t, db)

	errAbandoned := errors.New("the work was abandoned")
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO visits VALUES ($1)", "Marlowe"); err != nil {
			return err
		}

		return errAbandoned
	})
	if !errors.Is(err, errAbandoned) || count() != 0 {
		t.Fatalf("got %v and %d rows, want the function's error and the insert rolled back", err, count())
	}
	if backendPID(t, db) != pid {
		t.Fatal("the rollback left the connection unfit for the pool")
	}

	if err := inTx(ctx, db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO visits VALUES ($1)", "Marlowe")

		return err
	}); err != nil || count() != 1 {
		t.Fatalf("got %v and %d rows, want the insert committed", err, count())
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO visits VALUES ($1)", "Wren Tally"); err != nil {
		t.Fatal(err)
	}
	var e *Error
	if _, err := tx.ExecContext(ctx, "INSERT INTO visits VALUES ($1)", "Marlowe"); !errors.As(err, &e) || e.Code != UniqueViolation {
		t.Fatalf("got %v, want a unique violation", err)
	}
	if err := tx.Commit(); err == nil || count() != 1 {
		t.Fatalf("committing a failed transaction gave %v and %d rows, want an error and the rollback", err, count())
	}
}

func TestBeginTxRefusesWhatItDoesntImplement(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	for _, opts := range []*sql.TxOptions{{Isolation: sql.LevelSerializable}, {ReadOnly: true}} {
		if tx, err := db.BeginTx(ctx, opts); err == nil {
			_ = tx.Rollback()
			t.Errorf("BeginTx(%+v) began a transaction", opts)
		}
	}
}

func TestOnlyTheDeclaredArgumentsAreSent(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	var s string
	if err := db.QueryRowContext(ctx, "SELECT $1::text || $2::text", 7, int32(-1)).Scan(&s); err != nil || s != "7-1" {
		t.Fatalf("Go ints: %q, %v", s, err)
	}
	for _, arg := range []any{struct{}{}, []int{1}, sql.Named("name", "Marlowe"), math.NaN(), math.Inf(1), time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)} {
		if err := db.QueryRowContext(ctx, "SELECT $1::text", arg).Scan(&s); err == nil {
			t.Errorf("%#v was sent as %q", arg, s)
		}
	}
}

func TestEncodeRefusesWhatItDoesntDeclare(t *testing.T) {
	if _, err := encode(int32(7)); err == nil {
		t.Fatal("an int32 was sent: only database/sql's converted values are")
	}
}

func TestConformanceTerminatedBackendIsDiscarded(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	var e *Error
	if _, err := db.ExecContext(context.Background(), "SELECT pg_terminate_backend(pg_backend_pid())"); !errors.As(err, &e) || e.Code != "57P01" {
		t.Fatalf("got %v, want the server's FATAL 57P01", err)
	}
	if s := db.Stats(); s.OpenConnections != 0 {
		t.Fatalf("stats %+v: the pool kept a broken connection", s)
	}
	backendPID(t, db)
}

func TestOtherTypesComeAsText(t *testing.T) {
	db := openDB(t)
	var v any
	if err := db.QueryRowContext(context.Background(), "SELECT 1.50::numeric").Scan(&v); err != nil || !reflect.DeepEqual(v, []byte("1.50")) {
		t.Fatalf("got %#v, %v", v, err)
	}
}

func TestExecReportsRowsAffected(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	if _, err := db.ExecContext(ctx, "CREATE TEMP TABLE pears (n int)"); err != nil {
		t.Fatal(err)
	}
	res, err := db.ExecContext(ctx, "INSERT INTO pears SELECT generate_series(1, 3)")
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 3 {
		t.Fatalf("rows affected %d, %v", n, err)
	}
	if _, err := res.LastInsertId(); err == nil {
		t.Fatal("LastInsertId gave no error")
	}
}

func TestConformanceConnLeftInATransactionIsDiscarded(t *testing.T) {
	db := openDB(t)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	before := backendPID(t, db)
	if _, err := db.ExecContext(ctx, "BEGIN"); err != nil {
		t.Fatal(err)
	}
	after := backendPID(t, db)
	if after == before {
		t.Fatal("the pool handed out a connection still in a transaction")
	}
	if backendPID(t, db) != after {
		t.Fatal("the pool discarded a connection at rest")
	}
}

func TestParseURL(t *testing.T) {
	cfg, err := ParseURL("postgres://orchard:s3cret-pear@db.example.test:6543/orchard")
	if err != nil {
		t.Fatal(err)
	}
	if want := (Config{Host: "db.example.test", Port: "6543", User: "orchard", Password: "s3cret-pear", Database: "orchard"}); !reflect.DeepEqual(cfg, want) {
		t.Fatalf("got %+v", cfg)
	}
	for _, raw := range []string{"postgres://orchard:s3cret-pear@[::1/orchard", "postgres://orchard:s3cret-pear@db/orchard?application_name=s3cret-pear", "mysql://orchard:s3cret-pear@db/orchard"} {
		_, err := ParseURL(raw)
		if err == nil || strings.Contains(err.Error(), "s3cret-pear") {
			t.Errorf("ParseURL(%q) gave %v", raw, err)
		}
	}
}
