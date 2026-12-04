package sqldialect

import (
	"strconv"
	"testing"
)

func TestPlaceholder(t *testing.T) {
	t.Run("should number Postgres's markers", func(t *testing.T) {
		if got := Postgres.Placeholder(1) + " " + Postgres.Placeholder(12); got != "$1 $12" {
			t.Fatalf("got %q", got)
		}
	})

	t.Run("should give MySQL's positional marker", func(t *testing.T) {
		if got := MySQL.Placeholder(1) + " " + MySQL.Placeholder(12); got != "? ?" {
			t.Fatalf("got %q", got)
		}
	})

	for _, d := range []Dialect{"", "sqlite"} {
		t.Run("should panic on the dialect "+strconv.Quote(string(d)), func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Fatal("no panic")
				}
			}()
			d.Placeholder(1)
		})
	}
}
