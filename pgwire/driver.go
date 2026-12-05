package pgwire

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const DriverName = "pgwire"

func init() {
	sql.Register(DriverName, Driver{})
}

const (
	oidBool      = 16
	oidInt8      = 20
	oidInt2      = 21
	oidInt4      = 23
	oidText      = 25
	oidFloat8    = 701
	oidVarchar   = 1043
	oidTimestamp = 1114
)

// timestampLayout is how a timestamp travels both ways: Postgres's ISO DateStyle, which the
// connector asks for, with no fraction, so formatting a time with it truncates to whole seconds as
// Laravel's Y-m-d H:i:s does. Sent with its fraction, a time Postgres rounds up lands a second later.
const timestampLayout = "2006-01-02 15:04:05"

var errNamedArgument = errors.New("pgwire: named arguments are not supported; use $1, $2, …")

// ErrOutcomeUnknown is returned by a Commit that was sent but whose answer never fully arrived: the
// transaction may or may not have committed. It is never retried, so a write can't land twice.
var ErrOutcomeUnknown = errors.New("pgwire: the COMMIT was sent but its answer never fully arrived, so whether it committed is unknown")

// A data source name is a postgres:// URL, as ParseURL reads it.
type Driver struct{}

func (Driver) Open(dsn string) (driver.Conn, error) {
	k, err := Driver{}.OpenConnector(dsn)
	if err != nil {
		return nil, err
	}

	return k.Connect(context.Background())
}

func (Driver) OpenConnector(dsn string) (driver.Connector, error) {
	cfg, err := ParseURL(dsn)
	if err != nil {
		return nil, err
	}

	return NewConnector(cfg), nil
}

// ParseURL reads postgres://user:password@host:port/database?sslmode=…&sslrootcert=…. It refuses
// any other parameter, so a setting is never silently ignored, and its errors never quote the URL,
// which holds the password.
func ParseURL(raw string) (Config, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return Config{}, errors.New("pgwire: the database URL doesn't parse")
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return Config{}, errors.New("pgwire: the database URL's scheme is not postgres")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || u.Fragment != "" || u.Opaque != "" {
		return Config{}, errors.New("pgwire: the database URL has parts this driver doesn't read")
	}
	for k, v := range query {
		if (k != "sslmode" && k != "sslrootcert") || len(v) != 1 {
			return Config{}, errors.New("pgwire: the database URL has a parameter this driver doesn't read, or one twice")
		}
	}
	password, _ := u.User.Password()
	cfg := Config{
		Host:        u.Hostname(),
		Port:        u.Port(),
		User:        u.User.Username(),
		Password:    password,
		Database:    strings.TrimPrefix(u.Path, "/"),
		SSLMode:     query.Get("sslmode"),
		SSLRootCert: query.Get("sslrootcert"),
	}
	if err := checkSSLMode(cfg); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// NewConnector opens connections for sql.OpenDB. It asks every connection for the ISO DateStyle,
// whatever cfg.Params says, because timestamps are read in that form.
func NewConnector(cfg Config) driver.Connector {
	params := maps.Clone(cfg.Params)
	if params == nil {
		params = map[string]string{}
	}
	params["DateStyle"] = "ISO"
	cfg.Params = params

	return &connector{cfg: cfg}
}

type connector struct {
	cfg         Config
	cancelGrace time.Duration
}

func (k *connector) Connect(ctx context.Context) (driver.Conn, error) {
	c, err := Connect(ctx, k.cfg)
	if err != nil {
		return nil, err
	}
	if k.cancelGrace > 0 {
		c.cancelGrace = k.cancelGrace
	}

	return &driverConn{c: c}, nil
}

func (k *connector) Driver() driver.Driver {
	return Driver{}
}

type driverConn struct {
	c *Conn
}

var (
	_ driver.DriverContext     = Driver{}
	_ driver.Connector         = (*connector)(nil)
	_ driver.ConnBeginTx       = (*driverConn)(nil)
	_ driver.QueryerContext    = (*driverConn)(nil)
	_ driver.ExecerContext     = (*driverConn)(nil)
	_ driver.Validator         = (*driverConn)(nil)
	_ driver.SessionResetter   = (*driverConn)(nil)
	_ driver.NamedValueChecker = (*driverConn)(nil)
	_ driver.StmtQueryContext  = (*driverStmt)(nil)
	_ driver.StmtExecContext   = (*driverStmt)(nil)
	_ driver.Rows              = (*driverRows)(nil)
	_ driver.Tx                = (*driverTx)(nil)
)

// badConn turns only the two errors a call returns before it sends anything into driver.ErrBadConn,
// on which database/sql retries on another connection. Any other error may come after the
// statement ran, and a retry would run it twice. They are compared by identity: pgwire never wraps them.
func badConn(err error) error {
	if err == ErrBusy || err == ErrBroken {
		return driver.ErrBadConn
	}

	return err
}

// unsent says whether err is one a Conn returns before it writes anything: ErrBusy, ErrBroken, or
// the context's own error when it had ended before the call. pgwire returns all three unwrapped.
func unsent(err error) bool {
	return err == ErrBusy || err == ErrBroken || err == context.Canceled || err == context.DeadlineExceeded
}

func (d *driverConn) Prepare(query string) (driver.Stmt, error) {
	return &driverStmt{d: d, query: query}, nil
}

func (d *driverConn) Close() error {
	return d.c.Close()
}

func (d *driverConn) Begin() (driver.Tx, error) {
	return d.BeginTx(context.Background(), driver.TxOptions{})
}

func (d *driverConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if sql.IsolationLevel(opts.Isolation) != sql.LevelDefault {
		return nil, fmt.Errorf("pgwire: isolation level %s is not supported", sql.IsolationLevel(opts.Isolation))
	}
	if opts.ReadOnly {
		return nil, errors.New("pgwire: read-only transactions are not supported")
	}
	if _, err := d.exec(ctx, "BEGIN", nil); err != nil {
		return nil, badConn(err)
	}

	return &driverTx{d: d, ctx: ctx}, nil
}

func (d *driverConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	params, err := encodeArguments(args)
	if err != nil {
		return nil, err
	}
	rows, err := d.c.Query(ctx, query, params)
	if err != nil {
		return nil, badConn(err)
	}

	return &driverRows{rows: rows}, nil
}

func (d *driverConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	tag, err := d.exec(ctx, query, args)
	if err != nil {
		return nil, badConn(err)
	}

	return driver.RowsAffected(rowsAffected(tag)), nil
}

func (d *driverConn) exec(ctx context.Context, query string, args []driver.NamedValue) (string, error) {
	params, err := encodeArguments(args)
	if err != nil {
		return "", err
	}
	rows, err := d.c.Query(ctx, query, params)
	if err != nil {
		return "", err
	}
	if err := rows.Close(); err != nil {
		return "", err
	}

	return rows.CommandTag(), nil
}

// IsValid and ResetSession let the pool keep only a Conn at ReadyForQuery outside a transaction:
// one left in a transaction, by a BEGIN sent without database/sql's Tx, is discarded too.
func (d *driverConn) IsValid() bool {
	return d.c.State() == StateIdle && d.c.TxStatus() == 'I'
}

// ResetSession runs before database/sql hands out a pooled Conn again. A Conn the server closed
// while it sat in the pool is discarded here, before a query is sent, so database/sql takes another.
func (d *driverConn) ResetSession(context.Context) error {
	if !d.IsValid() || !d.c.Alive() {
		return driver.ErrBadConn
	}

	return nil
}

// CheckNamedValue refuses a named argument and leaves the rest to database/sql's default converter.
// That turns Go's integer, float, bool and string kinds and a driver.Valuer into int64, float64,
// bool, []byte, string, time.Time or nil, the values encode sends, and refuses everything else.
func (d *driverConn) CheckNamedValue(nv *driver.NamedValue) error {
	if nv.Name != "" {
		return errNamedArgument
	}

	return driver.ErrSkip
}

func encodeArguments(args []driver.NamedValue) ([][]byte, error) {
	params := make([][]byte, len(args))
	for i, a := range args {
		var err error
		if params[i], err = encode(a.Value); err != nil {
			return nil, fmt.Errorf("pgwire: argument $%d: %w", a.Ordinal, err)
		}
	}

	return params, nil
}

func encode(v driver.Value) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case int64:
		return strconv.AppendInt(nil, v, 10), nil
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, errors.New("NaN and infinities are not sent")
		}

		// 14 significant digits, as PHP's precision setting turns a float into the text Laravel sends:
		// it stores 0.30000000000000004 as 0.3, as Laravel does.
		return strconv.AppendFloat(nil, v, 'g', 14, 64), nil
	case bool:
		if v {
			return []byte("t"), nil
		}

		return []byte("f"), nil
	case []byte:
		return v, nil
	case string:
		return []byte(v), nil
	case time.Time:
		u := v.UTC()
		if u.Year() < 1 || u.Year() > 9999 {
			return nil, errors.New("a time outside the years 1 to 9999 is not sent")
		}

		return u.AppendFormat(nil, timestampLayout), nil
	}

	return nil, fmt.Errorf("a %T is not sent", v)
}

// json, and every type not named below, come as their text, unparsed.
func decode(oid uint32, v []byte) (driver.Value, error) {
	if v == nil {
		return nil, nil
	}
	switch oid {
	case oidInt2, oidInt4, oidInt8:
		return strconv.ParseInt(string(v), 10, 64)
	case oidFloat8:
		return strconv.ParseFloat(string(v), 64)
	case oidBool:
		switch string(v) {
		case "t":
			return true, nil
		case "f":
			return false, nil
		}

		return nil, fmt.Errorf("pgwire: a boolean of %q", v)
	case oidText, oidVarchar:
		return string(v), nil
	case oidTimestamp:
		t, err := time.ParseInLocation(timestampLayout, string(v), time.UTC)
		if err != nil {
			if beyondTime(string(v)) {
				return bytes.Clone(v), nil
			}

			return nil, fmt.Errorf("pgwire: a timestamp this driver can't read: %w", err)
		}

		return t.Truncate(time.Second), nil
	}

	return bytes.Clone(v), nil
}

// beyondTime reports whether s is infinity, -infinity, a year past 9999 or a BC date, which Postgres
// writes and timestampLayout can't read. decode returns its text, so the row reads and only a time.Time Scan fails.
func beyondTime(s string) bool {
	if s == "infinity" || s == "-infinity" {
		return true
	}
	date, bc := strings.CutSuffix(s, " BC")
	year, rest, ok := strings.Cut(date, "-")
	// Six digits can't overflow an int.
	if !ok || len(year) > 6 || strings.Trim(year, "0123456789") != "" {
		return false
	}
	// Postgres's years run from 4714-11-24 BC to 294276. N BC is the astronomical year 1-N, and the
	// stand-in year shares its leap rule, so February 29 parses only in a leap year.
	n, _ := strconv.Atoi(year)
	switch {
	case bc && len(year) == 4 && n >= 1 && (n < 4714 || n == 4714 && rest >= "11-24"):
		n = 1 - n
	case !bc && n > 9999 && n <= 294276:
	default:
		return false
	}
	standIn := "2001-"
	if n%4 == 0 && (n%100 != 0 || n%400 == 0) {
		standIn = "2000-"
	}
	_, err := time.Parse(timestampLayout, standIn+rest)

	return err == nil
}

func rowsAffected(tag string) int64 {
	fields := strings.Fields(tag)
	if len(fields) < 2 {
		return 0
	}
	n, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if err != nil {
		return 0
	}

	return n
}

type driverStmt struct {
	d     *driverConn
	query string
}

func (s *driverStmt) Close() error {
	return nil
}

func (s *driverStmt) NumInput() int {
	return -1
}

func (s *driverStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.ExecContext(context.Background(), named(args))
}

func (s *driverStmt) Query(args []driver.Value) (driver.Rows, error) {
	return s.QueryContext(context.Background(), named(args))
}

func (s *driverStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	return s.d.ExecContext(ctx, s.query, args)
}

func (s *driverStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	return s.d.QueryContext(ctx, s.query, args)
}

func named(args []driver.Value) []driver.NamedValue {
	nv := make([]driver.NamedValue, len(args))
	for i, v := range args {
		nv[i] = driver.NamedValue{Ordinal: i + 1, Value: v}
	}

	return nv
}

type driverRows struct {
	rows    *Rows
	columns []string
}

func (r *driverRows) Columns() []string {
	if r.columns == nil {
		r.columns = make([]string, len(r.rows.Fields()))
		for i, f := range r.rows.Fields() {
			r.columns[i] = f.Name
		}
	}

	return r.columns
}

func (r *driverRows) Close() error {
	return r.rows.Close()
}

func (r *driverRows) Next(dest []driver.Value) error {
	if !r.rows.Next() {
		if err := r.rows.Err(); err != nil {
			return err
		}

		return io.EOF
	}
	fields := r.rows.Fields()
	for i, v := range r.rows.Values() {
		value, err := decode(fields[i].TypeOID, v)
		if err != nil {
			return err
		}
		dest[i] = value
	}

	return nil
}

// driverTx keeps the context its transaction began with: driver.Tx's Commit and Rollback take
// none, and under one that never ends, a stalled server would hold them for good.
type driverTx struct {
	d   *driverConn
	ctx context.Context
}

// Commit's error is ErrOutcomeUnknown unless nothing was sent or the server answered: a server
// error means it rolled back.
func (t *driverTx) Commit() error {
	tag, err := t.d.exec(t.ctx, "COMMIT", nil)
	var e *Error
	switch {
	case err == nil && tag == "ROLLBACK":
		return errors.New("pgwire: the transaction had failed, so COMMIT rolled it back")
	case err == nil:
		return nil
	case unsent(err):
		return badConn(err)
	case errors.As(err, &e) && !e.fatal():
		return err
	}

	return fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
}

func (t *driverTx) Rollback() error {
	_, err := t.d.exec(t.ctx, "ROLLBACK", nil)

	return badConn(err)
}
