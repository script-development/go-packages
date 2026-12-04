package session

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
)

// maxPayload bounds a stored payload before it is decoded, far above what a session holds.
const maxPayload = 64 << 10

const payloadVersion = 1

var errUnreadable = errors.New("session: the stored payload doesn't open")

type payload struct {
	V            int    `json:"v"`
	UserID       *int64 `json:"user_id,omitempty"`
	CSRF         string `json:"csrf"`
	OAuthState   string `json:"oauth_state,omitempty"`
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

type sealer struct {
	aead    cipher.AEAD
	xsrfKey []byte
	label   string
}

// newSealer derives two keys from the configured one: AES-256-GCM's for the payload, and HMAC-SHA256's
// for the XSRF cookie, so neither use can be turned against the other.
func newSealer(key []byte, label string) (sealer, error) {
	if len(key) != 32 {
		return sealer{}, fmt.Errorf("session: the key is %d bytes, not 32", len(key))
	}
	payloadKey, err := hkdf.Key(sha256.New, key, nil, label+" session payload v1", 32)
	if err != nil {
		return sealer{}, err
	}
	xsrfKey, err := hkdf.Key(sha256.New, key, nil, label+" xsrf cookie v1", 32)
	if err != nil {
		return sealer{}, err
	}
	block, err := aes.NewCipher(payloadKey)
	if err != nil {
		return sealer{}, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return sealer{}, err
	}

	return sealer{aead: aead, xsrfKey: xsrfKey, label: label}, nil
}

// The row's id is the additional data, so a payload copied onto another row doesn't open there.
func (s sealer) additionalData(id string) []byte {
	return []byte(s.label + " session v1 " + id)
}

func (s sealer) seal(id string, p payload) (string, error) {
	p.V = payloadVersion
	plain, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize())
	_, _ = rand.Read(nonce)

	return base64.StdEncoding.EncodeToString(s.aead.Seal(nonce, nonce, plain, s.additionalData(id))), nil
}

func (s sealer) open(id, stored string) (payload, error) {
	if len(stored) > base64.StdEncoding.EncodedLen(maxPayload) {
		return payload{}, errUnreadable
	}
	sealed, err := base64.StdEncoding.DecodeString(stored)
	if err != nil || len(sealed) < s.aead.NonceSize()+s.aead.Overhead() {
		return payload{}, errUnreadable
	}
	nonce, box := sealed[:s.aead.NonceSize()], sealed[s.aead.NonceSize():]
	plain, err := s.aead.Open(nil, nonce, box, s.additionalData(id))
	if err != nil {
		return payload{}, errUnreadable
	}
	var p payload
	if json.Unmarshal(plain, &p) != nil || p.V != payloadVersion || len(p.CSRF) != csrfLength {
		return payload{}, errUnreadable
	}

	return p, nil
}

// xsrf is what the XSRF-TOKEN cookie carries for a token: its HMAC, never the token itself, as
// Laravel's cookie is the token encrypted.
func (s sealer) xsrf(csrf string) string {
	mac := hmac.New(sha256.New, s.xsrfKey)
	mac.Write([]byte(csrf))

	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

const (
	cookieBytes = 32
	csrfLength  = 40
)

// newCookie is a session's secret, as the cookie carries it. The row stores only its hash.
func newCookie() string {
	b := make([]byte, cookieBytes)
	_, _ = rand.Read(b)

	return base64.RawURLEncoding.EncodeToString(b)
}

func validCookie(value string) bool {
	b, err := base64.RawURLEncoding.DecodeString(value)

	return err == nil && len(b) == cookieBytes
}

// rowID stays single-case: MySQL's usual collation compares sessions.id without regard to case, so
// two ids that differed only in case would name the same row there.
func rowID(cookie string) string {
	sum := sha256.Sum256([]byte(cookie))

	return hex.EncodeToString(sum[:])
}

func newCSRF() string {
	return (rand.Text() + rand.Text())[:csrfLength]
}
