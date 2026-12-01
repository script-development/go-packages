// Package throttle limits requests per minute as Laravel's throttle:N,1 middleware does, in memory,
// for one process.
//
// A Limiter keeps one counter per client: the signed-in user's id, else the client IP. The route is
// not part of it, so every route a Limiter guards shares the client's counter, and each compares it
// with its own limit. A window starts at a client's first counted request and ends at that request's
// whole second plus a minute, as Laravel's file and database cache stores end it. A refused request
// isn't counted.
package throttle

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const window = time.Minute

// tooMany is the body Laravel's exception handler renders for a ThrottleRequestsException asked for
// as JSON.
const tooMany = "{\n    \"message\": \"Too Many Attempts.\"\n}"

type Options struct {
	// User returns the signed-in user's id, and false for a guest. Nil makes every request a guest.
	User func(*http.Request) (id string, ok bool)
	// ClientIP returns the client's address, as the app's trusted proxy reports it.
	ClientIP func(*http.Request) string
}

// Limiter is safe for concurrent use. Its counters expire on a timer of their own, which stops when
// the context given to New is done.
type Limiter struct {
	user     func(*http.Request) (string, bool)
	clientIP func(*http.Request) string
	now      func() time.Time

	mu        sync.Mutex
	cur, prev map[key]*count
	rotated   time.Time
}

type key struct {
	signedIn bool
	id       string
}

type count struct {
	end  time.Time
	hits int
}

func New(ctx context.Context, opts Options) (*Limiter, error) {
	if opts.ClientIP == nil {
		return nil, errors.New("throttle: Options.ClientIP is required")
	}
	l := newLimiter(opts, time.Now)
	go l.expire(ctx, window)

	return l, nil
}

func newLimiter(opts Options, now func() time.Time) *Limiter {
	return &Limiter{
		user:     opts.User,
		clientIP: opts.ClientIP,
		now:      now,
		cur:      map[key]*count{},
		prev:     map[key]*count{},
		rotated:  now(),
	}
}

func (l *Limiter) expire(ctx context.Context, every time.Duration) {
	t := time.NewTimer(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.mu.Lock()
			l.rotate()
			l.mu.Unlock()
			t.Reset(every)
		}
	}
}

// rotate drops only windows that have ended: each in prev was made before the previous
// rotation, at least a window ago, and a window ends within a window of its start.
func (l *Limiter) rotate() {
	now := l.now()
	if now.Sub(l.rotated) < window {
		return
	}
	l.prev, l.cur, l.rotated = l.cur, map[key]*count{}, now
}

// PerMinute guards a route with a limit of n requests a minute, as throttle:n,1 does. It panics when
// n is below 1.
func (l *Limiter) PerMinute(n int) func(http.Handler) http.Handler {
	if n < 1 {
		panic(fmt.Sprintf("throttle: PerMinute(%d): the limit must be at least 1", n))
	}
	limit := strconv.Itoa(n)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			remaining, wait, now := l.hit(l.keyOf(r), n)
			h := w.Header()
			h.Set("X-RateLimit-Limit", limit)
			h.Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
			if wait > 0 {
				retryAfter := int64((wait + time.Second - 1) / time.Second)
				h.Set("Retry-After", strconv.FormatInt(retryAfter, 10))
				h.Set("X-RateLimit-Reset", strconv.FormatInt(now.Unix()+retryAfter, 10))
				h.Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(tooMany))

				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (l *Limiter) keyOf(r *http.Request) key {
	if l.user != nil {
		if id, ok := l.user(r); ok {
			return key{signedIn: true, id: id}
		}
	}

	return key{id: l.clientIP(r)}
}

// hit counts a request against limit n, unless the window already holds n. It returns the requests
// left, and when it refused, how long until the window ends.
func (l *Limiter) hit(k key, n int) (remaining int, wait time.Duration, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now = l.now()
	c := l.cur[k]
	if c == nil {
		c = l.prev[k]
	}
	if c == nil || !now.Before(c.end) {
		c = &count{end: now.Add(window - time.Duration(now.Nanosecond()))}
		l.cur[k] = c
	}
	if c.hits >= n {
		return 0, c.end.Sub(now), now
	}
	c.hits++

	return n - c.hits, 0, now
}
