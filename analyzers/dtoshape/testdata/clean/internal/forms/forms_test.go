package forms

import (
	"net/http"
	"testing"
)

type probe struct{ Seen any }

func TestUpload(t *testing.T) { _ = http.MethodPost; _ = probe{} }
