// Package schedule runs an app's daily and weekly jobs inside its binary, each run serving one
// wall-clock slot.
package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"
)

type Job struct {
	Name string
	At   Spec
	// Run gets its slot and its acquisition's fencing token. Its effects must be idempotent per slot, as
	// a run whose success can't be recorded runs again. One that ignores its ctx after a lost ownership
	// can overlap its successor, and only writes conditional on the token keep that from doubling them.
	Run func(ctx context.Context, slot time.Time, token int64) error
}

type Options struct {
	Store  Store
	Logger *slog.Logger
	Now    func() time.Time
}

var (
	ErrHeld    = errors.New("schedule: another holder owns the job")
	ErrRunning = errors.New("schedule: the job is already running")
	ErrStopped = errors.New("schedule: the runner is stopped")
)

const (
	// maxWait bounds every sleep, so a step of the wall clock or a suspend delays a slot by at most this.
	maxWait    = time.Minute
	firstRetry = time.Minute
	maxRetry   = time.Hour
	maxCounted = 1000
)

type Runner struct {
	store  Store
	logger *slog.Logger
	now    func() time.Time
	jobs   []*job
	byName map[string]*job

	ctx    context.Context
	cancel context.CancelFunc
	quit   chan struct{}
	loops  sync.WaitGroup
	runs   sync.WaitGroup

	mu      sync.Mutex
	started bool
	stopped bool
}

type job struct {
	Job
	wake chan struct{}

	// Guarded by Runner.mu.
	running     bool
	runningSlot time.Time
	result      *result
}

type outcome int

const (
	succeeded outcome = iota
	failed
	held
	done
)

type result struct {
	outcome outcome
	slot    time.Time
	last    time.Time
	err     error
}

func New(o Options, jobs ...Job) (*Runner, error) {
	if o.Store == nil {
		return nil, errors.New("schedule: no store")
	}
	logger := o.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	now := o.Now
	if now == nil {
		now = time.Now
	}

	r := &Runner{store: o.Store, logger: logger, now: now, byName: map[string]*job{}, quit: make(chan struct{})}
	for _, j := range jobs {
		switch {
		case j.Name == "":
			return nil, errors.New("schedule: a job has no name")
		case r.byName[j.Name] != nil:
			return nil, fmt.Errorf("schedule: job %q is declared twice", j.Name)
		case j.Run == nil:
			return nil, fmt.Errorf("schedule: job %q has no Run", j.Name)
		}
		if err := j.At.check(); err != nil {
			return nil, fmt.Errorf("schedule: job %q: %w", j.Name, err)
		}
		jj := &job{Job: j, wake: make(chan struct{}, 1)}
		r.jobs = append(r.jobs, jj)
		r.byName[j.Name] = jj
	}
	r.ctx, r.cancel = context.WithCancel(context.Background())

	return r, nil
}

func (r *Runner) Start() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return ErrStopped
	}
	if r.started {
		return errors.New("schedule: the runner is already started")
	}
	r.started = true
	r.loops.Add(len(r.jobs))
	for _, j := range r.jobs {
		go r.loop(j)
	}

	return nil
}

func (r *Runner) RunNow(ctx context.Context, name string) error {
	j := r.byName[name]
	if j == nil {
		return fmt.Errorf("schedule: no job %q", name)
	}
	now := r.now()
	slot := j.At.latest(now)
	if running, err := r.begin(j, slot); err != nil {
		if errors.Is(err, ErrRunning) {
			r.skipRunning(j, slot, running, now)
		}
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(r.ctx, cancel)()

	res := r.run(ctx, j, slot)
	switch res.outcome {
	case held:
		return ErrHeld
	case failed:
		return res.err
	}

	return nil
}

// Stop starts no run after it is called, and waits for the running ones until ctx ends. Then it
// cancels their context and returns ctx's error, while they may still be finishing.
func (r *Runner) Stop(ctx context.Context) error {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		close(r.quit)
	}
	r.mu.Unlock()

	idle := make(chan struct{})
	go func() {
		r.loops.Wait()
		r.runs.Wait()
		close(idle)
	}()
	select {
	case <-idle:
		r.cancel()
		return nil
	case <-ctx.Done():
		r.cancel()
		return ctx.Err()
	}
}

func (r *Runner) loop(j *job) {
	defer r.loops.Done()

	var (
		known     time.Time // the latest slot known to have succeeded
		delayed   time.Time // the slot notBefore holds back
		notBefore time.Time
		backoff   time.Duration
		reported  time.Time
	)
	for {
		now := r.now()
		if res := r.take(j); res != nil {
			switch res.outcome {
			case succeeded:
				known = later(known, res.slot)
			case done:
				known = later(known, res.last)
			case held:
				delayed, notBefore = res.slot, now.Add(maxWait)
			case failed:
				backoff = min(max(2*backoff, firstRetry), maxRetry)
				delayed, notBefore = res.slot, now.Add(backoff)
			}
		}

		slot := j.At.latest(now)
		if slot.After(delayed) {
			notBefore, backoff = time.Time{}, 0
		}
		if slot.After(known) && !now.Before(notBefore) {
			running, err := r.begin(j, slot)
			switch {
			case err == nil:
				go r.run(r.ctx, j, slot)
			case errors.Is(err, ErrStopped):
				return
			case slot.After(running) && slot.After(reported):
				reported = slot
				r.skipRunning(j, slot, running, now)
			}
		}

		wait := min(j.At.next(now).Sub(now), maxWait)
		if notBefore.After(now) {
			wait = min(wait, notBefore.Sub(now))
		}
		timer := time.NewTimer(wait)
		select {
		case <-r.quit:
			timer.Stop()
			return
		case <-j.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}

	return a
}

func (r *Runner) begin(j *job, slot time.Time) (running time.Time, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return time.Time{}, ErrStopped
	}
	if j.running {
		return j.runningSlot, ErrRunning
	}
	j.running, j.runningSlot = true, slot
	r.runs.Add(1)

	return time.Time{}, nil
}

func (r *Runner) take(j *job) *result {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := j.result
	j.result = nil

	return res
}

func (r *Runner) run(ctx context.Context, j *job, slot time.Time) (res result) {
	start := r.now()
	defer func() {
		r.mu.Lock()
		j.running = false
		j.result = &res
		r.mu.Unlock()
		select {
		case j.wake <- struct{}{}:
		default:
		}
		r.runs.Done()
	}()
	defer func() {
		if p := recover(); p != nil {
			res = result{outcome: failed, slot: slot, err: fmt.Errorf("panic: %v\n%s", p, debug.Stack())}
		}
		r.report(j, slot, start, res)
	}()

	return r.attempt(ctx, j, slot)
}

func (r *Runner) attempt(ctx context.Context, j *job, slot time.Time) result {
	h, ok, err := r.store.Acquire(ctx, j.Name)
	if err != nil {
		return result{outcome: failed, slot: slot, err: fmt.Errorf("acquire: %w", err)}
	}
	if !ok {
		return result{outcome: held, slot: slot}
	}
	defer func() {
		if err := h.Release(context.WithoutCancel(ctx)); err != nil {
			r.log(slog.LevelWarn, "schedule: release failed", slog.String("job", j.Name), slog.Time("slot", slot), slog.Any("error", err))
		}
	}()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-h.Lost():
			cancel()
			r.log(slog.LevelWarn, "schedule: ownership lost", slog.String("job", j.Name), slog.Time("slot", slot), slog.Int64("token", h.Token()))
		case <-ctx.Done():
		}
	}()

	last, has, err := h.LastSuccess(ctx)
	if err != nil {
		return result{outcome: failed, slot: slot, err: fmt.Errorf("last success: %w", err)}
	}
	if has && !slot.After(last) {
		return result{outcome: done, slot: slot, last: last}
	}
	if has {
		r.coalesced(j, last, slot)
	}
	if err := j.Run(ctx, slot, h.Token()); err != nil {
		return result{outcome: failed, slot: slot, err: err}
	}
	if err := h.RecordSuccess(ctx, slot); err != nil {
		return result{outcome: failed, slot: slot, err: fmt.Errorf("record success: %w", err)}
	}

	return result{outcome: succeeded, slot: slot}
}

func (r *Runner) report(j *job, slot, start time.Time, res result) {
	attrs := []slog.Attr{slog.String("job", j.Name), slog.Time("slot", slot), slog.Time("start", start), slog.Duration("duration", r.now().Sub(start))}
	level := slog.LevelInfo
	switch res.outcome {
	case succeeded:
		attrs = append(attrs, slog.String("outcome", "succeeded"))
	case failed:
		level = slog.LevelError
		attrs = append(attrs, slog.String("outcome", "failed"), slog.Any("error", res.err))
	case held:
		attrs = append(attrs, slog.String("outcome", "skipped"), slog.String("reason", "held elsewhere"))
	case done:
		attrs = append(attrs, slog.String("outcome", "skipped"), slog.String("reason", "already succeeded"), slog.Time("last", res.last))
	}
	r.log(level, "schedule: run", attrs...)
}

func (r *Runner) coalesced(j *job, last, slot time.Time) {
	first := j.At.next(last)
	if !first.Before(slot) {
		return
	}
	n := 0
	for s := first; s.Before(slot) && n < maxCounted; s = j.At.next(s) {
		n++
	}
	attrs := []slog.Attr{slog.String("job", j.Name), slog.Time("slot", slot), slog.String("outcome", "skipped"), slog.String("reason", "coalesced"), slog.Int("count", n), slog.Time("first", first), slog.Time("last", j.At.latest(slot.Add(-time.Nanosecond)))}
	if n == maxCounted {
		attrs = append(attrs, slog.Bool("count_capped", true))
	}
	r.log(slog.LevelWarn, "schedule: missed slots", attrs...)
}

func (r *Runner) skipRunning(j *job, slot, running, now time.Time) {
	r.log(slog.LevelWarn, "schedule: slot came due while running", slog.String("job", j.Name), slog.Time("slot", slot), slog.Time("at", now), slog.String("outcome", "skipped"), slog.String("reason", "still running"), slog.Time("running", running))
}

func (r *Runner) log(level slog.Level, msg string, attrs ...slog.Attr) {
	// A handler that panics must not end a run's cleanup, or the process.
	defer func() { _ = recover() }()
	r.logger.LogAttrs(context.Background(), level, msg, attrs...)
}
