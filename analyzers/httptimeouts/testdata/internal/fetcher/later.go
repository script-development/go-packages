package fetcher

import (
	"net/http"
	"time"
)

type courier struct {
	inner http.Client // want `a struct holds a zero http.Client, which has no Timeout`
}

var _ = courier{inner: http.Client{}} // want `an http.Client without a Timeout`

func setLater(d time.Duration, slow bool) {
	later := &http.Client{} // want `an http.Client without a Timeout`
	later.Timeout = d

	maybe := &http.Client{} // want `an http.Client without a Timeout`
	if slow {
		maybe.Timeout = time.Minute
	}

	var zeroed http.Client // want `a zero http.Client has no Timeout`
	zeroed.Timeout = d

	built := new(http.Client) // want `new\(http.Client\) has no Timeout`
	built.Timeout = time.Second

	_, _, _, _ = later, maybe, zeroed, built
}

func setAgain(d time.Duration) {
	c := &http.Client{Timeout: time.Second}
	c.Timeout = d
	c.Timeout = time.Minute
	_ = c
}
