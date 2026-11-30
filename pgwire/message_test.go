package pgwire

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"runtime"
	"testing"
)

func allocated(f func()) uint64 {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	f()
	runtime.ReadMemStats(&after)

	return after.TotalAlloc - before.TotalAlloc
}

func connReading(b []byte) *Conn {
	client, server := net.Pipe()
	_ = server.Close()

	return &Conn{cfg: Config{MaxMessage: DefaultMaxMessage}, netConn: client, r: bufio.NewReader(bytes.NewReader(b))}
}

func TestFrameLengthIsCappedBeforeAllocating(t *testing.T) {
	cases := map[string][]byte{
		"past the cap":                      cat([]byte{'D'}, u32(DefaultMaxMessage+5)),
		"shorter than its own length field": cat([]byte{'D'}, u32(3)),
	}
	for name, head := range cases {
		t.Run("should refuse a frame "+name, func(t *testing.T) {
			c := connReading(head)
			var err error
			if n := allocated(func() { _, _, err = c.receive() }); n > 64<<10 {
				t.Errorf("allocated %d bytes for a refused frame", n)
			}
			if !errors.Is(err, errProtocol) {
				t.Fatalf("got %v, want a protocol violation", err)
			}
		})
	}
}

func TestFrameAtTheCapIsRead(t *testing.T) {
	c := connReading(cat([]byte{'D'}, u32(1004), make([]byte, 1000)))
	c.cfg.MaxMessage = 1000
	if _, body, err := c.receive(); err != nil || len(body) != 1000 {
		t.Fatalf("got %d bytes, %v", len(body), err)
	}
}

func TestCountsAreBoundedByTheMessageBeforeAllocating(t *testing.T) {
	t.Run("should refuse a RowDescription that claims more fields than it holds", func(t *testing.T) {
		body := cat(u16(0xffff), make([]byte, 64))
		var err error
		if n := allocated(func() { _, err = parseRowDescription(body) }); n > 64<<10 {
			t.Errorf("allocated %d bytes for %d claimed fields in %d bytes", n, 0xffff, len(body))
		}
		if !errors.Is(err, errProtocol) {
			t.Fatalf("got %v, want a protocol violation", err)
		}
	})

	t.Run("should refuse a DataRow that claims more columns than it holds", func(t *testing.T) {
		r := &Rows{fields: make([]Field, 0xffff)}
		body := cat(u16(0xffff), make([]byte, 64))
		var err error
		if n := allocated(func() { err = r.row(body) }); n > 64<<10 {
			t.Errorf("allocated %d bytes for %d claimed columns in %d bytes", n, 0xffff, len(body))
		}
		if !errors.Is(err, errProtocol) {
			t.Fatalf("got %v, want a protocol violation", err)
		}
	})

	t.Run("should refuse a column's length past the message", func(t *testing.T) {
		r := &Rows{fields: make([]Field, 1)}
		if err := r.row(cat(u16(1), u32(1<<30), []byte("Marlowe"))); !errors.Is(err, errProtocol) {
			t.Fatalf("got %v, want a protocol violation", err)
		}
	})
}

func TestBigMessagesDontStayWithTheConn(t *testing.T) {
	big := 2 * keepBuffer
	client, server := net.Pipe()
	defer client.Close()
	go func() { _, _ = io.Copy(io.Discard, server) }()
	c := &Conn{cfg: Config{MaxMessage: DefaultMaxMessage}, netConn: client, r: bufio.NewReader(bytes.NewReader(cat([]byte{'D'}, u32(uint32(big+4)), make([]byte, big))))}

	if _, body, err := c.receive(); err != nil || len(body) != big {
		t.Fatalf("got %d bytes, %v", len(body), err)
	}
	if cap(c.buf) > keepBuffer {
		t.Errorf("the Conn kept a read buffer of %d bytes", cap(c.buf))
	}

	c.startMessage('d')
	c.w = append(c.w, make([]byte, big)...)
	c.endMessage()
	if err := c.flush(); err != nil {
		t.Fatal(err)
	}
	if cap(c.w) > keepBuffer {
		t.Errorf("the Conn kept a write buffer of %d bytes", cap(c.w))
	}
}
