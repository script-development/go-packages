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
	"unicode/utf8"
)

const (
	scramSHA256 = "SCRAM-SHA-256"
	// The count comes from the server and sets how long the key derivation runs. Postgres's default is 4096.
	maxSCRAMIterations = 1 << 20
)

var (
	errSCRAMNonce      = errors.New("pgwire: the server's SCRAM nonce doesn't extend the client's")
	errSCRAMSignature  = errors.New("pgwire: the server's SCRAM signature is wrong, so it doesn't know the password")
	errSCRAMUnprepared = errors.New("pgwire: the server refused the password, which may need the Unicode normalization " +
		"of SASLprep that this client doesn't do")
)

type scram struct {
	password        string
	nonce           string
	clientFirstBare string
	serverSignature []byte
	verified        bool
	unprepared      bool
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

// saslPrep returns the password as Postgres prepares it for SCRAM, and whether that is certain.
// Postgres hashes the password as it is when it isn't UTF-8 or SASLprep refuses it, as it refuses
// an empty result and an ASCII control character. An ASCII result needs no NFKC. A result that
// isn't ASCII needs SASLprep's other tables and NFKC, which this client doesn't have, so it gets
// the password as it is: what Postgres hashes when SASLprep refuses it or leaves it unchanged.
func saslPrep(password string) (string, bool) {
	if !utf8.ValidString(password) {
		return password, true
	}
	prepared := make([]byte, 0, len(password))
	ascii := true
	for _, r := range password {
		switch {
		case nonASCIISpace(r):
			prepared = append(prepared, ' ')
		case mappedToNothing(r):
		case r < 0x20 || r == 0x7F:
			return password, true
		case r >= utf8.RuneSelf:
			ascii = false
		default:
			prepared = append(prepared, byte(r))
		}
	}
	if !ascii {
		return password, false
	}
	if len(prepared) == 0 {
		return password, true
	}

	return string(prepared), true
}

// nonASCIISpace reports whether r is in RFC 3454's table C.1.2. U+200B is in table B.1 too, and
// Postgres maps it to a space.
func nonASCIISpace(r rune) bool {
	switch r {
	case 0x00A0, 0x1680, 0x2000, 0x2001, 0x2002, 0x2003, 0x2004, 0x2005, 0x2006, 0x2007, 0x2008,
		0x2009, 0x200A, 0x200B, 0x202F, 0x205F, 0x3000:
		return true
	}

	return false
}

// mappedToNothing reports whether r is in RFC 3454's table B.1.
func mappedToNothing(r rune) bool {
	switch r {
	case 0x00AD, 0x034F, 0x1806, 0x180B, 0x180C, 0x180D, 0x200B, 0x200C, 0x200D, 0x2060, 0xFE00,
		0xFE01, 0xFE02, 0xFE03, 0xFE04, 0xFE05, 0xFE06, 0xFE07, 0xFE08, 0xFE09, 0xFE0A, 0xFE0B,
		0xFE0C, 0xFE0D, 0xFE0E, 0xFE0F, 0xFEFF:
		return true
	}

	return false
}
