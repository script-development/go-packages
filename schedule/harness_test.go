package schedule

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// zoneData pins the zones the tests read, taken from Go 1.27.4's lib/time/zoneinfo.zip (tzdata 2026c),
// so no answer depends on the zone data of the machine running them.
var zoneData = map[string]string{
	"America/New_York":    "d7f2206b3a45989fc9ad63d558922532fa7352280d5f87176bf1db79cb1d1fa9",
	"America/Santiago":    "fd006953c2b442a2e1e66db2a967dd932a4824390f01cddd9c801ce63450c715",
	"Australia/Lord_Howe": "f368bd25659c0293d02bb79ec7dac7d5b73a92dffafce14b4dd2ffb8ba11aada",
	"Europe/Amsterdam":    "eba0b2d6931b245ba828067c1a43333c2759d0300535b8aae5cbf47e95efe1c5",
	"Pacific/Apia":        "dc70c47c80ab2c87a1ab754bab8febfc38508059e249dfe55e73a3759808ea14",
}

func zone(t testing.TB, name string) *time.Location {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "zoneinfo", filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	loc, err := time.LoadLocationFromTZData(name, data)
	if err != nil {
		t.Fatal(err)
	}

	return loc
}

func TestZoneData(t *testing.T) {
	t.Run("should hold exactly the pinned zones, byte for byte", func(t *testing.T) {
		seen := map[string]bool{}
		root := filepath.Join("testdata", "zoneinfo")
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			name, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			name = filepath.ToSlash(name)
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			if want, ok := zoneData[name]; !ok || hex.EncodeToString(sum[:]) != want {
				t.Errorf("%s: sha256 %x, want %q", name, sum, want)
			}
			seen[name] = true

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(seen) != len(zoneData) {
			t.Errorf("found %d zones, want %d", len(seen), len(zoneData))
		}
	})
}

var errLost = errors.New("ownership lost")

// memStore's die ends a job's ownership as its holder dying would: that holder can then neither read
// nor record, and its Lost is closed.
type memStore struct {
	mu         sync.Mutex
	owner      map[string]*memHold
	last       map[string]time.Time
	tokens     map[string]int64
	acquires   int
	failRecord int
}

type memHold struct {
	s     *memStore
	job   string
	token int64
	lost  chan struct{}
}

func newMemStore() *memStore {
	return &memStore{owner: map[string]*memHold{}, last: map[string]time.Time{}, tokens: map[string]int64{}}
}

func (s *memStore) Acquire(_ context.Context, job string) (Hold, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acquires++
	if s.owner[job] != nil {
		return nil, false, nil
	}
	s.tokens[job]++
	h := &memHold{s: s, job: job, token: s.tokens[job], lost: make(chan struct{})}
	s.owner[job] = h

	return h, true, nil
}

func (s *memStore) die(job string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h := s.owner[job]; h != nil {
		close(h.lost)
		delete(s.owner, job)
	}
}

func (s *memStore) held(job string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.owner[job] != nil
}

func (s *memStore) lastOf(job string) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.last[job]
}

func (s *memStore) setLast(job string, slot time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.last[job] = slot
}

func (s *memStore) acquired() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.acquires
}

func (h *memHold) Token() int64 { return h.token }

func (h *memHold) Lost() <-chan struct{} { return h.lost }

func (h *memHold) LastSuccess(context.Context) (time.Time, bool, error) {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if h.s.owner[h.job] != h {
		return time.Time{}, false, errLost
	}
	last, ok := h.s.last[h.job]

	return last, ok, nil
}

func (h *memHold) RecordSuccess(_ context.Context, slot time.Time) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if h.s.owner[h.job] != h {
		return errLost
	}
	if h.s.failRecord > 0 {
		h.s.failRecord--
		return errors.New("write failed")
	}
	h.s.last[h.job] = slot

	return nil
}

func (h *memHold) Release(context.Context) error {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	if h.s.owner[h.job] == h {
		delete(h.s.owner, h.job)
	}

	return nil
}

type entry struct {
	at    time.Time
	level slog.Level
	msg   string
	attrs map[string]slog.Value
}

// sink keeps every record, stamped with the test's clock.
type sink struct {
	mu      sync.Mutex
	now     func() time.Time
	entries []entry
}

func (s *sink) Enabled(context.Context, slog.Level) bool { return true }

func (s *sink) Handle(_ context.Context, r slog.Record) error {
	e := entry{at: s.now(), level: r.Level, msg: r.Message, attrs: map[string]slog.Value{}}
	r.Attrs(func(a slog.Attr) bool {
		e.attrs[a.Key] = a.Value.Resolve()
		return true
	})
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = append(s.entries, e)

	return nil
}

func (s *sink) WithAttrs([]slog.Attr) slog.Handler { return s }

func (s *sink) WithGroup(string) slog.Handler { return s }

func (s *sink) find(msg string, pairs ...string) []entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []entry
next:
	for _, e := range s.entries {
		if e.msg != msg {
			continue
		}
		for i := 0; i < len(pairs); i += 2 {
			if v, ok := e.attrs[pairs[i]]; !ok || v.String() != pairs[i+1] {
				continue next
			}
		}
		found = append(found, e)
	}

	return found
}

// rig is one test's world: a fake wall clock starting at a chosen instant, a store and a log. It
// must be built inside a synctest bubble, whose fake time drives every timer.
type rig struct {
	t     *testing.T
	now   func() time.Time
	step  *atomic.Int64
	store *memStore
	logs  *sink
}

func newRig(t *testing.T, at time.Time) *rig {
	start := time.Now()
	step := new(atomic.Int64)
	now := func() time.Time { return at.Add(time.Since(start) + time.Duration(step.Load())) }

	return &rig{t: t, now: now, step: step, store: newMemStore(), logs: &sink{now: now}}
}

func (g *rig) runner(jobs ...Job) *Runner {
	g.t.Helper()
	r, err := New(Options{Store: g.store, Logger: slog.New(g.logs), Now: g.now}, jobs...)
	if err != nil {
		g.t.Fatal(err)
	}

	return r
}

func (g *rig) start(jobs ...Job) *Runner {
	g.t.Helper()
	r := g.runner(jobs...)
	if err := r.Start(); err != nil {
		g.t.Fatal(err)
	}
	synctest.Wait()

	return r
}

func (g *rig) stop(r *Runner) {
	g.t.Helper()
	if err := r.Stop(context.Background()); err != nil {
		g.t.Fatal(err)
	}
}

func (g *rig) until(at time.Time) {
	time.Sleep(at.Sub(g.now()))
	synctest.Wait()
}

type ledger struct {
	mu    sync.Mutex
	slots []time.Time
	at    []time.Time
}

func (l *ledger) add(slot, at time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.slots = append(l.slots, slot)
	l.at = append(l.at, at)
}

func (l *ledger) ran() []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]time.Time(nil), l.slots...)
}

func (l *ledger) times() []time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()

	return append([]time.Time(nil), l.at...)
}

func sameInstants(t *testing.T, what string, got []time.Time, want ...time.Time) {
	t.Helper()
	ok := len(got) == len(want)
	for i := 0; ok && i < len(got); i++ {
		ok = got[i].Equal(want[i])
	}
	if !ok {
		t.Errorf("%s: got %v, want %v", what, got, want)
	}
}
