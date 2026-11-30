package pgwire

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
)

// rowDescriptionField is the least a RowDescription field takes: an empty name's NUL and 18 bytes.
const rowDescriptionField = 19

const maxBindParameters = math.MaxUint16

type Field struct {
	Name     string
	TableOID uint32
	Column   uint16
	TypeOID  uint32
	TypeSize int16
	TypeMod  int32
	Format   uint16
}

// Fields is nil for a statement that returns no rows.
type Statement struct {
	Name      string
	ParamOIDs []uint32
	Fields    []Field
}

func (c *Conn) SimpleQuery(ctx context.Context, sql string) (*Rows, error) {
	if err := checkText(sql); err != nil {
		return nil, err
	}
	if err := c.begin(ctx); err != nil {
		return nil, err
	}
	c.startMessage('Q')
	c.putCString(sql)
	c.endMessage()

	return c.openRows()
}

// A nil parameter is NULL. Every parameter and result column is in text format.
func (c *Conn) Query(ctx context.Context, sql string, params [][]byte) (*Rows, error) {
	if err := checkText(sql); err != nil {
		return nil, err
	}
	if err := checkParams(params); err != nil {
		return nil, err
	}
	if err := c.begin(ctx); err != nil {
		return nil, err
	}
	c.parse("", sql)
	c.bind("", params)
	c.describe('P', "")
	c.execute()
	c.sync()

	return c.openRows()
}

func (c *Conn) Prepare(ctx context.Context, name, sql string) (*Statement, error) {
	if err := checkText(name); err != nil {
		return nil, err
	}
	if err := checkText(sql); err != nil {
		return nil, err
	}
	if err := c.begin(ctx); err != nil {
		return nil, err
	}
	c.parse(name, sql)
	c.describe('S', name)
	c.sync()

	st := &Statement{Name: name}
	err := c.await(func(typ byte, body []byte) error {
		var err error
		switch typ {
		case '1', 'n':
		case 't':
			st.ParamOIDs, err = parseParameterDescription(body)
		case 'T':
			st.Fields, err = parseRowDescription(body)
		default:
			err = unexpected(typ)
		}

		return err
	})
	if err != nil {
		return nil, err
	}

	return st, nil
}

func (c *Conn) Execute(ctx context.Context, st *Statement, params [][]byte) (*Rows, error) {
	if err := checkParams(params); err != nil {
		return nil, err
	}
	if err := c.begin(ctx); err != nil {
		return nil, err
	}
	c.bind(st.Name, params)
	c.describe('P', "")
	c.execute()
	c.sync()

	return c.openRows()
}

func (c *Conn) CloseStatement(ctx context.Context, name string) error {
	if err := checkText(name); err != nil {
		return err
	}
	if err := c.begin(ctx); err != nil {
		return err
	}
	c.startMessage('C')
	c.w = append(c.w, 'S')
	c.putCString(name)
	c.endMessage()
	c.sync()

	return c.await(func(typ byte, _ []byte) error {
		if typ != '3' {
			return unexpected(typ)
		}

		return nil
	})
}

func checkText(s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return errors.New("pgwire: a statement or its name can't hold a NUL byte")
	}
	if len(s) > math.MaxInt32/2 {
		return errors.New("pgwire: the statement is too long for one message")
	}

	return nil
}

func checkParams(params [][]byte) error {
	if len(params) > maxBindParameters {
		return fmt.Errorf("pgwire: %d parameters, past the protocol's %d", len(params), maxBindParameters)
	}
	size := 0
	for _, p := range params {
		size += 4 + len(p)
		if size > math.MaxInt32/2 {
			return errors.New("pgwire: the parameters are too long for one message")
		}
	}

	return nil
}

func (c *Conn) parse(name, sql string) {
	c.startMessage('P')
	c.putCString(name)
	c.putCString(sql)
	c.putUint16(0)
	c.endMessage()
}

func (c *Conn) bind(statement string, params [][]byte) {
	c.startMessage('B')
	c.putCString("")
	c.putCString(statement)
	c.putUint16(0)
	c.putUint16(uint16(len(params)))
	for _, p := range params {
		if p == nil {
			c.putUint32(math.MaxUint32)

			continue
		}
		c.putUint32(uint32(len(p)))
		c.w = append(c.w, p...)
	}
	c.putUint16(0)
	c.endMessage()
}

func (c *Conn) describe(kind byte, name string) {
	c.startMessage('D')
	c.w = append(c.w, kind)
	c.putCString(name)
	c.endMessage()
}

func (c *Conn) execute() {
	c.startMessage('E')
	c.putCString("")
	c.putUint32(0)
	c.endMessage()
}

func (c *Conn) sync() {
	c.startMessage('S')
	c.endMessage()
}

func (c *Conn) await(handle func(typ byte, body []byte) error) error {
	if err := c.flush(); err != nil {
		return c.finish(err, true)
	}
	var serverErr error
	for {
		typ, body, err := c.receive()
		if err != nil {
			return c.finish(err, true)
		}
		switch typ {
		case 'Z':
			if err := c.ready(body); err != nil {
				return c.finish(err, true)
			}

			return c.finish(serverErr, false)
		case 'E':
			e, err := c.serverError(body)
			if err != nil {
				return c.finish(err, true)
			}
			if e.fatal() {
				return c.finish(e, true)
			}
			if serverErr == nil {
				serverErr = e
			}
		case 'N', 'S', 'A':
			if err := c.background(typ, body); err != nil {
				return c.finish(err, true)
			}
		default:
			if serverErr != nil {
				continue
			}
			if err := handle(typ, body); err != nil {
				return c.finish(err, true)
			}
		}
	}
}

func parseParameterDescription(body []byte) ([]uint32, error) {
	m := msgReader{b: body}
	n := int(m.uint16())
	if m.bad || len(m.b) != 4*n {
		return nil, malformed("ParameterDescription")
	}
	oids := make([]uint32, n)
	for i := range oids {
		oids[i] = m.uint32()
	}

	return oids, nil
}

func parseRowDescription(body []byte) ([]Field, error) {
	m := msgReader{b: body}
	n := int(m.uint16())
	if m.bad || n*rowDescriptionField > len(m.b) {
		return nil, malformed("RowDescription")
	}
	fields := make([]Field, n)
	for i := range fields {
		fields[i] = Field{
			Name:     m.cstring(),
			TableOID: m.uint32(),
			Column:   m.uint16(),
			TypeOID:  m.uint32(),
			TypeSize: int16(m.uint16()),
			TypeMod:  int32(m.uint32()),
			Format:   m.uint16(),
		}
	}
	if m.bad || len(m.b) != 0 {
		return nil, malformed("RowDescription")
	}

	return fields, nil
}
