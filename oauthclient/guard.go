package oauthclient

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"sync"
	"time"
)

const (
	maxTTL            = 60 * time.Second
	maxToken          = 4096
	defaultMaxEntries = 10_000
)

type GuardOptions struct {
	// Timeout is 2 s unless set above zero.
	Timeout time.Duration
	// TTL is how long a granted token is cached, at most 60 s. Zero or less caches nothing.
	TTL time.Duration
	// MaxEntries is 10 000 unless set above zero.
	MaxEntries int
}

var (
	ErrRefused     = errors.New("oauthclient: the bearer token is refused")
	ErrUnavailable = errors.New("oauthclient: the authorization server could not vouch for the bearer token")
)

// Guard authenticates a request by its bearer token at the server's /api/user. Unlike StillGrants it
// fails closed: no answer but a 200 carrying a user lets a request through. It is safe for concurrent use.
type Guard struct {
	client     *Client
	http       *http.Client
	ttl        time.Duration
	maxEntries int
	now        func() time.Time

	mu       sync.Mutex
	asks     uint64
	cache    map[[sha256.Size]byte]entry
	sweeping bool
	floor    uint64
}

type entry struct {
	user    User
	refused bool
	asked   time.Time
	seq     uint64
}

func (c *Client) Guard(o GuardOptions) (*Guard, error) {
	timeout := o.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	ttl := min(o.TTL, maxTTL)
	maxEntries := o.MaxEntries
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}

	return &Guard{
		client: c,
		http: &http.Client{Timeout: timeout, Transport: sendOnce{}, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		ttl:        ttl,
		maxEntries: maxEntries,
		cache:      map[[sha256.Size]byte]entry{},
		now:        time.Now,
	}, nil
}

// Check asks the server who a bearer token belongs to. It returns ErrRefused for a token the server
// refuses or that isn't well formed, and ErrUnavailable for any other answer or none.
func (g *Guard) Check(ctx context.Context, token string) (User, error) {
	if !wellFormed(token) {
		g.log("malformed", token, 0)

		return User{}, ErrRefused
	}
	key := sha256.Sum256([]byte(token))
	if user, ok := g.cached(key); ok {
		g.log("cached", token, 0)

		return user, nil
	}

	seq, asked := g.begin()
	user, outcome, status := g.ask(ctx, token)
	g.log(outcome, token, status)
	switch outcome {
	case "granted":
		g.store(key, entry{user: user, asked: asked, seq: seq})

		return user, nil
	case "refused":
		g.store(key, entry{refused: true, asked: asked, seq: seq})

		return User{}, ErrRefused
	}

	return User{}, ErrUnavailable
}

func wellFormed(token string) bool {
	if token == "" || len(token) > maxToken {
		return false
	}
	for i := range len(token) {
		if token[i] < 0x21 || token[i] > 0x7e {
			return false
		}
	}

	return true
}

func (g *Guard) log(outcome, token string, status int) {
	args := []any{"outcome", outcome}
	if token != "" {
		args = append(args, "token", Fingerprint(token))
	}
	if status != 0 {
		args = append(args, "status", status)
	}
	g.client.logger.Info("bearer check", args...)
}

func (g *Guard) ask(ctx context.Context, token string) (User, string, int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.client.url+"/api/user", nil)
	if err != nil {
		return User{}, "unavailable:request", 0
	}
	req.Header.Set("Authorization", "Bearer "+token)
	// Without it Passport answers a refused token with a redirect to its login page.
	req.Header.Set("Accept", "application/json")

	res, err := g.http.Do(req)
	if err != nil {
		var netErr interface{ Timeout() bool }
		switch {
		case errors.As(err, &netErr) && netErr.Timeout(), errors.Is(err, context.DeadlineExceeded):
			return User{}, "unavailable:timeout", 0
		case errors.Is(err, context.Canceled):
			return User{}, "unavailable:cancelled", 0
		}

		return User{}, "unavailable:refused", 0
	}
	defer res.Body.Close()
	body, err := readAnswer(res.Body)

	switch status := res.StatusCode; {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return User{}, "refused", status
	case status >= 300 && status <= 399:
		return User{}, "unavailable:redirect", status
	case status != http.StatusOK:
		return User{}, "unavailable:status", status
	}
	if err != nil {
		return User{}, "unavailable:malformed", http.StatusOK
	}
	answer, whole, err := object(body)
	if err != nil || !whole {
		return User{}, "unavailable:malformed", http.StatusOK
	}
	user, ok := userFrom(answer)
	if !ok {
		return User{}, "unavailable:malformed", http.StatusOK
	}

	return user, "granted", http.StatusOK
}

func (g *Guard) cached(key [sha256.Size]byte) (User, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	e, ok := g.cache[key]
	if !ok {
		return User{}, false
	}
	if !time.Now().Before(e.asked.Add(g.ttl)) {
		delete(g.cache, key)

		return User{}, false
	}

	return e.user, !e.refused
}

// begin numbers an ask and reads its send time in one locked step, so a later ask is never sent
// earlier. store's bound on how long a refusal is kept rests on that.
func (g *Guard) begin() (uint64, time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.asks++

	return g.asks, g.now()
}

// An entry's age counts from when its request was sent, never later than the server's answer.
// Answers can land out of order, so the ask's sequence number, not a clock, says which is later. A
// refusal is kept, never served, until its own send time plus the TTL: every earlier ask was sent no
// later, so its grant can no longer be stored by then and can't land after the refusal and undo it. An answer a full cache can't keep raises the floor
// below which no grant is stored.
func (g *Guard) store(key [sha256.Size]byte, e entry) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !time.Now().Before(e.asked.Add(g.ttl)) {
		return
	}
	old, ok := g.cache[key]
	switch {
	case !e.refused && e.seq < g.floor:
		return
	case ok && e.seq < old.seq:
		return
	case !ok && len(g.cache) >= g.maxEntries:
		g.floor = max(g.floor, e.seq)

		return
	}
	g.cache[key] = e
	if !g.sweeping {
		g.sweeping = true
		time.AfterFunc(g.ttl, g.sweep)
	}
}

func (g *Guard) sweep() {
	g.mu.Lock()
	defer g.mu.Unlock()

	now := time.Now()
	for k, e := range g.cache {
		if !now.Before(e.asked.Add(g.ttl)) {
			delete(g.cache, k)
		}
	}
	if len(g.cache) == 0 {
		g.sweeping = false

		return
	}
	time.AfterFunc(g.ttl, g.sweep)
}
