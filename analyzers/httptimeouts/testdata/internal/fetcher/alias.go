package fetcher

import nethttp "net/http"

var _ = nethttp.Client{} // want `an http.Client without a Timeout`

type client = nethttp.Client

var _ = client{} // want `an http.Client without a Timeout`
