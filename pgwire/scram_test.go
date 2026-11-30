package pgwire

import (
	"fmt"
	"strings"
	"testing"
)

// RFC 3454's tables C.1.2 and B.1, in full.
const (
	tableC12 = "\u00a0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u200b\u202f\u205f\u3000"
	tableB1  = "\u00ad\u034f\u1806\u180b\u180c\u180d\u200b\u200c\u200d\u2060\ufe00\ufe01\ufe02\ufe03\ufe04\ufe05" +
		"\ufe06\ufe07\ufe08\ufe09\ufe0a\ufe0b\ufe0c\ufe0d\ufe0e\ufe0f\ufeff"
)

func TestSCRAMMatchesRFC7677(t *testing.T) {
	s := newSCRAM("user", "pencil", "rOprNGfwEbeRWgbNEkqO")
	if got := string(s.clientFirst()); got != "n,,n=user,r=rOprNGfwEbeRWgbNEkqO" {
		t.Fatalf("client-first %q", got)
	}
	final, err := s.clientFinal([]byte("r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,s=W22ZaJ0SNY7soEsUEjb6gQ==,i=4096"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "c=biws,r=rOprNGfwEbeRWgbNEkqO%hvYDpWUa2RaTCAfuxFIlj)hNlF$k0,p=dHzbZapWIk4jUhN+Ute9ytag9zjfMHgsqmmiz7AndVQ="; string(final) != want {
		t.Fatalf("client-final %q, want %q", final, want)
	}
	if err := s.verify([]byte("v=6rriTRBi23WpRR/wtup+mMhUZUn/dB5nLTJRsjl95G4=")); err != nil || !s.verified {
		t.Fatalf("the RFC's server signature: %v", err)
	}
}

func TestSASLPrep(t *testing.T) {
	cases := []struct{ name, password, want string }{
		{"should keep an ASCII password", "pear tree", "pear tree"},
		{"should keep an ASCII control character", "pear\ttree", "pear\ttree"},
		{"should keep an empty password", "", ""},
		{"should map a no-break space to a space", "pear\u00a0tree", "pear tree"},
		{"should drop a soft hyphen", "pear\u00adtree", "peartree"},
		{"should map a zero-width space to a space, as Postgres does", "pear\u200btree", "pear tree"},
		{"should map every code point of both tables", "a" + tableC12 + tableB1 + "b", "a" + strings.Repeat(" ", 18) + "b"},
		{"should keep a password that isn't UTF-8", "pear\xfftree", "pear\xfftree"},
		{"should keep a password that maps to nothing", "\u00ad\ufeff", "\u00ad\ufeff"},
		{"should keep a password with a control character beside a mapped one", "pear\x01\u00a0tree", "pear\x01\u00a0tree"},
		{"should keep a password with a control character beside an unmapped one", "p\u00e9ar\x7f", "p\u00e9ar\x7f"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, prepared := saslPrep(tc.password); got != tc.want || !prepared {
				t.Fatalf("got %q, %v, want %q, prepared", got, prepared, tc.want)
			}
		})
	}

	for _, password := range []string{"p\u00e9ar", "pear\u200etree", "pear\ufb01tree", "pear\U0001f350", "p\u00e9ar\u00a0tree"} {
		t.Run(fmt.Sprintf("should keep %+q, which may need NFKC", password), func(t *testing.T) {
			if got, prepared := saslPrep(password); got != password || prepared {
				t.Fatalf("got %q, %v, want it as it is, unprepared", got, prepared)
			}
		})
	}
}
