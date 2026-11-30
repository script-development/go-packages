package pgwire

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
)

const (
	scramSHA256 = "SCRAM-SHA-256"
	// The count comes from the server and sets how long the key derivation runs. Postgres's default is 4096.
	maxSCRAMIterations = 1 << 20
)

var (
	errSCRAMNonce     = errors.New("pgwire: the server's SCRAM nonce doesn't extend the client's")
	errSCRAMSignature = errors.New("pgwire: the server's SCRAM signature is wrong, so it doesn't know the password")
)

type scram struct {
	password        string
	nonce           string
	clientFirstBare string
	serverSignature []byte
	verified        bool
}

// newSCRAM takes the user for RFC 7677's test vector only: Postgres reads the user from the
// startup message and ignores this one, so the client sends it empty.
func newSCRAM(user, password, nonce string) *scram {
	return &scram{password: password, nonce: nonce, clientFirstBare: "n=" + user + ",r=" + nonce}
}

func newNonce() string {
	return rand.Text()
}

// clientFirst starts with the gs2 header "n,,": this client doesn't do channel binding. "y,," would
// tell a server that offers SCRAM-SHA-256-PLUS that the client believes it offers none, and the
// server refuses that as a downgrade.
func (s *scram) clientFirst() []byte {
	return []byte("n,," + s.clientFirstBare)
}

func (s *scram) clientFinal(serverFirst []byte) ([]byte, error) {
	msg := string(serverFirst)
	parts := strings.Split(msg, ",")
	if len(parts) < 3 || !strings.HasPrefix(parts[0], "r=") || !strings.HasPrefix(parts[1], "s=") || !strings.HasPrefix(parts[2], "i=") {
		return nil, malformed("SCRAM server-first")
	}

	nonce := parts[0][2:]
	if len(nonce) <= len(s.nonce) || !strings.HasPrefix(nonce, s.nonce) {
		return nil, errSCRAMNonce
	}
	salt, err := base64.StdEncoding.DecodeString(parts[1][2:])
	if err != nil || len(salt) == 0 {
		return nil, malformed("SCRAM salt")
	}
	iterations, err := strconv.Atoi(parts[2][2:])
	if err != nil || iterations < 1 || iterations > maxSCRAMIterations {
		return nil, malformed("SCRAM iteration count")
	}

	salted, err := pbkdf2.Key(sha256.New, s.password, salt, iterations, sha256.Size)
	if err != nil {
		return nil, err
	}
	clientKey := mac(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	withoutProof := "c=biws,r=" + nonce
	authMessage := s.clientFirstBare + "," + msg + "," + withoutProof
	proof := mac(storedKey[:], authMessage)
	for i := range proof {
		proof[i] ^= clientKey[i]
	}
	s.serverSignature = mac(mac(salted, "Server Key"), authMessage)

	return []byte(withoutProof + ",p=" + base64.StdEncoding.EncodeToString(proof)), nil
}

func (s *scram) verify(serverFinal []byte) error {
	first, _, _ := strings.Cut(string(serverFinal), ",")
	if value, ok := strings.CutPrefix(first, "e="); ok {
		return errors.New("pgwire: the server refused the SCRAM sign-in: " + value)
	}
	value, ok := strings.CutPrefix(first, "v=")
	if !ok {
		return malformed("SCRAM server-final")
	}
	signature, err := base64.StdEncoding.DecodeString(value)
	if err != nil || !hmac.Equal(signature, s.serverSignature) {
		return errSCRAMSignature
	}
	s.verified = true

	return nil
}

func mac(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))

	return h.Sum(nil)
}
