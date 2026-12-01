package phpjson

import (
	"math"
	"testing"
)

func TestJSONFloat(t *testing.T) {
	// Each written by json_encode([$f]) on PHP 8.5, with serialize_precision=-1.
	cells := []struct {
		f    float64
		want string
	}{
		{100, "100"}, {51.5, "51.5"}, {900.5, "900.5"}, {0.1, "0.1"}, {0.30000000000000004, "0.30000000000000004"},
		{1.0 / 3, "0.3333333333333333"}, {1e14, "100000000000000"}, {1e15, "1000000000000000"},
		{123456789012345, "123456789012345"}, {1e16, "10000000000000000"}, {1.5e16, "15000000000000000"},
		{1e17, "1.0e+17"}, {1e20, "1.0e+20"}, {1e21, "1.0e+21"}, {1e22, "1.0e+22"}, {1e100, "1.0e+100"},
		{0.001, "0.001"}, {0.0001, "0.0001"}, {0.00001, "1.0e-5"}, {1.5e-5, "1.5e-5"}, {1e-7, "1.0e-7"},
		{5e-324, "5.0e-324"}, {math.MaxFloat64, "1.7976931348623157e+308"}, {math.Copysign(0, -1), "-0"},
		{-1.5, "-1.5"}, {2147483648, "2147483648"}, {9007199254740993, "9007199254740992"}, {123.456e5, "12345600"},
	}
	for _, c := range cells {
		t.Run("should write "+c.want+" as json_encode does", func(t *testing.T) {
			if got := Float(c.f); got != c.want {
				t.Fatalf("got %s", got)
			}
		})
	}
}

func TestJSONString(t *testing.T) {
	t.Run("should escape a slash and every non-ASCII character, as json_encode does", func(t *testing.T) {
		var j Writer
		j.String("a/b \"c\" \\ é 🔥\n\x01")
		if got, want := j.b.String(), `"a\/b \"c\" \\ \u00e9 \ud83d\udd25\n\u0001"`; got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	})
}

func TestJSONInvalidUTF8(t *testing.T) {
	t.Run("should write an invalid byte as \\ufffd, as the package doc says, where json_encode refuses the string", func(t *testing.T) {
		var j Writer
		j.String("a\xffb")
		if got, want := j.b.String(), `"a\ufffdb"`; got != want {
			t.Fatalf("got %s, want %s", got, want)
		}
	})
}

func TestJSONInfinity(t *testing.T) {
	t.Run("should refuse an infinity, as json_encode does", func(t *testing.T) {
		var j Writer
		if err := j.Float(math.Inf(-1)); err == nil {
			t.Fatalf("wrote %s", j.b.String())
		}
	})
}

func TestNumber(t *testing.T) {
	// Each json_encode(json_decode($n)) on PHP 8.5.
	cells := []struct{ literal, want string }{
		{"95", "95"}, {"-0", "0"}, {"51.5", "51.5"}, {"95.50", "95.5"}, {"1e2", "100"}, {"100.0", "100"},
		{"9223372036854775807", "9223372036854775807"}, {"9223372036854775808", "9.223372036854776e+18"}, {"5000.25", "5000.25"},
	}
	for _, c := range cells {
		t.Run("should give back "+c.literal+" as "+c.want, func(t *testing.T) {
			if got, err := Number(c.literal); err != nil || got != c.want {
				t.Fatalf("got %s, %v", got, err)
			}
		})
	}
	t.Run("should refuse a number past a double, as json_encode refuses INF", func(t *testing.T) {
		if _, err := Number("1e400"); err == nil {
			t.Fatal("no error")
		}
	})
}
