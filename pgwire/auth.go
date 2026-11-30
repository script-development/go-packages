package pgwire

import (
	"crypto/tls"
	"errors"
	"fmt"
	"slices"
	"strconv"
)

const (
	authOK           = 0
	authCleartext    = 3
	authSASL         = 10
	authSASLContinue = 11
	authSASLFinal    = 12
)

var (
	errCleartextRefused  = errors.New("pgwire: the server asks for the password in cleartext, which is sent only over TLS")
	errServerUnverified  = errors.New("pgwire: the server said the sign-in succeeded before it proved it knows the password")
	errNoSCRAM           = errors.New("pgwire: the server offers no SASL mechanism this client speaks")
	errAuthOutOfSequence = fmt.Errorf("%w: a sign-in step out of sequence", errProtocol)
)

var authNames = map[uint32]string{2: "KerberosV5", 5: "MD5", 6: "SCMCredential", 7: "GSS", 9: "SSPI"}

func (c *Conn) authenticate() error {
	var s *scram
	for {
		typ, body, err := c.receive()
		if err != nil {
			return err
		}
		if typ == 'E' {
			e, err := parseError(body)
			if err != nil {
				return err
			}
			if e.Code == invalidPassword && s != nil && s.unprepared {
				return fmt.Errorf("%w: %w", errSCRAMUnprepared, e)
			}

			return e
		}
		if typ != 'R' {
			return unexpected(typ)
		}

		m := msgReader{b: body}
		code := m.uint32()
		if m.bad {
			return malformed("Authentication")
		}

		switch code {
		case authOK:
			if s != nil && !s.verified {
				return errServerUnverified
			}

			return nil
		case authCleartext:
			if _, ok := c.netConn.(*tls.Conn); !ok {
				return errCleartextRefused
			}
			c.startMessage('p')
			c.putCString(c.cfg.Password)
			c.endMessage()
		case authSASL:
			if s != nil {
				return errAuthOutOfSequence
			}
			var mechanisms []string
			for !m.bad && len(m.b) > 0 && m.b[0] != 0 {
				mechanisms = append(mechanisms, m.cstring())
			}
			if m.byte() != 0 || m.bad || len(m.b) != 0 {
				return malformed("AuthenticationSASL")
			}
			if !slices.Contains(mechanisms, scramSHA256) {
				return errNoSCRAM
			}
			password, prepared := saslPrep(c.cfg.Password)
			s = newSCRAM("", password, newNonce())
			s.unprepared = !prepared
			first := s.clientFirst()
			c.startMessage('p')
			c.putCString(scramSHA256)
			c.putUint32(uint32(len(first)))
			c.w = append(c.w, first...)
			c.endMessage()
		case authSASLContinue:
			if s == nil || s.serverSignature != nil {
				return errAuthOutOfSequence
			}
			final, err := s.clientFinal(m.b)
			if err != nil {
				return err
			}
			c.startMessage('p')
			c.w = append(c.w, final...)
			c.endMessage()
		case authSASLFinal:
			if s == nil || s.serverSignature == nil || s.verified {
				return errAuthOutOfSequence
			}
			if err := s.verify(m.b); err != nil {
				return err
			}
		default:
			name, ok := authNames[code]
			if !ok {
				name = strconv.FormatUint(uint64(code), 10)
			}

			return fmt.Errorf("pgwire: the server asks for sign-in method %s, which this client doesn't speak", name)
		}

		if err := c.flush(); err != nil {
			return err
		}
	}
}
