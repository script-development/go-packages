package compress

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/script-development/go-packages/internal/flushing"
)

// unwrapOnly passes a flush on only through Unwrap.
type unwrapOnly struct{ http.ResponseWriter }

func (u unwrapOnly) Unwrap() http.ResponseWriter { return u.ResponseWriter }

// noFlush is a writer a flush can't reach through: no Flush, no FlushError, no Unwrap.
type noFlush struct{ http.ResponseWriter }

func TestFlush(t *testing.T) {
	t.Run("should pass a flush on to a flusher behind an Unwrap", func(t *testing.T) {
		rec := httptest.NewRecorder()
		Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if !flushing.Supported(w) {
				t.Error("compress says the flusher behind an Unwrap can't flush")
			}
			_, _ = w.Write([]byte("data: first\n\n"))
			_ = http.NewResponseController(w).Flush()
		})).ServeHTTP(unwrapOnly{rec}, httptest.NewRequest(http.MethodGet, "/", nil))
		if !rec.Flushed {
			t.Fatal("the flush stopped at compress")
		}
	})

	t.Run("should answer 200 to a flush before anything is written", func(t *testing.T) {
		rec := httptest.NewRecorder()
		Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_ = http.NewResponseController(w).Flush()
		})).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		if rec.Code != http.StatusOK || !rec.Flushed {
			t.Fatalf("answered %d, flushed %v", rec.Code, rec.Flushed)
		}
	})

	t.Run("should say it can't flush over a writer that can't", func(t *testing.T) {
		Handler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if flushing.Supported(w) {
				t.Error("compress claims a flush the writer beneath can't make")
			}
		})).ServeHTTP(noFlush{httptest.NewRecorder()}, httptest.NewRequest(http.MethodGet, "/", nil))
	})
}
