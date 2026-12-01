package fetcher

import (
	"net/http"
	"time"
)

type (
	pool    [2]http.Client
	grid    [2][2]http.Client
	aliased = http.Client
	spares  = [3]aliased
	own     http.Client
	Client  struct{ Name string }
)

var clients [1]http.Client // want `a zero http.Client has no Timeout`

var (
	_, _       = clients[0].Get("http://example.test")
	viaAlias   [1]aliased // want `a zero http.Client has no Timeout`
	_, _       = viaAlias[0].Get("http://example.test")
	pooled     pool   // want `a zero http.Client has no Timeout`
	gridded    grid   // want `a zero http.Client has no Timeout`
	spared     spares // want `a zero http.Client has no Timeout`
	owned      own    // want `a zero http.Client has no Timeout`
	none       [0]http.Client
	_          = new([2]http.Client) // want `a zero http.Client has no Timeout`
	_          = new(pool)           // want `a zero http.Client has no Timeout`
	_          = new(own)            // want `new\(http.Client\) has no Timeout`
	safe       = [1]http.Client{{Timeout: time.Second}}
	_          = new(safe)
	_          = new([1]http.Client{{Timeout: time.Second}})
	_          = new(pool{{Timeout: time.Second}, {Timeout: time.Minute}})
	_          = new(http.Client{Timeout: time.Second})
	_          = new([1]http.Client{})                                  // want `a zero http.Client has no Timeout`
	_          = new(http.Client{})                                     // want `an http.Client without a Timeout`
	_          = [2]http.Client{{Timeout: time.Second}}                 // want `a zero http.Client has no Timeout`
	_          = [...]http.Client{1: {Timeout: time.Second}}            // want `a zero http.Client has no Timeout`
	_          = []http.Client{2: {Timeout: time.Second}}               // want `a zero http.Client has no Timeout`
	_          = pool{}                                                 // want `a zero http.Client has no Timeout`
	_          = grid{{{Timeout: time.Second}, {Timeout: time.Second}}} // want `a zero http.Client has no Timeout`
	_          = map[string][2]http.Client{"spare": {}}                 // want `a zero http.Client has no Timeout`
	_          = own{}                                                  // want `an http.Client without a Timeout`
	_          = own{Timeout: time.Second}
	_          = [2]http.Client{{Timeout: time.Second}, {Timeout: time.Minute}}
	_          = []http.Client{1: {Timeout: time.Second}, 0: {Timeout: time.Minute}}
	_          = [0]http.Client{}
	_, _, _, _ = pooled, gridded, spared, owned
	_          = none
)

type rack struct {
	spare   [2]http.Client // want `a struct holds a zero http.Client, which has no Timeout`
	copied  own            // want `a struct holds a zero http.Client, which has no Timeout`
	slots   []http.Client
	pointed [2]*http.Client
}

func made(n int) {
	clients := make([]http.Client, 1) // want `a zero http.Client has no Timeout`
	_, _ = clients[0].Get("http://example.test")

	_ = make([]aliased, n)        // want `a zero http.Client has no Timeout`
	_ = make([]http.Client, 0, n) // want `a zero http.Client has no Timeout`
	_ = make([]http.Client, 0)
	_ = make([]http.Client, 0, 0)
}

func pointers() {
	var held [1]*http.Client
	_ = held
	_ = make([]*http.Client, 1)
	_ = new([1]*http.Client)
	_ = []*http.Client{nil}
	_ = [2]*http.Client{}
	_ = []*http.Client{1: nil}
	_ = http.Cookie{Name: "crumb"}
	_ = struct{}{}
	_ = Client{Name: "orchard"}
	_ = make(map[string]http.Client, 4)
	_ = make(chan http.Client, 1)
	var nilSlice []http.Client
	_ = nilSlice
	_ = rack{}
}
