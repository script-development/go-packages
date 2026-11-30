package fetcher

import "net/http"

var _ = &http.Client{} // want `an http.Client without a Timeout`
