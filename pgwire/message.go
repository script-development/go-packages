package pgwire

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
)

// keepBuffer is the most a Conn holds on to between messages. A larger message gets a buffer of
// its own, so one big row doesn't stay with the connection for its whole life.
const keepBuffer = 1 << 20

func (c *Conn) receive() (byte, []byte, error) {
	var head [5]byte
	if _, err := io.ReadFull(c.r, head[:]); err != nil {
		return 0, nil, err
	}
	n := int64(binary.BigEndian.Uint32(head[1:])) - 4
	if n < 0 || n > int64(c.cfg.MaxMessage) {
		return 0, nil, fmt.Errorf("%w: a %s message of %d bytes, past the limit of %d", errProtocol, typeName(head[0]), n, c.cfg.MaxMessage)
	}

	var body []byte
	if int(n) <= cap(c.buf) {
		body = c.buf[:n]
	} else {
		body = make([]byte, n)
		if n <= keepBuffer {
			c.buf = body
		}
	}
	if _, err := io.ReadFull(c.r, body); err != nil {
		return 0, nil, err
	}
	c.trace("<-", head[0], n+4)

	return head[0], body, nil
}

// startMessage begins a message; type 0 is the startup message, which has no type byte.
func (c *Conn) startMessage(typ byte) {
	if typ != 0 {
		c.w = append(c.w, typ)
	}
	c.msgType = typ
	c.msgStart = len(c.w)
	c.w = append(c.w, 0, 0, 0, 0)
}

func (c *Conn) endMessage() {
	n := len(c.w) - c.msgStart
	binary.BigEndian.PutUint32(c.w[c.msgStart:], uint32(n))
	c.trace("->", c.msgType, int64(n))
}

func (c *Conn) flush() error {
	if len(c.w) == 0 {
		return nil
	}
	_, err := c.netConn.Write(c.w)
	if cap(c.w) > keepBuffer {
		c.w = nil
	} else {
		c.w = c.w[:0]
	}

	return err
}

func (c *Conn) putUint16(v uint16) {
	c.w = binary.BigEndian.AppendUint16(c.w, v)
}

func (c *Conn) putUint32(v uint32) {
	c.w = binary.BigEndian.AppendUint32(c.w, v)
}

func (c *Conn) putCString(s string) {
	c.w = append(c.w, s...)
	c.w = append(c.w, 0)
}

func (c *Conn) trace(dir string, typ byte, n int64) {
	if c.cfg.Trace == nil {
		return
	}
	name := typeName(typ)
	if typ == 0 {
		name = "startup"
	}
	_, _ = fmt.Fprintf(c.cfg.Trace, "pgwire %s %s %d\n", dir, name, n)
}

func typeName(typ byte) string {
	if typ > ' ' && typ <= '~' {
		return string(rune(typ))
	}

	return fmt.Sprintf("0x%02x", typ)
}

// msgReader reads a message body. A read past the end sets bad and yields zero values, so a parser
// checks bad once, at the end.
type msgReader struct {
	b   []byte
	bad bool
}

func (m *msgReader) next(n int) []byte {
	if m.bad || n < 0 || n > len(m.b) {
		m.bad = true

		return nil
	}
	v := m.b[:n:n]
	m.b = m.b[n:]

	return v
}

func (m *msgReader) byte() byte {
	if v := m.next(1); v != nil {
		return v[0]
	}

	return 0
}

func (m *msgReader) uint16() uint16 {
	if v := m.next(2); v != nil {
		return binary.BigEndian.Uint16(v)
	}

	return 0
}

func (m *msgReader) uint32() uint32 {
	if v := m.next(4); v != nil {
		return binary.BigEndian.Uint32(v)
	}

	return 0
}

func (m *msgReader) cstring() string {
	i := bytes.IndexByte(m.b, 0)
	if m.bad || i < 0 {
		m.bad = true

		return ""
	}
	s := string(m.b[:i])
	m.b = m.b[i+1:]

	return s
}

func malformed(what string) error {
	return fmt.Errorf("%w: a malformed %s message", errProtocol, what)
}

func unexpected(typ byte) error {
	return fmt.Errorf("%w: an unexpected %s message", errProtocol, typeName(typ))
}
