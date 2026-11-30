package fetcher

import (
	"net/http"
	"time"
)

const unknown = 0

var (
	_ = &http.Client{Timeout: 0}                         // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: -1}                        // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: 0 * time.Second}           // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: time.Duration(0)}          // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: -(2 * time.Minute)}        // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: time.Second - time.Second} // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: unknown}                   // want `an http.Client with a Timeout that isn.t positive`
	_ = &http.Client{Timeout: 5 * time.Second}
	_ = &http.Client{Timeout: time.Hour - time.Minute}
	_ = &http.Client{Timeout: wait()}
)

func wait() time.Duration { return time.Second }
