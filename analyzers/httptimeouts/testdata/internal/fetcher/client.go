package fetcher

import (
	"net/http"
	"time"
)

type holder struct {
	zero    http.Client // want `a struct holds a zero http.Client, which has no Timeout`
	pointed *http.Client
}

var (
	_    = &http.Client{Timeout: time.Second}
	_    = holder{pointed: &http.Client{Timeout: time.Second}}
	_    = &http.Client{}        // want `an http.Client without a Timeout`
	_    = http.Client{Jar: nil} // want `an http.Client without a Timeout`
	_    = new(http.Client)      // want `new\(http.Client\) has no Timeout`
	set  = http.Client{Timeout: time.Second}
	_, _ = http.Get("http://example.test")           // want `http.Get uses the default client, which has no timeout`
	_, _ = http.Post("http://example.test", "", nil) // want `http.Post uses the default client`
	_, _ = http.Head("http://example.test")          // want `http.Head uses the default client`
	_, _ = http.PostForm("http://example.test", nil) // want `http.PostForm uses the default client`
	_    = http.DefaultClient                        // want `http.DefaultClient uses the default client`
	_, _ = set.Get("http://example.test")
	_    = []http.Client{{Timeout: time.Second}, {}} // want `an http.Client without a Timeout`
	_    = http.Client{nil, nil, nil, 0}             // want `an http.Client with a Timeout that isn.t positive`
	_    = http.Client{nil, nil, nil, time.Minute}
)

var zero http.Client // want `a zero http.Client has no Timeout`

var typed http.Client = http.Client{Timeout: time.Second}

func local() {
	var c http.Client // want `a zero http.Client has no Timeout`
	_ = c
}
