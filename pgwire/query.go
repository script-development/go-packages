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
	c.parse(sql)
	c.bind(params)
	c.describe()
	c.execute()
	c.sync()

	return c.openRows()
}

func checkText(s string) error {
	if strings.IndexByte(s, 0) >= 0 {
		return errors.New("pgwire: a statement can't hold a NUL byte")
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

func (c *Conn) parse(sql string) {
	c.startMessage('P')
	c.putCString("")
	c.putCString(sql)
	c.putUint16(0)
	c.endMessage()
}

func (c *Conn) bind(params [][]byte) {
	c.startMessage('B')
	c.putCString("")
	c.putCString("")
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

func (c *Conn) describe() {
	c.startMessage('D')
	c.w = append(c.w, 'P')
	c.putCString("")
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
