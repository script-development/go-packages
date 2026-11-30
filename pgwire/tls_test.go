package pgwire

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testTLSRootVariable names the root certificate of a test server started with TLS, as
// testdata/tlscert's comment says. Without it, TestTLSAgainstPostgres skips.
const testTLSRootVariable = "PGWIRE_TEST_TLS_ROOT"

type testPKI struct {
	certPEM, keyPEM []byte
	rootFile        string
	cert            tls.Certificate
}

// newTestPKI makes a root and a server certificate it signs, valid for 127.0.0.1 only, so a
// connection by any other name fails verify-full.
func newTestPKI(t *testing.T) testPKI {
	t.Helper()
	now := time.Now()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rootTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pgwire test root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		t.Fatal(err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "pgwire test server"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:    x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, root, &key.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}

	pki := testPKI{
		certPEM:  pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		keyPEM:   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}),
		rootFile: filepath.Join(t.TempDir(), "root.crt"),
	}
	if err := os.WriteFile(pki.rootFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	if pki.cert, err = tls.X509KeyPair(pki.certPEM, pki.keyPEM); err != nil {
		t.Fatal(err)
	}

	return pki
}

func (fc *fakeConn) answerSSL(answer byte, cert *tls.Certificate) error {
	if body := fc.startup(); !bytes.Equal(body, u32(sslRequestCode)) {
		panic(fmt.Sprintf("a first message of %x, want an SSLRequest", body))
	}
	_, err := fc.nc.Write([]byte{answer})
	must(err)
	if cert == nil {
		return nil
	}
	tc := tls.Server(fc.nc, &tls.Config{Certificates: []tls.Certificate{*cert}})
	if err := tc.Handshake(); err != nil {
		return err
	}
	fc.nc, fc.r = tc, bufio.NewReader(tc)

	return nil
}

func (f *fakeServer) anotherConnection(within time.Duration) bool {
	_ = f.ln.(*net.TCPListener).SetDeadline(time.Now().Add(within))
	nc, err := f.ln.Accept()
	if err == nil {
		_ = nc.Close()
	}

	return err == nil
}

func fakeTLSConfig(f *fakeServer, mode string) Config {
	cfg := f.config()
	cfg.SSLMode = mode

	return cfg
}

func TestTLSPreferTakesPlaintextWhenTheServerDeclines(t *testing.T) {
	f := newFake(t)
	done := f.serve(func() {
		fc := f.accept()
		must(fc.answerSSL('N', nil))
		if body := fc.startup(); !bytes.HasPrefix(body, u32(protocolVersion)) {
			panic("no startup message after N")
		}
		fc.welcome()
	})

	c, err := connectFake(t, f, fakeTLSConfig(f, ""))
	<-done
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, ok := c.netConn.(*tls.Conn); ok {
		t.Fatal("the connection is TLS though the server declined it")
	}
}

func TestTLSPreferRetriesWithoutTLSAfterAFailedHandshake(t *testing.T) {
	f := newFake(t)
	done := f.serve(func() {
		first := f.accept()
		must(first.answerSSL('S', nil))
		_ = first.nc.Close()
		second := f.accept()
		if body := second.startup(); !bytes.HasPrefix(body, u32(protocolVersion)) {
			panic(fmt.Sprintf("the retry opened with %x, want a plaintext startup message", body))
		}
		second.welcome()
	})

	c, err := connectFake(t, f, fakeTLSConfig(f, SSLPrefer))
	<-done
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
}

func TestTLSRequireAndVerifyFullNeverFallBack(t *testing.T) {
	for _, mode := range []string{SSLRequire, SSLVerifyFull} {
		for _, tc := range []struct {
			name   string
			answer byte
			want   error
		}{{"the server declines", 'N', errTLSDeclined}, {"the handshake fails", 'S', errHandshake}} {
			t.Run("should never fall back under "+mode+" when "+tc.name, func(t *testing.T) {
				f := newFake(t)
				retried := false
				done := f.serve(func() {
					fc := f.accept()
					must(fc.answerSSL(tc.answer, nil))
					_ = fc.nc.Close()
					retried = f.anotherConnection(300 * time.Millisecond)
				})

				_, err := connectFake(t, f, fakeTLSConfig(f, mode))
				<-done
				if !errors.Is(err, tc.want) || retried {
					t.Fatalf("got %v, retried %v: want %v and no second connection", err, retried, tc.want)
				}
			})
		}
	}
}

func TestTLSAnSSLAnswerOtherThanSOrNIsRefused(t *testing.T) {
	f := newFake(t)
	retried := false
	done := f.serve(func() {
		fc := f.accept()
		must(fc.answerSSL('E', nil))
		_ = fc.nc.Close()
		retried = f.anotherConnection(300 * time.Millisecond)
	})

	_, err := connectFake(t, f, fakeTLSConfig(f, SSLPrefer))
	<-done
	if !errors.Is(err, errProtocol) || retried {
		t.Fatalf("got %v, retried %v: want a protocol violation and no second connection", err, retried)
	}
}

func TestTLSModesAgainstAFakeServer(t *testing.T) {
	pki := newTestPKI(t)
	cases := []struct {
		name    string
		mode    string
		root    string
		host    string
		connect bool
	}{
		{"should encrypt without verifying under require", SSLRequire, "", "127.0.0.1", true},
		{"should refuse a root it doesn't trust under verify-full", SSLVerifyFull, "", "127.0.0.1", false},
		{"should take the right root and name under verify-full", SSLVerifyFull, pki.rootFile, "127.0.0.1", true},
		{"should refuse the wrong name under verify-full", SSLVerifyFull, pki.rootFile, "localhost", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t)
			var password []byte
			done := f.serve(func() {
				fc := f.accept()
				if err := fc.answerSSL('S', &pki.cert); err != nil {
					return
				}
				fc.startup()
				fc.send('R', u32(authCleartext))
				password = fc.expect('p')
				fc.welcome()
			})

			cfg := fakeTLSConfig(f, tc.mode)
			cfg.SSLRootCert, cfg.Host = tc.root, tc.host
			c, err := connectFake(t, f, cfg)
			<-done
			if tc.connect != (err == nil) {
				t.Fatalf("got %v, want connected: %v", err, tc.connect)
			}
			if err != nil {
				if !errors.Is(err, errHandshake) {
					t.Fatalf("got %v, want the handshake refused", err)
				}

				return
			}
			defer c.Close()
			if _, ok := c.netConn.(*tls.Conn); !ok || string(password) != fakePassword+"\x00" {
				t.Fatalf("TLS %v, the server got %q", ok, password)
			}
		})
	}
}

func sslAnswer(t *testing.T) byte {
	t.Helper()
	nc, err := net.DialTimeout("tcp", net.JoinHostPort(testServer.admin.Host, testServer.admin.Port), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	_ = nc.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := nc.Write(binary.BigEndian.AppendUint32(u32(8), sslRequestCode)); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if _, err := io.ReadFull(nc, b[:]); err != nil {
		t.Fatal(err)
	}

	return b[0]
}

func serverTLSRoot(t *testing.T) string {
	t.Helper()
	if testServer.admin.User == "" {
		t.Skip(testURLVariable + " is unset")
	}
	root := os.Getenv(testTLSRootVariable)
	answer := sslAnswer(t)
	switch {
	case root == "" && answer == 'N':
		t.Skip("the server answers N to an SSLRequest, so it has no TLS; testdata/tlscert says how to start one that has")
	case root == "":
		t.Skip("the server has TLS, but " + testTLSRootVariable + " doesn't name its root")
	case answer != 'S':
		t.Fatalf("%s is set, but the server answers %q to an SSLRequest: it has no TLS", testTLSRootVariable, answer)
	}

	return root
}

func connectTLS(t *testing.T, cfg Config) (*Conn, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := Connect(ctx, cfg)
	if err == nil {
		t.Cleanup(func() { _ = c.Close() })
	}

	return c, err
}

func TestTLSAgainstPostgres(t *testing.T) {
	root := serverTLSRoot(t)
	scram := roleConfig(t, "pgwire_test_scram", testServer.password)

	sslOf := func(t *testing.T, c *Conn) string {
		t.Helper()
		got := rowsOf(t, c, "SELECT ssl::text || ' ' || version || ' ' || system_user FROM pg_stat_ssl WHERE pid = pg_backend_pid()")

		return got[0][0]
	}

	for _, mode := range []string{"", SSLRequire} {
		t.Run("should sign in by SCRAM over TLS with sslmode "+mode, func(t *testing.T) {
			cfg := scram
			cfg.SSLMode = mode
			c, err := connectTLS(t, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if got := sslOf(t, c); got != "true TLSv1.3 scram-sha-256:pgwire_test_scram" {
				t.Fatalf("pg_stat_ssl says %q", got)
			}
		})
	}

	t.Run("should refuse the self-signed root under verify-full", func(t *testing.T) {
		cfg := scram
		cfg.SSLMode = SSLVerifyFull
		if _, err := connectTLS(t, cfg); !errors.Is(err, errHandshake) {
			t.Fatalf("got %v, want the handshake refused", err)
		}
	})

	t.Run("should take the right root and name under verify-full, and refuse the wrong name", func(t *testing.T) {
		cfg := scram
		cfg.SSLMode, cfg.SSLRootCert = SSLVerifyFull, root
		c, err := connectTLS(t, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := sslOf(t, c); !strings.HasPrefix(got, "true ") {
			t.Fatalf("pg_stat_ssl says %q", got)
		}
		cfg.Host = "localhost"
		if _, err := connectTLS(t, cfg); !errors.Is(err, errHandshake) {
			t.Fatalf("by the wrong name: got %v, want the handshake refused", err)
		}
	})

	t.Run("should send a cleartext password over TLS", func(t *testing.T) {
		cfg := roleConfig(t, "pgwire_test_cleartext", testServer.password)
		cfg.SSLMode = SSLRequire
		if _, err := connectTLS(t, cfg); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("should send the cancel request over TLS too", func(t *testing.T) {
		var sslRequests atomic.Int32
		p := startProxy(t, net.JoinHostPort(scram.Host, scram.Port), func() rule {
			return func(dir, typ byte, body []byte) action {
				if typ == 0 && bytes.Equal(body, u32(sslRequestCode)) {
					sslRequests.Add(1)
				}

				return forward
			}
		})
		cfg := scram
		cfg.SSLMode = SSLRequire
		cfg.Host, cfg.Port = p.addr()
		c, err := connectTLS(t, cfg)
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		rows, err := c.SimpleQuery(ctx, "SELECT pg_sleep(10)")
		if err == nil {
			err = rows.Close()
		}
		var e *Error
		if !errors.As(err, &e) || e.Code != queryCanceled || time.Since(start) > time.Second {
			t.Fatalf("got %v after %v, want 57014 within 1 s", err, time.Since(start))
		}
		if n := sslRequests.Load(); n != 2 || c.State() != StateIdle {
			t.Fatalf("%d SSLRequests, state %v: want one for the connection and one for its cancel", n, c.State())
		}
	})
}

func TestTLSParseURLReadsSSLModeAndRootCert(t *testing.T) {
	cfg, err := ParseURL("postgres://orchard:s3cret-pear@db.example.test:6543/orchard?sslmode=verify-full&sslrootcert=/etc/orchard/root.crt")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SSLMode != SSLVerifyFull || cfg.SSLRootCert != "/etc/orchard/root.crt" {
		t.Fatalf("got %+v", cfg)
	}
	for _, query := range []string{"sslmode=allow", "sslmode=require&sslrootcert=/etc/orchard/root.crt", "sslmode=require&sslmode=disable", "sslcert=/etc/orchard/client.crt"} {
		_, err := ParseURL("postgres://orchard:s3cret-pear@db.example.test/orchard?" + query)
		if err == nil || strings.Contains(err.Error(), "s3cret-pear") {
			t.Errorf("?%s gave %v", query, err)
		}
	}
}
