package compress

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAcceptsGzip(t *testing.T) {
	t.Run("should take gzip only when its weight is above zero", func(t *testing.T) {
		for header, want := range map[string]bool{
			"":                        false,
			"gzip":                    true,
			"GZIP":                    true,
			"br, gzip;q=0.5":          true,
			"gzip;q=0":                false,
			"gzip; q=0.000":           false,
			"*":                       true,
			"*;q=0":                   false,
			"gzip;q=0, *":             false,
			"identity, deflate":       false,
			"deflate, *;q=0.1":        true,
			"br":                      false,
			"zstd":                    false,
			"gzip, deflate, br, zstd": true,
		} {
			if got := AcceptsGzip([]string{header}); got != want {
				t.Errorf("AcceptsGzip(%q) = %v, want %v", header, got, want)
			}
		}
	})
}

func TestCompressible(t *testing.T) {
	t.Run("should take the types Caddy compresses, and no others", func(t *testing.T) {
		for contentType, want := range map[string]bool{
			"application/json":                true,
			"Application/JSON; charset=utf-8": true,
			"text/html; charset=utf-8":        true,
			"text/javascript; charset=utf-8":  true,
			"text/css":                        true,
			"image/svg+xml":                   true,
			"image/png":                       false,
			"font/woff2":                      false,
			"application/octet-stream":        false,
			"":                                false,
		} {
			if got := Compressible(contentType); got != want {
				t.Errorf("Compressible(%q) = %v, want %v", contentType, got, want)
			}
		}
	})
}

func serve(next http.HandlerFunc, header ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/example", nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	Handler(next).ServeHTTP(rec, req)

	return rec
}

func jsonOf(n int) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`"` + strings.Repeat("x", n-2) + `"`))
	}
}

func gunzip(t *testing.T, b []byte) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}

	return string(out)
}

func TestHandler(t *testing.T) {
	t.Run("should gzip an answer of 512 bytes and leave one of 511 as it is, with Vary only on the first", func(t *testing.T) {
		big := serve(jsonOf(MinLength), "Accept-Encoding", "gzip")
		if big.Header().Get("Content-Encoding") != "gzip" || big.Header().Get("Vary") != "Accept-Encoding" || len(gunzip(t, big.Body.Bytes())) != MinLength {
			t.Fatalf("512 bytes: encoding %q, Vary %q", big.Header().Get("Content-Encoding"), big.Header().Get("Vary"))
		}
		small := serve(jsonOf(MinLength-1), "Accept-Encoding", "gzip")
		if small.Header().Get("Content-Encoding") != "" || small.Header().Get("Vary") != "" || small.Body.Len() != MinLength-1 {
			t.Fatalf("511 bytes: encoding %q, Vary %q, %d bytes", small.Header().Get("Content-Encoding"), small.Header().Get("Vary"), small.Body.Len())
		}
	})

	t.Run("should say Vary and send identity when the client doesn't take gzip", func(t *testing.T) {
		for _, accept := range []string{"", "br", "zstd", "deflate", "gzip;q=0"} {
			rec := serve(jsonOf(4096), "Accept-Encoding", accept)
			if rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "Accept-Encoding" || rec.Body.Len() != 4096 {
				t.Errorf("Accept-Encoding %q: encoding %q, Vary %q, %d bytes", accept, rec.Header().Get("Content-Encoding"), rec.Header().Get("Vary"), rec.Body.Len())
			}
		}
	})

	t.Run("should keep every header the inner handler set, and add to its Vary", func(t *testing.T) {
		rec := serve(func(w http.ResponseWriter, _ *http.Request) {
			h := w.Header()
			h.Set("Content-Type", "application/json")
			h.Add("Set-Cookie", "session=example; Path=/; HttpOnly")
			h.Set("Content-Security-Policy", "default-src 'self'")
			h.Set("Access-Control-Allow-Origin", "*")
			h.Set("Vary", "Access-Control-Request-Method")
			h.Set("Content-Length", "2048")
			_, _ = w.Write(bytes.Repeat([]byte("e"), 2048))
		}, "Accept-Encoding", "gzip")
		h := rec.Header()
		if h.Get("Set-Cookie") == "" || h.Get("Content-Security-Policy") == "" || h.Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("headers lost: %v", h)
		}
		if got := strings.Join(h.Values("Vary"), ", "); got != "Access-Control-Request-Method, Accept-Encoding" {
			t.Fatalf("Vary %q, want the inner value kept and Accept-Encoding added", got)
		}
		if h.Get("Content-Length") != "" || h.Get("Content-Encoding") != "gzip" {
			t.Fatalf("Content-Length %q, encoding %q: a gzipped body can't keep the identity length", h.Get("Content-Length"), h.Get("Content-Encoding"))
		}
	})

	t.Run("should pass an answer that already carries a Content-Encoding exactly as it is", func(t *testing.T) {
		pre := bytes.Repeat([]byte{0x1f, 0x8b, 9}, 400)
		rec := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("Vary", "Accept-Encoding")
			_, _ = w.Write(pre)
		}, "Accept-Encoding", "gzip")
		if !bytes.Equal(rec.Body.Bytes(), pre) || len(rec.Header().Values("Vary")) != 1 {
			t.Fatalf("a precompressed answer was changed: %d bytes, Vary %v", rec.Body.Len(), rec.Header().Values("Vary"))
		}
	})

	t.Run("should leave types Caddy doesn't compress as they are", func(t *testing.T) {
		rec := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(make([]byte, 4096))
		}, "Accept-Encoding", "gzip")
		if rec.Header().Get("Content-Encoding") != "" || rec.Header().Get("Vary") != "" {
			t.Fatalf("a PNG: encoding %q, Vary %q", rec.Header().Get("Content-Encoding"), rec.Header().Get("Vary"))
		}
	})

	t.Run("should send a Range request's answer, and a HEAD's, as they are", func(t *testing.T) {
		if rec := serve(jsonOf(4096), "Accept-Encoding", "gzip", "Range", "bytes=0-99"); rec.Header().Get("Content-Encoding") != "" {
			t.Fatal("a Range request was gzipped")
		}
		req := httptest.NewRequest(http.MethodHead, "/", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		Handler(jsonOf(4096)).ServeHTTP(rec, req)
		if rec.Header().Get("Content-Encoding") != "" {
			t.Fatal("a HEAD was gzipped")
		}
	})

	t.Run("should send a partial answer as it is", func(t *testing.T) {
		rec := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(make([]byte, 4096))
		}, "Accept-Encoding", "gzip")
		if rec.Code != http.StatusPartialContent || rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("a 206: %d, encoding %q", rec.Code, rec.Header().Get("Content-Encoding"))
		}
	})

	t.Run("should give a gzipped answer its own tag, and leave a weak tag and an identity answer's tag alone", func(t *testing.T) {
		tagged := func(tag string, n int) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", tag)
				jsonOf(n)(w, r)
			}
		}
		if got := serve(tagged(`"page-7"`, 4096), "Accept-Encoding", "gzip").Header().Get("ETag"); got != `"page-7-gzip"` {
			t.Errorf("gzipped: ETag %q", got)
		}
		if got := serve(tagged(`"page-7"`, 4096)).Header().Get("ETag"); got != `"page-7"` {
			t.Errorf("identity: ETag %q", got)
		}
		if got := serve(tagged(`W/"page-7"`, 4096), "Accept-Encoding", "gzip").Header().Get("ETag"); got != `W/"page-7"` {
			t.Errorf("weak: ETag %q", got)
		}
	})

	stubETag := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"page-7"`)
		if slices.Contains(strings.Split(strings.ReplaceAll(r.Header.Get("If-None-Match"), " ", ""), ","), `"page-7"`) {
			w.WriteHeader(http.StatusNotModified)

			return
		}
		jsonOf(4096)(w, r)
	}

	t.Run("should still answer 304 to the gzip tag the client holds, and echo that tag", func(t *testing.T) {
		rec := serve(stubETag, "Accept-Encoding", "gzip", "If-None-Match", `"page-7-gzip"`)
		if rec.Code != http.StatusNotModified || rec.Header().Get("ETag") != `"page-7-gzip"` || rec.Body.Len() != 0 {
			t.Fatalf("%d, ETag %q, %d bytes", rec.Code, rec.Header().Get("ETag"), rec.Body.Len())
		}
	})

	t.Run("should still answer 304 to a handler that tags its own gzipped body", func(t *testing.T) {
		rec := serve(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Content-Encoding", "gzip")
			w.Header().Set("ETag", `"app-272-gzip"`)
			http.ServeContent(w, r, "app.js", time.Time{}, bytes.NewReader(make([]byte, 1336)))
		}, "Accept-Encoding", "gzip", "If-None-Match", `"app-272-gzip"`)
		if rec.Code != http.StatusNotModified || rec.Header().Get("ETag") != `"app-272-gzip"` {
			t.Fatalf("%d, ETag %q", rec.Code, rec.Header().Get("ETag"))
		}
	})

	t.Run("should not take the gzip tag for the identity body when the client no longer takes gzip", func(t *testing.T) {
		rec := serve(stubETag, "If-None-Match", `"page-7-gzip"`)
		if rec.Code != http.StatusOK || rec.Header().Get("ETag") != `"page-7"` {
			t.Fatalf("%d, ETag %q", rec.Code, rec.Header().Get("ETag"))
		}
	})

	t.Run("should send a 304 the Vary its 200 sends, to a client that takes gzip and one that doesn't", func(t *testing.T) {
		handler := func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("ETag", `"page-7"`)
			w.Header().Set("Content-Type", "application/json")
			if slices.Contains(strings.Split(strings.ReplaceAll(r.Header.Get("If-None-Match"), " ", ""), ","), `"page-7"`) {
				w.WriteHeader(http.StatusNotModified)

				return
			}
			jsonOf(4096)(w, r)
		}
		for _, accept := range []string{"gzip", ""} {
			first := serve(handler, "Accept-Encoding", accept)
			again := serve(handler, "Accept-Encoding", accept, "If-None-Match", first.Header().Get("ETag"))
			if again.Code != http.StatusNotModified || first.Header().Get("Vary") != "Accept-Encoding" || again.Header().Get("Vary") != "Accept-Encoding" {
				t.Errorf("Accept-Encoding %q: 200 Vary %q, %d Vary %q", accept, first.Header().Get("Vary"), again.Code, again.Header().Get("Vary"))
			}
		}
	})

	t.Run("should say Vary once on every 304, whatever its type and encoding", func(t *testing.T) {
		for name, header := range map[string][]string{
			"no type":        nil,
			"a PNG":          {"Content-Type", "image/png"},
			"precompressed":  {"Content-Type", "text/javascript; charset=utf-8", "Content-Encoding", "gzip"},
			"already varied": {"Content-Type", "application/json", "Vary", "Accept-Encoding"},
		} {
			rec := serve(func(w http.ResponseWriter, _ *http.Request) {
				for i := 0; i+1 < len(header); i += 2 {
					w.Header().Set(header[i], header[i+1])
				}
				w.WriteHeader(http.StatusNotModified)
			}, "Accept-Encoding", "gzip", "If-None-Match", `"page-7"`)
			if rec.Code != http.StatusNotModified || !slices.Equal(rec.Header().Values("Vary"), []string{"Accept-Encoding"}) {
				t.Errorf("%s: %d, Vary %q", name, rec.Code, rec.Header().Values("Vary"))
			}
		}
	})

	t.Run("should keep the handler's Vary, and add Accept-Encoding to it once, where the answer varies", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			status int
			n      int
			accept string
		}{
			{"a large gzipped 200", http.StatusOK, 4096, "gzip"},
			{"a large identity 200", http.StatusOK, 4096, ""},
			{"a small 200", http.StatusOK, MinLength - 1, "gzip"},
			{"a 304", http.StatusNotModified, 0, "gzip"},
		} {
			for preset, want := range map[string][]string{
				"Origin":          {"Origin", "Accept-Encoding"},
				"Accept-Encoding": {"Accept-Encoding"},
				"*":               {"*"},
			} {
				if c.n == MinLength-1 && preset == "Origin" {
					want = []string{"Origin"}
				}
				rec := serve(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Vary", preset)
					if c.status == http.StatusNotModified {
						w.WriteHeader(c.status)

						return
					}
					jsonOf(c.n)(w, r)
				}, "Accept-Encoding", c.accept)
				if rec.Code != c.status || !slices.Equal(rec.Header().Values("Vary"), want) {
					t.Errorf("%s with Vary %q: %d, Vary %q, want %q", c.name, preset, rec.Code, rec.Header().Values("Vary"), want)
				}
			}
		}
	})

	t.Run("should compress a 5 MiB body as it streams, whole", func(t *testing.T) {
		body := strings.Repeat(`{"name":"example123","count":12,"note":"none"},`, 5<<20/48)
		rec := serve(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			for chunk := range strings.SplitSeq(body, ",") {
				_, _ = io.WriteString(w, chunk+",")
			}
		}, "Accept-Encoding", "gzip, deflate, br, zstd")
		got := gunzip(t, rec.Body.Bytes())
		if len(got) < len(body) || rec.Body.Len() >= len(body)/10 {
			t.Fatalf("%d bytes back from %d sent, %d on the wire", len(got), len(body), rec.Body.Len())
		}
	})

	t.Run("should send a 204 and a body-less 200 unchanged", func(t *testing.T) {
		rec := serve(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }, "Accept-Encoding", "gzip")
		if rec.Code != http.StatusNoContent || rec.Header().Get("Content-Encoding") != "" {
			t.Fatalf("a 204: %d, encoding %q", rec.Code, rec.Header().Get("Content-Encoding"))
		}
		rec = serve(func(w http.ResponseWriter, _ *http.Request) { w.Header().Set("Content-Type", "application/json") }, "Accept-Encoding", "gzip")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Encoding") != "" || rec.Body.Len() != 0 {
			t.Fatalf("an empty 200: %d, encoding %q, %d bytes", rec.Code, rec.Header().Get("Content-Encoding"), rec.Body.Len())
		}
	})
}
