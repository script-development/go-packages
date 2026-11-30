package pgwire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"regexp"
	"strings"
	"testing"
	"time"
)

const (
	fakePID      = 4242
	fakeKey      = 0x0badcafe
	fakePassword = "pencil"
)

// fakeServer is an in-process Postgres stand-in that plays one script per test. A failed step
// panics in the server's goroutine, and serve turns that into a test error and closes every
// connection, so a client waiting on the script fails instead of hanging.
type fakeServer struct {
	t     *testing.T
	ln    net.Listener
	tls   *tls.Config
	conns []net.Conn
}

type fakeConn struct {
	nc net.Conn
	r  *bufio.Reader
}

func newFake(t *testing.T) *fakeServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	return &fakeServer{t: t, ln: ln}
}

func (f *fakeServer) config() Config {
	host, port, _ := net.SplitHostPort(f.ln.Addr().String())

	return Config{Host: host, Port: port, User: "marlowe", Password: fakePassword, Database: "orchard", SSLMode: SSLDisable}
}

func (f *fakeServer) serve(script func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				f.t.Errorf("fake server: %v", r)
			}
			for _, nc := range f.conns {
				_ = nc.Close()
			}
		}()
		script()
	}()

	return done
}

func (f *fakeServer) accept() *fakeConn {
	_ = f.ln.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	nc, err := f.ln.Accept()
	must(err)
	if f.tls != nil {
		nc = tls.Server(nc, f.tls)
	}
	_ = nc.SetDeadline(time.Now().Add(5 * time.Second))
	f.conns = append(f.conns, nc)

	return &fakeConn{nc: nc, r: bufio.NewReader(nc)}
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func (fc *fakeConn) startup() []byte {
	var n [4]byte
	_, err := io.ReadFull(fc.r, n[:])
	must(err)
	body := make([]byte, binary.BigEndian.Uint32(n[:])-4)
	_, err = io.ReadFull(fc.r, body)
	must(err)

	return body
}

func (fc *fakeConn) read() (byte, []byte) {
	var head [5]byte
	_, err := io.ReadFull(fc.r, head[:])
	must(err)
	body := make([]byte, binary.BigEndian.Uint32(head[1:])-4)
	_, err = io.ReadFull(fc.r, body)
	must(err)

	return head[0], body
}

func (fc *fakeConn) expect(typ byte) []byte {
	got, body := fc.read()
	if got != typ {
		panic(fmt.Sprintf("got a %q message, want %q", got, typ))
	}

	return body
}

func (fc *fakeConn) send(typ byte, parts ...[]byte) {
	body := bytes.Join(parts, nil)
	msg := append([]byte{typ}, u32(uint32(len(body)+4))...)
	_, err := fc.nc.Write(append(msg, body...))
	must(err)
}

func (fc *fakeConn) welcome() {
	fc.send('R', u32(authOK))
	fc.send('S', cstr("server_version"), cstr("17.0"))
	fc.send('K', u32(fakePID), u32(fakeKey))
	fc.send('Z', []byte("I"))
}

func (fc *fakeConn) eof() int {
	n, err := io.Copy(io.Discard, fc.r)
	must(err)

	return int(n)
}

func (f *fakeServer) cancelRequest() {
	fc := f.accept()
	defer fc.nc.Close()
	b := fc.startup()
	if !bytes.Equal(b, cat(u32(cancelRequestCode), u32(fakePID), u32(fakeKey))) {
		panic(fmt.Sprintf("a cancel request of %x", b))
	}
}

func u32(v uint32) []byte  { return binary.BigEndian.AppendUint32(nil, v) }
func u16(v uint16) []byte  { return binary.BigEndian.AppendUint16(nil, v) }
func cstr(s string) []byte { return append([]byte(s), 0) }
func cat(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

func rowDescription(names ...string) []byte {
	b := u16(uint16(len(names)))
	for _, n := range names {
		b = cat(b, cstr(n), u32(0), u16(0), u32(25), u16(0xffff), u32(0xffffffff), u16(0))
	}

	return b
}

func dataRow(values ...string) []byte {
	b := u16(uint16(len(values)))
	for _, v := range values {
		b = cat(b, u32(uint32(len(v))), []byte(v))
	}

	return b
}

type scramScript struct {
	mechanisms []string
	nonce      func(client string) string
	iterations int
	forge      bool
	skipFinal  bool
}

func (fc *fakeConn) scramServer(s scramScript) (string, string) {
	if s.mechanisms == nil {
		s.mechanisms = []string{scramSHA256}
	}
	if s.iterations == 0 {
		s.iterations = 4096
	}
	var list []byte
	for _, m := range s.mechanisms {
		list = cat(list, cstr(m))
	}
	fc.send('R', u32(authSASL), list, []byte{0})

	m := msgReader{b: fc.expect('p')}
	mechanism := m.cstring()
	clientFirst := string(m.next(int(m.uint32())))
	_, clientNonce, _ := strings.Cut(clientFirst, ",r=")
	nonce := clientNonce + "Juniper"
	if s.nonce != nil {
		nonce = s.nonce(clientNonce)
	}
	salt := []byte("wren-tally")
	serverFirst := fmt.Sprintf("r=%s,s=%s,i=%d", nonce, base64.StdEncoding.EncodeToString(salt), s.iterations)
	fc.send('R', u32(authSASLContinue), []byte(serverFirst))
	if s.iterations > maxSCRAMIterations || s.nonce != nil {
		return mechanism, clientFirst
	}

	clientFinal := string(fc.expect('p'))
	withoutProof, proof, _ := strings.Cut(clientFinal, ",p=")
	salted, err := pbkdf2.Key(sha256.New, fakePassword, salt, s.iterations, sha256.Size)
	must(err)
	authMessage := strings.TrimPrefix(clientFirst, "n,,") + "," + serverFirst + "," + withoutProof
	clientKey := mac(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	wantProof := mac(storedKey[:], authMessage)
	for i := range wantProof {
		wantProof[i] ^= clientKey[i]
	}
	if proof != base64.StdEncoding.EncodeToString(wantProof) {
		panic("the client's SCRAM proof is wrong")
	}

	if s.skipFinal {
		fc.send('R', u32(authOK))

		return mechanism, clientFirst
	}
	signature := mac(mac(salted, "Server Key"), authMessage)
	if s.forge {
		signature[0] ^= 1
	}
	fc.send('R', u32(authSASLFinal), []byte("v="+base64.StdEncoding.EncodeToString(signature)))

	return mechanism, clientFirst
}

func connectFake(t *testing.T, f *fakeServer, cfg Config) (*Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return Connect(ctx, cfg)
}

func TestCleartextIsRefusedWithoutTLS(t *testing.T) {
	f := newFake(t)
	sent := -1
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.send('R', u32(authCleartext))
		sent = fc.eof()
	})

	_, err := connectFake(t, f, f.config())
	<-done
	if !errors.Is(err, errCleartextRefused) {
		t.Fatalf("got %v, want the cleartext refusal", err)
	}
	if sent != 0 {
		t.Fatalf("the client sent %d bytes after the server asked for cleartext", sent)
	}
}

func TestCleartextIsSentOverTLS(t *testing.T) {
	f := newFake(t)
	f.tls = &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}}
	var password []byte
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.send('R', u32(authCleartext))
		password = fc.expect('p')
		fc.welcome()
	})

	cfg := f.config()
	cfg.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		nc, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}

		return tls.Client(nc, &tls.Config{InsecureSkipVerify: true}), nil
	}
	c, err := connectFake(t, f, cfg)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if string(password) != fakePassword+"\x00" {
		t.Fatalf("the server got %q", password)
	}
}

func selfSigned(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestMD5IsRefused(t *testing.T) {
	f := newFake(t)
	sent := -1
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.send('R', u32(5), []byte("salt"))
		sent = fc.eof()
	})

	_, err := connectFake(t, f, f.config())
	<-done
	if err == nil || !strings.Contains(err.Error(), "MD5") {
		t.Fatalf("got %v, want MD5 refused by name", err)
	}
	if sent != 0 {
		t.Fatalf("the client sent %d bytes after the server asked for MD5", sent)
	}
}

func TestSCRAMSignsIn(t *testing.T) {
	f := newFake(t)
	var startup []byte
	done := f.serve(func() {
		fc := f.accept()
		startup = fc.startup()
		fc.scramServer(scramScript{})
		fc.welcome()
	})

	c, err := connectFake(t, f, f.config())
	<-done
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	want := cat(u32(protocolVersion), cstr("user"), cstr("marlowe"), cstr("database"), cstr("orchard"), cstr("client_encoding"), cstr("UTF8"), []byte{0})
	if !bytes.Equal(startup, want) {
		t.Fatalf("startup message %q, want %q", startup, want)
	}
	if c.State() != StateIdle || c.BackendPID() != fakePID || c.ParameterStatus("server_version") != "17.0" || c.TxStatus() != 'I' {
		t.Fatalf("state %v, pid %d, server_version %q, tx %q", c.State(), c.BackendPID(), c.ParameterStatus("server_version"), c.TxStatus())
	}
}

func TestSCRAMWithoutChannelBindingWhenPlusIsOffered(t *testing.T) {
	f := newFake(t)
	var mechanism, clientFirst string
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		mechanism, clientFirst = fc.scramServer(scramScript{mechanisms: []string{"SCRAM-SHA-256-PLUS", scramSHA256}})
		fc.welcome()
	})

	c, err := connectFake(t, f, f.config())
	<-done
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if mechanism != scramSHA256 || !strings.HasPrefix(clientFirst, "n,,") {
		t.Fatalf("the client chose %q and sent %q, want SCRAM-SHA-256 with the gs2 header n,,", mechanism, clientFirst)
	}
}

func TestSCRAMRefusals(t *testing.T) {
	cases := []struct {
		name   string
		script scramScript
		want   error
	}{
		{"should refuse when only channel binding is offered", scramScript{mechanisms: []string{"SCRAM-SHA-256-PLUS"}}, errNoSCRAM},
		{"should refuse a server nonce that doesn't extend the client's", scramScript{nonce: func(string) string { return "rOprNGfwEbeRWgbNEkqO" }}, errSCRAMNonce},
		{"should refuse an iteration count past the cap", scramScript{iterations: maxSCRAMIterations + 1}, errProtocol},
		{"should refuse a forged server signature", scramScript{forge: true}, errSCRAMSignature},
		{"should refuse a server that says OK without its signature", scramScript{skipFinal: true}, errServerUnverified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			done := f.serve(func() {
				fc := f.accept()
				fc.startup()
				if tc.want == errNoSCRAM {
					fc.send('R', u32(authSASL), cstr("SCRAM-SHA-256-PLUS"), []byte{0})
				} else {
					fc.scramServer(tc.script)
				}
				fc.eof()
			})

			c, err := connectFake(t, f, f.config())
			<-done
			if !errors.Is(err, tc.want) || c != nil {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}

func TestServerErrorAtSignIn(t *testing.T) {
	f := newFake(t)
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.send('E', cstr("SFATAL"), cstr("VFATAL"), cstr("C28P01"), cstr("Mpassword authentication failed"), []byte{0})
		fc.eof()
	})

	_, err := connectFake(t, f, f.config())
	<-done
	var e *Error
	if !errors.As(err, &e) || e.Code != "28P01" || e.Severity != "FATAL" {
		t.Fatalf("got %v, want a FATAL 28P01", err)
	}
}

func signedIn(t *testing.T, script func(f *fakeServer, fc *fakeConn)) (*Conn, <-chan struct{}) {
	t.Helper()
	f := newFake(t)
	connected := make(chan struct{})
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.welcome()
		<-connected
		script(f, fc)
	})
	c, err := connectFake(t, f, f.config())
	close(connected)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	return c, done
}

func TestAnsweredCancelLeavesTheConnIdle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
		fc.expect('Q')
		cancel()
		f.cancelRequest()
		fc.send('E', cstr("SERROR"), cstr("VERROR"), cstr("C57014"), cstr("Mcanceling statement due to user request"), []byte{0})
		fc.send('Z', []byte("I"))
		fc.expect('Q')
		fc.send('I')
		fc.send('Z', []byte("I"))
	})

	c.cancelGrace = 200 * time.Millisecond

	_, err := c.SimpleQuery(ctx, "SELECT pg_sleep(10)")
	var e *Error
	if !errors.Is(err, context.Canceled) || !errors.As(err, &e) || e.Code != queryCanceled {
		t.Fatalf("got %v, want the context's error and the server's 57014", err)
	}
	if c.State() != StateIdle {
		t.Fatalf("state %v after an answered cancel, want idle", c.State())
	}
	time.Sleep(2 * c.cancelGrace)
	rows, err := c.SimpleQuery(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestCancelThatCrossesReadyForQueryBreaksTheConn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
		fc.expect('Q')
		cancel()
		f.cancelRequest()
		fc.send('T', rowDescription("one"))
		fc.send('D', dataRow("1"))
		fc.send('C', cstr("SELECT 1"))
		fc.send('Z', []byte("I"))
		fc.eof()
	})

	rows, err := c.SimpleQuery(ctx, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
	if c.State() != StateBroken {
		t.Fatalf("state %v after a cancel crossed ReadyForQuery, want broken", c.State())
	}
	if _, err := c.SimpleQuery(context.Background(), "SELECT 1"); !errors.Is(err, ErrBroken) {
		t.Fatalf("got %v from a broken conn, want ErrBroken", err)
	}
}

func TestIgnoredCancelBreaksTheConnAfterTheGrace(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
		fc.expect('Q')
		cancel()
		f.cancelRequest()
		fc.eof()
	})
	c.cancelGrace = 200 * time.Millisecond

	start := time.Now()
	_, err := c.SimpleQuery(ctx, "SELECT pg_sleep(10)")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the context's error", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("took %v to give up on a server that ignored the cancel", elapsed)
	}
	if c.State() != StateBroken {
		t.Fatalf("state %v, want broken", c.State())
	}
	<-done
}

func TestBusyConnSendsNothing(t *testing.T) {
	quiet := make(chan error, 1)
	c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
		fc.expect('Q')
		fc.send('T', rowDescription("one"))
		fc.send('D', dataRow("1"))
		_ = fc.nc.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		_, err := fc.r.ReadByte()
		quiet <- err
		_ = fc.nc.SetReadDeadline(time.Now().Add(5 * time.Second))
		fc.send('C', cstr("SELECT 1"))
		fc.send('Z', []byte("I"))
		fc.expect('X')
	})

	rows, err := c.SimpleQuery(context.Background(), "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	if !rows.Next() || string(rows.Values()[0]) != "1" {
		t.Fatalf("no first row: %v", rows.Err())
	}
	if _, err := c.SimpleQuery(context.Background(), "SELECT 2"); !errors.Is(err, ErrBusy) {
		t.Fatalf("got %v while rows are open, want ErrBusy", err)
	}
	var timeout net.Error
	if err := <-quiet; !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("the server read %v, want nothing", err)
	}
	if err := rows.Close(); err != nil || c.State() != StateIdle || rows.CommandTag() != "SELECT 1" {
		t.Fatalf("close: %v, state %v, tag %q", err, c.State(), rows.CommandTag())
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	<-done
}

func TestTraceShowsNoValues(t *testing.T) {
	f := newFake(t)
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.scramServer(scramScript{})
		fc.welcome()
		fc.expect('Q')
		fc.send('T', rowDescription("name"))
		fc.send('D', dataRow("Marlowe"))
		fc.send('C', cstr("SELECT 1"))
		fc.send('Z', []byte("I"))
		fc.expect('X')
	})

	var trace bytes.Buffer
	cfg := f.config()
	cfg.Trace = &trace
	c, err := connectFake(t, f, cfg)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.SimpleQuery(context.Background(), "SELECT 'Wren Tally'")
	if err != nil {
		t.Fatal(err)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	<-done

	line := regexp.MustCompile(`^pgwire (->|<-) (startup|[!-~]) \d+$`)
	lines := strings.Split(strings.TrimSuffix(trace.String(), "\n"), "\n")
	for _, l := range lines {
		if !line.MatchString(l) {
			t.Errorf("trace line %q", l)
		}
	}
	for _, secret := range []string{fakePassword, "Marlowe", "Wren Tally", "server_version"} {
		if strings.Contains(trace.String(), secret) {
			t.Errorf("the trace shows %q", secret)
		}
	}
	if len(lines) < 12 {
		t.Errorf("the trace has %d lines, want one per message:\n%s", len(lines), trace.String())
	}
}

func TestCallWithAnEndedContextSendsNothing(t *testing.T) {
	quiet := make(chan error, 1)
	c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
		_ = fc.nc.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		_, err := fc.r.ReadByte()
		quiet <- err
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := c.SimpleQuery(ctx, "SELECT 1"); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want the context's error", err)
	}
	var timeout net.Error
	if err := <-quiet; !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("the server read %v, want nothing", err)
	}
	if c.State() != StateIdle {
		t.Fatalf("state %v, want idle", c.State())
	}
	<-done
}

func TestFatalErrorBreaksTheConn(t *testing.T) {
	c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
		fc.expect('Q')
		fc.send('T', rowDescription("one"))
		fc.send('E', cstr("SFATAL"), cstr("VFATAL"), cstr("C57P01"), cstr("Mterminating connection due to administrator command"), []byte{0})
		_ = fc.nc.Close()
	})

	rows, err := c.SimpleQuery(context.Background(), "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	err = rows.Close()
	var e *Error
	if !errors.As(err, &e) || e.Code != "57P01" {
		t.Fatalf("got %v, want the server's FATAL", err)
	}
	if c.State() != StateBroken {
		t.Fatalf("state %v after a FATAL, want broken", c.State())
	}
	<-done
}

func TestRunTimeParametersAreBounded(t *testing.T) {
	f := newFake(t)
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.send('R', u32(authOK))
		for i := range maxParameters + 1 {
			fc.send('S', cstr(fmt.Sprintf("setting_%d", i)), cstr("on"))
		}
		fc.eof()
	})

	_, err := connectFake(t, f, f.config())
	<-done
	if !errors.Is(err, errProtocol) {
		t.Fatalf("got %v, want a protocol violation", err)
	}
}

func TestConnectIsBoundedByItsContext(t *testing.T) {
	f := newFake(t)
	done := f.serve(func() {
		fc := f.accept()
		fc.startup()
		fc.eof()
	})
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)

	start := time.Now()
	_, err := Connect(ctx, f.config())
	if !errors.Is(err, context.Canceled) || time.Since(start) > 2*time.Second {
		t.Fatalf("got %v after %v from a server that never answers", err, time.Since(start))
	}
	<-done
}

func TestAliveNoticesAPeerClose(t *testing.T) {
	t.Run("should find an idle Conn alive while the server keeps it open, and leave it usable", func(t *testing.T) {
		c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
			fc.expect('Q')
			fc.send('I')
			fc.send('Z', []byte("I"))
			fc.expect('X')
		})
		if !c.Alive() || c.State() != StateIdle {
			t.Fatalf("alive %v, state %v", c.Alive(), c.State())
		}
		rows, err := c.SimpleQuery(context.Background(), "")
		if err == nil {
			err = rows.Close()
		}
		if err != nil {
			t.Fatalf("a query after the check: %v", err)
		}
		_ = c.Close()
		<-done
	})

	t.Run("should find a Conn dead once the server has sent its FATAL and closed", func(t *testing.T) {
		closed := make(chan struct{})
		c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
			fc.send('E', cstr("SFATAL"), cstr("VFATAL"), cstr("C57P01"), cstr("Mterminating connection due to administrator command"), []byte{0})
			_ = fc.nc.Close()
			close(closed)
		})
		<-closed
		time.Sleep(50 * time.Millisecond)
		if c.Alive() || c.State() != StateBroken {
			t.Fatalf("a closed Conn read as alive, state %v", c.State())
		}
		<-done
	})

	t.Run("should find a Conn dead once the server has closed without a word", func(t *testing.T) {
		closed := make(chan struct{})
		c, done := signedIn(t, func(f *fakeServer, fc *fakeConn) {
			_ = fc.nc.Close()
			close(closed)
		})
		<-closed
		time.Sleep(50 * time.Millisecond)
		if c.Alive() {
			t.Fatal("a closed Conn read as alive")
		}
		<-done
	})

	t.Run("should not check a Conn in an exchange", func(t *testing.T) {
		c := &Conn{state: StateBusy}
		if c.Alive() {
			t.Fatal("a busy Conn read as alive")
		}
	})

	t.Run("should check a TLS Conn the same way", func(t *testing.T) {
		pki := newTestPKI(t)
		f := newFake(t)
		closeNow := make(chan struct{})
		done := f.serve(func() {
			fc := f.accept()
			must(fc.answerSSL('S', &pki.cert))
			fc.startup()
			fc.welcome()
			<-closeNow
			_ = fc.nc.Close()
		})
		cfg := fakeTLSConfig(f, SSLRequire)
		c, err := connectFake(t, f, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if !c.Alive() {
			t.Fatal("an open TLS Conn read as dead")
		}
		close(closeNow)
		<-done
		time.Sleep(50 * time.Millisecond)
		if c.Alive() {
			t.Fatal("a closed TLS Conn read as alive")
		}
	})
}
