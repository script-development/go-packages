package pgwire

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type action int

const (
	forward action = iota
	cutBefore
	cutAfter
	stall
	truncate
	oversize
)

const (
	toServer = 'c'
	toClient = 's'
)

// rule decides what the proxy does with each whole message, in either direction. The startup
// message, an SSLRequest and a cancel request have typ 0; only what follows them is acted on. Both
// directions of a connection share one rule, and the proxy calls it under a lock.
type rule func(dir, typ byte, body []byte) action

// proxyMaxMessage bounds every read the proxy makes: these tests move nothing near it.
const proxyMaxMessage = 1 << 20

type proxy struct {
	ln       net.Listener
	target   string
	newRule  func() rule
	stop     chan struct{}
	wg       sync.WaitGroup
	mu       sync.Mutex
	closed   bool
	conns    []net.Conn
	accepted atomic.Int32
}

func startProxy(t *testing.T, target string, newRule func() rule) *proxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{ln: ln, target: target, newRule: newRule, stop: make(chan struct{})}
	p.wg.Add(1)
	go p.serve()
	t.Cleanup(p.close)

	return p
}

func (p *proxy) serve() {
	defer p.wg.Done()
	for {
		client, err := p.ln.Accept()
		if err != nil {
			return
		}
		p.accepted.Add(1)
		server, err := net.DialTimeout("tcp", p.target, 5*time.Second)
		if err != nil {
			_ = client.Close()

			continue
		}
		if !p.track(client, server) {
			return
		}
		var mu sync.Mutex
		r := p.newRule()
		locked := func(dir, typ byte, body []byte) action {
			mu.Lock()
			defer mu.Unlock()

			return r(dir, typ, body)
		}
		p.wg.Add(1)
		go p.open(client, server, locked)
	}
}

// open takes a connection's first message. After an SSLRequest it passes the server's one-byte
// answer on: after S the rest is TLS, which the proxy copies as it is, and after N the startup
// message follows.
func (p *proxy) open(client, server net.Conn, r rule) {
	defer p.wg.Done()
	fromClient := bufio.NewReader(client)
	_, msg, err := readProxied(fromClient, true)
	if err == nil {
		r(toServer, 0, msg[4:])
		_, err = server.Write(msg)
	}
	startup := false
	if err == nil && binary.BigEndian.Uint32(msg[4:]) == sslRequestCode {
		var answer [1]byte
		if _, err = io.ReadFull(server, answer[:]); err == nil {
			_, err = client.Write(answer[:])
		}
		if err == nil && answer[0] == 'S' {
			p.wg.Add(2)
			go p.copy(server, fromClient, client)
			go p.copy(client, server, server)

			return
		}
		startup = true
	}
	if err != nil {
		_ = client.Close()
		_ = server.Close()

		return
	}
	p.wg.Add(2)
	go p.pump(fromClient, client, server, toServer, r, startup)
	go p.pump(bufio.NewReader(server), server, client, toClient, r, false)
}

func (p *proxy) copy(to net.Conn, from io.Reader, fromConn net.Conn) {
	defer p.wg.Done()
	_, _ = io.Copy(to, from)
	_ = to.Close()
	_ = fromConn.Close()
}

func (p *proxy) track(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		for _, c := range conns {
			_ = c.Close()
		}

		return false
	}
	p.conns = append(p.conns, conns...)

	return true
}

// pump moves one direction. When it stops for any reason but a stall, it closes both ends, so the
// other direction stops too.
func (p *proxy) pump(br *bufio.Reader, from, to net.Conn, dir byte, r rule, startup bool) {
	defer p.wg.Done()
	for {
		typ, msg, err := readProxied(br, startup)
		if err != nil {
			break
		}
		head := 5
		if startup {
			head = 4
		}
		startup = false

		a := r(dir, typ, msg[head:])
		if a == stall {
			<-p.stop

			break
		}
		switch a {
		case forward, cutAfter:
			_, err = to.Write(msg)
		case truncate:
			_, err = to.Write(msg[:head+(len(msg)-head)/2])
		case oversize:
			_, err = to.Write(binary.BigEndian.AppendUint32([]byte{typ}, 0x7ffffff0))
		}
		if err != nil || a != forward {
			break
		}
	}
	_ = from.Close()
	_ = to.Close()
}

func readProxied(r *bufio.Reader, startup bool) (byte, []byte, error) {
	head := 5
	if startup {
		head = 4
	}
	msg := make([]byte, head, 64)
	if _, err := io.ReadFull(r, msg); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(msg[head-4:])
	if n < 4 || n > proxyMaxMessage {
		return 0, nil, errors.New("proxy: a message length out of bounds")
	}
	msg = append(msg, make([]byte, n-4)...)
	if _, err := io.ReadFull(r, msg[head:]); err != nil {
		return 0, nil, err
	}
	if startup {
		return 0, msg, nil
	}

	return msg[0], msg, nil
}

func (p *proxy) close() {
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.stop)
		_ = p.ln.Close()
		for _, c := range p.conns {
			_ = c.Close()
		}
	}
	p.mu.Unlock()
	p.wg.Wait()
}

func (p *proxy) addr() (string, string) {
	host, port, _ := net.SplitHostPort(p.ln.Addr().String())

	return host, port
}

func statement(typ byte, body []byte) string {
	m := msgReader{b: body}
	switch typ {
	case 'P':
		m.cstring()
	case 'Q':
	default:
		return ""
	}

	return m.cstring()
}

func isTag(typ byte, body []byte, tag string) bool {
	return typ == 'C' && bytes.Equal(body, append([]byte(tag), 0))
}
