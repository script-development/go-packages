package pgwire

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"
)

// The sslmode values, as libpq names them. An empty SSLMode is SSLPrefer, libpq's default and the
// mode Laravel connects with.
const (
	SSLDisable    = "disable"
	SSLPrefer     = "prefer"
	SSLRequire    = "require"
	SSLVerifyFull = "verify-full"
)

const sslRequestCode = 80877103

var (
	errTLSDeclined = errors.New("pgwire: the server declined TLS, which the sslmode requires")
	errHandshake   = errors.New("pgwire: the TLS handshake failed")
)

func checkSSLMode(cfg Config) error {
	switch cfg.SSLMode {
	case "", SSLDisable, SSLPrefer, SSLRequire, SSLVerifyFull:
	default:
		return errors.New("pgwire: sslmode must be disable, prefer, require or verify-full")
	}
	if cfg.SSLRootCert != "" && cfg.SSLMode != SSLVerifyFull {
		return errors.New("pgwire: sslrootcert is read only under verify-full")
	}

	return nil
}

// open dials and negotiates TLS as cfg.SSLMode says, for a query's connection and a cancel
// request's alike. Under prefer, as in libpq, a server that declines gets plaintext on the same
// connection, and a handshake that fails gets a fresh one without TLS.
func open(ctx context.Context, cfg Config) (net.Conn, error) {
	nc, err := dial(ctx, cfg)
	if err != nil || cfg.SSLMode == SSLDisable {
		return nc, err
	}
	tc, err := negotiateTLS(ctx, nc, cfg)
	if err == nil {
		return tc, nil
	}
	_ = nc.Close()
	if (cfg.SSLMode == "" || cfg.SSLMode == SSLPrefer) && errors.Is(err, errHandshake) {
		return dial(ctx, cfg)
	}

	return nil, err
}

func negotiateTLS(ctx context.Context, nc net.Conn, cfg Config) (net.Conn, error) {
	tlsCfg, err := tlsConfig(cfg)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = nc.SetDeadline(time.Unix(1, 0)) })
	defer stop()

	var b [8]byte
	binary.BigEndian.PutUint32(b[0:], 8)
	binary.BigEndian.PutUint32(b[4:], sslRequestCode)
	if _, err := nc.Write(b[:]); err != nil {
		return nil, err
	}
	// One byte, read straight from the socket: nothing the server sends after it may be taken for
	// plaintext, so every later byte goes to the TLS handshake.
	if _, err := io.ReadFull(nc, b[:1]); err != nil {
		return nil, err
	}
	switch b[0] {
	case 'N':
		if cfg.SSLMode == "" || cfg.SSLMode == SSLPrefer {
			return nc, nil
		}

		return nil, errTLSDeclined
	case 'S':
		tc := tls.Client(nc, tlsCfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, fmt.Errorf("%w: %w", errHandshake, err)
		}

		return tc, nil
	}

	return nil, fmt.Errorf("%w: the server answered an SSLRequest with %s", errProtocol, typeName(b[0]))
}

// tlsConfig verifies the certificate and host name only under verify-full: prefer and require
// encrypt without verifying, as libpq's do when no root certificate is given.
func tlsConfig(cfg Config) (*tls.Config, error) {
	c := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: cfg.Host, NextProtos: []string{"postgresql"}}
	if cfg.SSLMode != SSLVerifyFull {
		c.InsecureSkipVerify = true

		return c, nil
	}
	if cfg.SSLRootCert == "" {
		return c, nil
	}
	pem, err := os.ReadFile(cfg.SSLRootCert)
	if err != nil {
		return nil, fmt.Errorf("pgwire: sslrootcert: %w", err)
	}
	c.RootCAs = x509.NewCertPool()
	if !c.RootCAs.AppendCertsFromPEM(pem) {
		return nil, errors.New("pgwire: sslrootcert holds no PEM certificate")
	}

	return c, nil
}
