package fetcher

import (
	"net/http"
	"time"
)

type courier struct {
	inner http.Client // want `a struct holds a zero http.Client, which has no Timeout`
}

type (
	relay  struct{ http.Client } // want `a struct holds a zero http.Client, which has no Timeout`
	runner struct{ *http.Client }
)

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
	c.Timeout = 0                   // want `an http.Client Timeout set to a value that isn.t positive`
	c.Timeout, c.Jar = unknown, nil // want `an http.Client Timeout set to a value that isn.t positive`
	(c.Timeout) = -time.Second      // want `an http.Client Timeout set to a value that isn.t positive`
	c.Timeout -= -time.Second
	_, c.Timeout = pair()
	_ = c

	o := &own{Timeout: time.Second}
	o.Timeout = 0 // want `an http.Client Timeout set to a value that isn.t positive`
	a := &aliased{Timeout: time.Second}
	a.Timeout = 0 // want `an http.Client Timeout set to a value that isn.t positive`
	r := &relay{http.Client{Timeout: time.Second}}
	r.Timeout = 0 // want `an http.Client Timeout set to a value that isn.t positive`
	p := runner{&http.Client{Timeout: time.Second}}
	p.Timeout = 0 // want `an http.Client Timeout set to a value that isn.t positive`
	p.Timeout = d

	var held struct{ Timeout time.Duration }
	held.Timeout = 0
	_ = held
	crumb := &http.Cookie{}
	crumb.MaxAge = -1
	http.DefaultClient = &http.Client{Timeout: time.Second} // want `http.DefaultClient uses the default client`
}

func pair() (string, time.Duration) { return "slow", time.Second }
