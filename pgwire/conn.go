// Package pgwire speaks Postgres's frontend/backend protocol 3.0 over one connection: the startup
// message and sign-in, simple and extended queries in text format, errors, and cancellation.
package pgwire

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"slices"
	"strings"
	"time"
)

// DefaultMaxMessage is the largest message a Conn accepts unless Config says otherwise: room for a
// row of about 31.5 MB.
const DefaultMaxMessage = 32 << 20

const (
	protocolVersion   = 3 << 16
	cancelRequestCode = 80877102
	maxParameters     = 256
	defaultGrace      = 5 * time.Second
)

type State int

const (
	StateIdle State = iota
	// StateBusy is a Conn in an exchange: a call is running, or its Rows are not yet closed.
	StateBusy
	// StateBroken is a Conn whose stream can no longer be trusted. It is closed; discard it.
	StateBroken
)

var (
	// ErrBusy is returned, with nothing sent, by a call on a Conn that is still in an exchange.
	ErrBusy = errors.New("pgwire: the connection is in the middle of an exchange")
	// ErrBroken is returned, with nothing sent, by a call on a broken Conn.
	ErrBroken = errors.New("pgwire: the connection is broken and must be discarded")

	errProtocol = errors.New("pgwire: protocol violation")
)

type Config struct {
	Host     string
	Port     string
	User     string
	Password string
	Database string
	Params   map[string]string
	// SSLRootCert is a PEM file of the roots verify-full trusts instead of the system's.
	SSLMode     string
	SSLRootCert string
	// Dial opens the connection, for a query and for a cancel request. Nil dials TCP. Under
	// SSLMode disable, a Dial that returns a *tls.Conn makes the connection TLS. A cleartext
	// password is sent only over TLS.
	Dial       func(ctx context.Context, network, address string) (net.Conn, error)
	MaxMessage int
	// Trace, when set, gets a line for each message: its direction, type and length, never its contents.
	Trace io.Writer
}

// Conn is one connection to Postgres. It is not safe for concurrent use.
type Conn struct {
	cfg         Config
	netConn     net.Conn
	r           *bufio.Reader
	w           []byte
	msgType     byte
	msgStart    int
	buf         []byte
	state       State
	tx          byte
	pid, key    uint32
	params      map[string]string
	cancelGrace time.Duration
	ex          exchange
}

func Connect(ctx context.Context, cfg Config) (*Conn, error) {
	if err := checkConfig(cfg); err != nil {
		return nil, err
	}
	if cfg.Port == "" {
		cfg.Port = "5432"
	}
	if cfg.MaxMessage <= 0 || cfg.MaxMessage > math.MaxInt32 {
		cfg.MaxMessage = DefaultMaxMessage
	}

	nc, err := open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	c := &Conn{
		cfg:         cfg,
		netConn:     nc,
		r:           bufio.NewReader(nc),
		state:       StateBusy,
		params:      map[string]string{},
		cancelGrace: defaultGrace,
	}

	stop := context.AfterFunc(ctx, func() { _ = nc.SetDeadline(time.Unix(1, 0)) })

	err = c.startup()
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err == nil {
		err = nc.SetDeadline(time.Time{})
	}
	if err != nil {
		_ = nc.Close()
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = fmt.Errorf("%w: %w", ctxErr, err)
		}

		return nil, err
	}

	c.state = StateIdle

	return c, nil
}

func checkConfig(cfg Config) error {
	if err := checkSSLMode(cfg); err != nil {
		return err
	}
	for _, s := range []string{cfg.User, cfg.Password, cfg.Database} {
		if strings.IndexByte(s, 0) >= 0 {
			return errors.New("pgwire: the user, password and database can't hold a NUL byte")
		}
	}
	if cfg.User == "" {
		return errors.New("pgwire: the config names no user")
	}
	for k, v := range cfg.Params {
		if k == "" || strings.IndexByte(k, 0) >= 0 || strings.IndexByte(v, 0) >= 0 {
			return fmt.Errorf("pgwire: startup parameter %q is empty or holds a NUL byte", k)
		}
		if k == "user" || k == "database" || k == "client_encoding" {
			return fmt.Errorf("pgwire: startup parameter %q is set by the config itself", k)
		}
	}

	return nil
}

func dial(ctx context.Context, cfg Config) (net.Conn, error) {
	address := net.JoinHostPort(cfg.Host, cfg.Port)
	d := cfg.Dial
	if d == nil {
		d = (&net.Dialer{}).DialContext
	}
	nc, err := d(ctx, "tcp", address)
	if err != nil {
		return nil, fmt.Errorf("pgwire: dial %s: %w", address, err)
	}

	return nc, nil
}

func (c *Conn) startup() error {
	c.startMessage(0)
	c.putUint32(protocolVersion)
	c.putCString("user")
	c.putCString(c.cfg.User)
	if c.cfg.Database != "" {
		c.putCString("database")
		c.putCString(c.cfg.Database)
	}
	c.putCString("client_encoding")
	c.putCString("UTF8")
	for _, k := range slices.Sorted(maps.Keys(c.cfg.Params)) {
		c.putCString(k)
		c.putCString(c.cfg.Params[k])
	}
	c.w = append(c.w, 0)
	c.endMessage()
	if err := c.flush(); err != nil {
		return err
	}

	if err := c.authenticate(); err != nil {
		return err
	}

	for {
		typ, body, err := c.receive()
		if err != nil {
			return err
		}
		switch typ {
		case 'K':
			m := msgReader{b: body}
			c.pid, c.key = m.uint32(), m.uint32()
			if m.bad || len(m.b) != 0 {
				return malformed("BackendKeyData")
			}
		case 'E':
			e, err := parseError(body)
			if err != nil {
				return err
			}

			return e
		case 'Z':
			return c.ready(body)
		case 'S', 'N':
			if err := c.background(typ, body); err != nil {
				return err
			}
		default:
			return unexpected(typ)
		}
	}
}

func (c *Conn) State() State {
	return c.state
}

// TxStatus is the transaction status of the last ReadyForQuery: 'I' idle, 'T' in a transaction,
// 'E' in a failed transaction.
func (c *Conn) TxStatus() byte {
	return c.tx
}

func (c *Conn) ParameterStatus(name string) string {
	return c.params[name]
}

func (c *Conn) BackendPID() uint32 {
	return c.pid
}

func (c *Conn) Close() error {
	if c.state == StateBroken {
		return nil
	}
	if c.ex.stop != nil {
		c.ex.stop()
		c.ex = exchange{}
	}
	c.state = StateBroken
	_ = c.netConn.SetDeadline(time.Now().Add(time.Second))
	c.w = c.w[:0]
	c.startMessage('X')
	c.endMessage()
	_ = c.flush()

	return c.netConn.Close()
}

// aliveWindow is how long Alive waits on an open socket. A deadline already past never reaches the
// socket: Go answers it with a timeout before reading, so a waiting FATAL or EOF would go unseen.
const aliveWindow = time.Millisecond

// Alive says whether an idle Conn's socket is still open. The server may have closed it since its
// last answer, as pg_terminate_backend and a restart do, sending a FATAL first; nothing else arrives
// unasked while a Conn is idle, so anything waiting to be read is taken as that goodbye. A Conn found
// dead is closed and broken.
func (c *Conn) Alive() bool {
	if c.state != StateIdle {
		return false
	}
	if c.netConn.SetReadDeadline(time.Now().Add(aliveWindow)) == nil {
		_, err := c.r.Peek(1)
		var timeout net.Error
		if errors.As(err, &timeout) && timeout.Timeout() && c.netConn.SetReadDeadline(time.Time{}) == nil {
			return true
		}
	}
	c.state = StateBroken
	_ = c.netConn.Close()

	return false
}

func (c *Conn) ready(body []byte) error {
	if len(body) != 1 || (body[0] != 'I' && body[0] != 'T' && body[0] != 'E') {
		return malformed("ReadyForQuery")
	}
	c.tx = body[0]

	return nil
}

func (c *Conn) background(typ byte, body []byte) error {
	if typ != 'S' {
		return nil
	}
	m := msgReader{b: body}
	name, value := m.cstring(), m.cstring()
	if m.bad || len(m.b) != 0 {
		return malformed("ParameterStatus")
	}
	if _, known := c.params[name]; !known && len(c.params) >= maxParameters {
		return fmt.Errorf("%w: more than %d run-time parameters", errProtocol, maxParameters)
	}
	c.params[name] = value

	return nil
}
