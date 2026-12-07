package flushing_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/script-development/go-packages/internal/flushing"
)

type plain struct{ http.ResponseWriter }

type flusher struct{ http.ResponseWriter }

func (flusher) Flush() {}

type flushError struct{ http.ResponseWriter }

func (flushError) FlushError() error { return nil }

type unwrapper struct{ http.ResponseWriter }

func (u unwrapper) Unwrap() http.ResponseWriter { return u.ResponseWriter }

type prober struct {
	http.ResponseWriter
	can bool
}

func (p prober) CanFlush() bool  { return p.can }
func (prober) FlushError() error { return nil }

func TestSupported(t *testing.T) {
	base := httptest.NewRecorder()
	cases := []struct {
		name string
		w    http.ResponseWriter
		want bool
	}{
		{"should refuse a writer with no way to flush", plain{base}, false},
		{"should take a Flusher", flusher{plain{base}}, true},
		{"should take a FlushError", flushError{plain{base}}, true},
		{"should look through Unwrap to a Flusher", unwrapper{flusher{plain{base}}}, true},
		{"should look through Unwrap to a writer that can't flush", unwrapper{plain{base}}, false},
		{"should ask a Prober before its FlushError", prober{base, false}, false},
		{"should take a Prober that can flush", prober{plain{base}, true}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := flushing.Supported(c.w); got != c.want {
				t.Fatalf("Supported %v, want %v", got, c.want)
			}
		})
	}
}
