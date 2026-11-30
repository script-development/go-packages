// Command tlscert writes a root certificate and a server certificate it signs, for
// TestTLSAgainstPostgres. From the module's root:
//
//	go run ./pgwire/testdata/tlscert -dir /tmp/pgwire-tls -san 127.0.0.1
//	docker run -d --name pgwire-tls --user "$(id -u):$(id -g)" -e PGDATA=/tmp/pgdata \
//	  -e POSTGRES_PASSWORD=… -p 127.0.0.1:55432:5432 -v /tmp/pgwire-tls:/certs:ro \
//	  -v "$PWD/pgwire/testdata/pg_hba.conf:/etc/pgwire/pg_hba.conf:ro" postgres:17 \
//	  -c hba_file=/etc/pgwire/pg_hba.conf -c ssl=on \
//	  -c ssl_cert_file=/certs/server.crt -c ssl_key_file=/certs/server.key
//	PGWIRE_TEST_URL=postgres://postgres:…@127.0.0.1:55432/postgres \
//	  PGWIRE_TEST_TLS_ROOT=/tmp/pgwire-tls/root.crt go test ./pgwire/... -run TLS
//
// Postgres reads a key only its owner can read, so the container runs as the user who owns the
// files. The test connects by 127.0.0.1 and expects "localhost" to be refused, so -san leaves
// localhost out.
package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"flag"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	dir := flag.String("dir", "", "the directory to write root.crt, server.crt and server.key into")
	san := flag.String("san", "127.0.0.1", "the server certificate's names: IP addresses or DNS names, comma-separated")
	flag.Parse()
	if *dir == "" {
		fmt.Fprintln(os.Stderr, "tlscert: -dir is required")
		os.Exit(2)
	}
	if err := write(*dir, strings.Split(*san, ",")); err != nil {
		fmt.Fprintln(os.Stderr, "tlscert:", err)
		os.Exit(1)
	}
}

func write(dir string, names []string) error {
	now := time.Now()
	rootKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	rootTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "pgwire test root"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTemplate, rootTemplate, &rootKey.PublicKey, rootKey)
	if err != nil {
		return err
	}
	root, err := x509.ParseCertificate(rootDER)
	if err != nil {
		return err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "pgwire test server"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(30 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else if n != "" {
			template.DNSNames = append(template.DNSNames, n)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, template, root, &key.PublicKey, rootKey)
	if err != nil {
		return err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for name, block := range map[string]*pem.Block{
		"root.crt":   {Type: "CERTIFICATE", Bytes: rootDER},
		"server.crt": {Type: "CERTIFICATE", Bytes: der},
		"server.key": {Type: "PRIVATE KEY", Bytes: keyDER},
	} {
		if err := os.WriteFile(filepath.Join(dir, name), pem.EncodeToMemory(block), 0o600); err != nil {
			return err
		}
	}

	return nil
}
