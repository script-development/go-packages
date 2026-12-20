package validation

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

type LedgerUpload struct {
	Receipt Field[Upload] `json:"receipt" rules:"nullable|max:3072"`
	Scan    Field[Upload] `json:"scan" rules:"nullable|max:2048"`
}

// TestLedgerUploadRows holds each row of ledger-uploads.json, recorded through PHP's own server
// with upload_max_filesize=3M, to Laravel's answer, with MaxUploadBytes at 3 MiB.
func TestLedgerUploadRows(t *testing.T) {
	t.Parallel()

	f := loadRecorded(t, "ledger-uploads.json", "0")
	if got := f.RecordedWith["upload_max_filesize"]; got != "3M" {
		t.Fatalf("ledger-uploads.json was recorded with upload_max_filesize %q, not \"3M\"", got)
	}
	d := MustNewWith[LedgerUpload](Policy{MaxBytes: noBound}, Options{Forms: true, MaxUploadBytes: 3 << 20})
	for _, r := range f.Rows {
		t.Run(r.Name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, r.Path, bytes.NewReader(r.body(t)))
			req.Header.Set("Content-Type", *r.ContentType)
			rec := httptest.NewRecorder()
			in, refusal := d.Decode(req)
			switch u, ok := in.Receipt.Get(); {
			case refusal != nil:
				refusal.Write(rec)
			case ok && u.Uploaded:
				s := sha256.Sum256(u.Bytes)
				_, _ = rec.WriteString(`{"file":{"name":"` + hex.EncodeToString([]byte(u.Name)) + `","uploaded":true,"size":` +
					strconv.FormatInt(u.Size, 10) + `,"sha256":"` + hex.EncodeToString(s[:]) + `"}}`)
			default:
				_, _ = rec.WriteString(`{"file":null}`)
			}
			if rec.Code != r.Status || rec.Body.String() != r.Response {
				t.Errorf("got %d %s\nLaravel %d %s", rec.Code, clip(rec.Body.String()), r.Status, clip(r.Response))
			}
		})
	}
}
