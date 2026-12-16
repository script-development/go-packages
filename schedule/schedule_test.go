package schedule

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestRunner(t *testing.T) {
	t.Run("should recover a weekly slot an age check misses, and run nothing on the next restart", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			jan4 := time.Date(2026, time.January, 4, 0, 0, 0, 0, ams)
			jan11 := time.Date(2026, time.January, 11, 0, 0, 0, 0, ams)
			restart := jan11.Add(time.Minute)
			// Succeeded at 00:05 on the 4th: at the restart that is less than a week ago.
			if age := restart.Sub(jan4.Add(5 * time.Minute)); age != 604560*time.Second {
				t.Fatalf("age %s", age)
			}

			g := newRig(t, restart)
			g.store.setLast("digest", jan4)
			var runs ledger
			job := Job{Name: "digest", At: Weekly(time.Sunday, 0, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}}

			g.stop(g.start(job))
			sameInstants(t, "first restart", runs.ran(), jan11)
			if last := g.store.lastOf("digest"); !last.Equal(jan11) {
				t.Errorf("recorded %s", last)
			}

			g.stop(g.start(job))
			sameInstants(t, "second restart", runs.ran(), jan11)
			if len(g.logs.find("schedule: run", "reason", "already succeeded")) != 1 {
				t.Error("the second restart logged no skip")
			}
		})
	})

	t.Run("should run each slot once with two live runners on one store, the loser logging its skipped acquire", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			week := func(n int) time.Time { return time.Date(2026, time.March, 2+7*n, 4, 0, 0, 0, ams) }
			g := newRig(t, week(0).Add(-time.Minute))
			g.store.setLast("sync", week(-1))
			var runs ledger
			job := Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				time.Sleep(10 * time.Minute)
				return nil
			}}

			a, b := g.start(job), g.start(job)
			g.until(week(2).Add(time.Hour))
			g.stop(a)
			g.stop(b)

			sameInstants(t, "runs", runs.ran(), week(0), week(1), week(2))
			sameInstants(t, "started", runs.times(), week(0), week(1), week(2))
			for _, e := range g.logs.find("schedule: run", "outcome", "succeeded") {
				if d := e.attrs["duration"].Duration(); d != 10*time.Minute {
					t.Errorf("logged a run of %s", d)
				}
			}
			for n := 0; n <= 2; n++ {
				held := 0
				for _, e := range g.logs.find("schedule: run", "reason", "held elsewhere") {
					if e.attrs["slot"].Time().Equal(week(n)) {
						held++
					}
				}
				if held == 0 {
					t.Errorf("no skipped acquire logged for %s", week(n))
				}
			}
		})
	})

	t.Run("should leave a dead holder's slot to the next runner, which runs it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot.Add(time.Minute))
			g.store.setLast("sync", slot.AddDate(0, 0, -7))
			var runs ledger
			job := Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}}

			dead, ok, err := g.store.Acquire(context.Background(), "sync")
			if !ok || err != nil {
				t.Fatal(ok, err)
			}
			r := g.start(job)
			if len(runs.ran()) != 0 || len(g.logs.find("schedule: run", "reason", "held elsewhere")) != 1 {
				t.Fatalf("ran %v while the holder lived", runs.ran())
			}

			g.store.die("sync")
			g.until(g.now().Add(time.Minute))
			g.stop(r)
			sameInstants(t, "runs", runs.ran(), slot)
			sameInstants(t, "started", runs.times(), slot.Add(2*time.Minute))
			if err := dead.RecordSuccess(context.Background(), slot.AddDate(0, 0, 7)); !errors.Is(err, errLost) {
				t.Errorf("the dead holder recorded: %v", err)
			}
			if last := g.store.lastOf("sync"); !last.Equal(slot) {
				t.Errorf("recorded %s", last)
			}
		})
	})

	t.Run("should retry a success it couldn't record, the retry finding the job's effects in place", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			g.store.setLast("mail", slot.AddDate(0, 0, -7))
			g.store.failRecord = 1
			var mu sync.Mutex
			sent := map[time.Time]int{}
			var found []bool
			job := Job{Name: "mail", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				mu.Lock()
				defer mu.Unlock()
				found = append(found, sent[slot] > 0)
				if sent[slot] == 0 {
					sent[slot]++
				}
				return nil
			}}

			r := g.start(job)
			if !g.store.lastOf("mail").Before(slot) || len(g.logs.find("schedule: run", "outcome", "failed")) != 1 {
				t.Fatal("the unrecorded success wasn't a failure")
			}
			g.until(slot.Add(time.Minute))
			g.stop(r)

			if len(found) != 2 || found[0] || !found[1] || sent[slot] != 1 {
				t.Errorf("found its effects %v, sent %d", found, sent[slot])
			}
			if last := g.store.lastOf("mail"); !last.Equal(slot) {
				t.Errorf("recorded %s", last)
			}
			if n := g.store.acquired(); n != 2 {
				t.Errorf("acquired %d times", n)
			}
		})
	})

	t.Run("should skip a slot that comes due while the job runs, log it at its due time, and coalesce it after", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			week := func(n int) time.Time { return time.Date(2026, time.March, 2+7*n, 4, 0, 0, 0, ams) }
			g := newRig(t, week(0).Add(-time.Minute))
			g.store.setLast("report", week(-1))
			release := make(chan struct{})
			var runs ledger
			var mu sync.Mutex
			inFlight, most := 0, 0
			job := Job{Name: "report", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				mu.Lock()
				inFlight++
				most = max(most, inFlight)
				mu.Unlock()
				runs.add(slot, g.now())
				if slot.Equal(week(0)) {
					<-release
				}
				mu.Lock()
				inFlight--
				mu.Unlock()
				return nil
			}}

			r := g.start(job)
			g.until(week(0).Add(30 * time.Minute))
			g.until(week(1).Add(30 * time.Minute))
			skipped := g.logs.find("schedule: slot came due while running")
			if len(skipped) != 1 || !skipped[0].attrs["slot"].Time().Equal(week(1)) || !skipped[0].at.Equal(week(1)) || !skipped[0].attrs["at"].Time().Equal(week(1)) {
				t.Fatalf("skip lines %+v", skipped)
			}
			sameInstants(t, "runs before the release", runs.ran(), week(0))

			close(release)
			synctest.Wait()
			g.stop(r)
			sameInstants(t, "runs", runs.ran(), week(0), week(1))
			sameInstants(t, "started", runs.times(), week(0), week(1).Add(30*time.Minute))
			if most != 1 {
				t.Errorf("%d runs at once", most)
			}
			if last := g.store.lastOf("report"); !last.Equal(week(1)) {
				t.Errorf("recorded %s", last)
			}
		})
	})

	t.Run("should run a slot in the spring-forward gap at the gap's end", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			g := newRig(t, time.Date(2026, time.March, 28, 3, 0, 0, 0, ams))
			g.store.setLast("sync", time.Date(2026, time.March, 22, 2, 30, 0, 0, ams))
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Sunday, 2, 30, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}})
			g.until(time.Date(2026, time.March, 29, 4, 0, 0, 0, ams))
			g.stop(r)
			gapEnd := time.Date(2026, time.March, 29, 1, 0, 0, 0, time.UTC)
			sameInstants(t, "runs", runs.ran(), gapEnd)
			sameInstants(t, "started", runs.times(), gapEnd)
		})
	})

	t.Run("should run a slot in the fall-back fold once, at its first occurrence", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			g := newRig(t, time.Date(2026, time.October, 24, 3, 0, 0, 0, ams))
			g.store.setLast("sync", time.Date(2026, time.October, 18, 2, 30, 0, 0, ams))
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Sunday, 2, 30, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}})
			g.until(time.Date(2026, time.October, 25, 4, 0, 0, 0, ams))
			g.stop(r)
			first := time.Date(2026, time.October, 25, 0, 30, 0, 0, time.UTC)
			sameInstants(t, "runs", runs.ran(), first)
			sameInstants(t, "started", runs.times(), first)
		})
	})

	t.Run("should log a panic as failed, release its ownership, record nothing and retry it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				if len(runs.ran()) == 1 {
					panic("boom")
				}
				return nil
			}})
			failed := g.logs.find("schedule: run", "outcome", "failed")
			if len(failed) != 1 || !strings.HasPrefix(failed[0].attrs["error"].String(), "panic: boom") {
				t.Fatalf("failure lines %+v", failed)
			}
			if g.store.held("sync") || !g.store.lastOf("sync").IsZero() {
				t.Fatal("the panic kept its ownership or recorded")
			}
			g.until(slot.Add(time.Minute))
			g.stop(r)
			sameInstants(t, "started", runs.times(), slot, slot.Add(time.Minute))
			if last := g.store.lastOf("sync"); !last.Equal(slot) {
				t.Errorf("recorded %s", last)
			}
		})
	})

	t.Run("should finish a run's cleanup when the logger panics on its failure", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			start := time.Now()
			now := func() time.Time { return slot.Add(time.Since(start)) }
			store := newMemStore()
			attempts := 0
			r, err := New(Options{Store: store, Logger: slog.New(panicky{}), Now: now}, Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(context.Context, time.Time, int64) error {
				attempts++
				if attempts == 1 {
					return errors.New("first attempt fails")
				}
				return nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Start(); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
			if store.held("sync") {
				t.Fatal("ownership kept")
			}
			time.Sleep(time.Minute)
			synctest.Wait()
			if err := r.Stop(context.Background()); err != nil {
				t.Fatal(err)
			}
			if attempts != 2 || !store.lastOf("sync").Equal(slot) {
				t.Errorf("%d attempts, recorded %s", attempts, store.lastOf("sync"))
			}
		})
	})

	t.Run("should retry a run whose holder died between the job and its record", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				if len(runs.ran()) == 1 {
					g.store.die("sync")
				}
				return nil
			}})
			failed := g.logs.find("schedule: run", "outcome", "failed")
			if len(failed) != 1 || !strings.Contains(failed[0].attrs["error"].String(), errLost.Error()) || !g.store.lastOf("sync").IsZero() {
				t.Fatalf("the lost holder recorded, or logged %+v", failed)
			}
			g.until(slot.Add(time.Minute))
			g.stop(r)
			sameInstants(t, "runs", runs.ran(), slot, slot)
			if last := g.store.lastOf("sync"); !last.Equal(slot) {
				t.Errorf("recorded %s", last)
			}
		})
	})

	t.Run("should run several missed slots once, as the latest, and log the skipped ones", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			week := func(n int) time.Time { return time.Date(2026, time.March, 2+7*n, 4, 0, 0, 0, ams) }
			g := newRig(t, week(3).Add(30*time.Minute))
			g.store.setLast("sync", week(-1))
			var runs ledger
			g.stop(g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}}))
			sameInstants(t, "runs", runs.ran(), week(3))
			missed := g.logs.find("schedule: missed slots")
			if len(missed) != 1 || missed[0].attrs["count"].Int64() != 3 || !missed[0].attrs["first"].Time().Equal(week(0)) || !missed[0].attrs["last"].Time().Equal(week(2)) {
				t.Errorf("missed lines %+v", missed)
			}
		})
	})

	t.Run("should cap the count of skipped slots it logs", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			now := time.Date(2026, time.March, 5, 4, 30, 0, 0, ams)
			g := newRig(t, now)
			g.store.setLast("sync", now.AddDate(-25, 0, 0))
			g.stop(g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(context.Context, time.Time, int64) error { return nil }}))
			missed := g.logs.find("schedule: missed slots", "count_capped", "true")
			if len(missed) != 1 || missed[0].attrs["count"].Int64() != 1000 || !missed[0].attrs["last"].Time().Equal(time.Date(2026, time.February, 23, 4, 0, 0, 0, ams)) {
				t.Errorf("missed lines %+v", missed)
			}
		})
	})

	t.Run("should log a release that fails, and keep the run's outcome", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			r, err := New(Options{Store: badRelease{g.store}, Logger: slog.New(g.logs), Now: g.now}, Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(context.Context, time.Time, int64) error { return nil }})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.RunNow(context.Background(), "sync"); err != nil {
				t.Fatal(err)
			}
			g.stop(r)
			if len(g.logs.find("schedule: release failed", "error", "release failed")) != 1 || len(g.logs.find("schedule: run", "outcome", "succeeded")) != 1 {
				t.Errorf("logged %+v", g.logs.entries)
			}
		})
	})

	t.Run("should run a job with no record once, for its latest slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			now := time.Date(2026, time.March, 5, 4, 30, 0, 0, ams)
			g := newRig(t, now)
			var runs ledger
			g.stop(g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}}))
			sameInstants(t, "runs", runs.ran(), time.Date(2026, time.March, 2, 4, 0, 0, 0, ams))
			if len(g.logs.find("schedule: missed slots")) != 0 {
				t.Error("logged history as missed")
			}
		})
	})

	t.Run("should run a slot at most a minute late when the wall clock steps forward", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot.Add(-time.Hour))
			g.store.setLast("sync", slot.AddDate(0, 0, -7))
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}})
			g.until(slot.Add(-55 * time.Minute))
			g.step.Store(int64(50 * time.Minute))
			g.until(slot.Add(5 * time.Minute))
			g.stop(r)
			sameInstants(t, "started", runs.times(), slot)
		})
	})

	t.Run("should retry a failing slot after 1 minute, doubling to 1 hour, and start over when a later slot comes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return errors.New("down")
			}})
			g.until(slot.AddDate(0, 0, 7).Add(90 * time.Second))
			g.stop(r)

			var want []time.Time
			at, wait := slot, time.Minute
			for at.Before(slot.AddDate(0, 0, 7)) {
				want = append(want, at)
				at, wait = at.Add(wait), min(2*wait, time.Hour)
			}
			next := slot.AddDate(0, 0, 7)
			want = append(want, next, next.Add(time.Minute))
			sameInstants(t, "attempts", runs.times(), want...)
			if attempts := len(want) - 2; attempts != 173 {
				t.Errorf("%d attempts on the first slot", attempts)
			}
			if acquired := g.store.acquired(); acquired != len(want) {
				t.Errorf("acquired %d times for %d attempts", acquired, len(want))
			}
		})
	})

	t.Run("should run a job by hand only when its slot is due, and never twice at once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot.Add(time.Hour))
			release := make(chan struct{})
			var runs ledger
			r := g.runner(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				<-release
				return nil
			}})
			ctx := context.Background()
			errs := make(chan error)
			go func() { errs <- r.RunNow(ctx, "sync") }()
			synctest.Wait()
			if err := r.RunNow(ctx, "sync"); !errors.Is(err, ErrRunning) {
				t.Errorf("second run by hand: %v", err)
			}
			close(release)
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
			if err := r.RunNow(ctx, "sync"); err != nil {
				t.Fatal(err)
			}
			if err := r.RunNow(ctx, "nothing"); err == nil {
				t.Error("ran an unknown job")
			}
			if _, ok, _ := g.store.Acquire(ctx, "sync"); !ok {
				t.Fatal("ownership kept")
			}
			if err := r.RunNow(ctx, "sync"); !errors.Is(err, ErrHeld) {
				t.Errorf("run by hand with another holder: %v", err)
			}
			g.stop(r)
			sameInstants(t, "runs", runs.ran(), slot)
			if err := r.RunNow(ctx, "sync"); !errors.Is(err, ErrStopped) {
				t.Errorf("run by hand after Stop: %v", err)
			}
		})
	})

	t.Run("should start no run after Stop", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot.Add(-time.Hour))
			g.store.setLast("sync", slot.AddDate(0, 0, -7))
			var runs ledger
			r := g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, slot time.Time, _ int64) error {
				runs.add(slot, g.now())
				return nil
			}})
			if err := r.Start(); err == nil {
				t.Error("started twice")
			}
			g.stop(r)
			g.until(slot.Add(time.Hour))
			if len(runs.ran()) != 0 || g.store.acquired() != 1 {
				t.Errorf("ran %v, acquired %d times", runs.ran(), g.store.acquired())
			}
			if err := r.Start(); !errors.Is(err, ErrStopped) {
				t.Errorf("Start after Stop: %v", err)
			}
		})
	})

	t.Run("should wait for a running job until Stop's context ends, then cancel the job's", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			finish := make(chan struct{})
			canceled := make(chan time.Time, 1)
			r := g.start(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(ctx context.Context, slot time.Time, _ int64) error {
				<-ctx.Done()
				canceled <- g.now()
				<-finish
				return ctx.Err()
			}})

			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := r.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Stop: %v", err)
			}
			if at := <-canceled; !at.Equal(slot.Add(5 * time.Minute)) {
				t.Errorf("canceled at %s", at)
			}
			close(finish)
			synctest.Wait()
			if err := r.Stop(context.Background()); err != nil {
				t.Errorf("Stop once the job ended: %v", err)
			}
			if g.store.held("sync") || !g.store.lastOf("sync").IsZero() {
				t.Error("the canceled job kept its ownership or recorded")
			}
		})
	})

	t.Run("should cancel a run by hand when Stop's context ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			g := newRig(t, time.Date(2026, time.March, 2, 4, 0, 0, 0, ams))
			r := g.runner(Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(ctx context.Context, _ time.Time, _ int64) error {
				<-ctx.Done()
				return ctx.Err()
			}})
			errs := make(chan error)
			go func() { errs <- r.RunNow(context.Background(), "sync") }()
			synctest.Wait()
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			if err := r.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Stop: %v", err)
			}
			if err := <-errs; !errors.Is(err, context.Canceled) {
				t.Errorf("run by hand: %v", err)
			}
		})
	})

	t.Run("should never run a job's callback beside one whose ownership was lost while it ran", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			var mu sync.Mutex
			active, most := 0, 0
			job := Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(ctx context.Context, _ time.Time, _ int64) error {
				mu.Lock()
				active++
				most = max(most, active)
				mu.Unlock()
				<-ctx.Done()
				mu.Lock()
				active--
				mu.Unlock()
				return ctx.Err()
			}}
			a, b := g.start(job), g.runner(job)
			if err := b.RunNow(context.Background(), "sync"); !errors.Is(err, ErrHeld) {
				t.Fatalf("while the first holder lives: %v", err)
			}

			g.store.die("sync")
			synctest.Wait()
			errs := make(chan error)
			go func() { errs <- b.RunNow(context.Background(), "sync") }()
			synctest.Wait()
			mu.Lock()
			overlap := most
			mu.Unlock()

			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			_ = a.Stop(ctx)
			_ = b.Stop(ctx)
			<-errs
			if overlap > 1 {
				t.Errorf("%d callbacks of one job ran at once", overlap)
			}
			if len(g.logs.find("schedule: ownership lost", "job", "sync")) != 1 {
				t.Error("the loss wasn't logged")
			}
		})
	})

	t.Run("should cancel a job whose ownership is lost before logging the loss", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			g := newRig(t, time.Date(2026, time.March, 2, 4, 0, 0, 0, ams))
			log := &stall{msg: "schedule: ownership lost", entered: make(chan struct{}), release: make(chan struct{})}
			canceled := make(chan struct{})
			r, err := New(Options{Store: g.store, Logger: slog.New(log), Now: g.now}, Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(ctx context.Context, _ time.Time, _ int64) error {
				<-ctx.Done()
				close(canceled)
				return ctx.Err()
			}})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Start(); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()

			g.store.die("sync")
			select {
			case <-log.entered:
			case <-time.After(time.Hour):
				t.Fatal("the loss wasn't logged")
			}
			synctest.Wait()
			select {
			case <-canceled:
			default:
				t.Error("the job's ctx waited on the blocked log")
			}
			close(log.release)
			synctest.Wait()
			g.stop(r)
		})
	})

	t.Run("should let a callback that ignores its context overlap its successor, its token fencing out its stale write", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			slot := time.Date(2026, time.March, 2, 4, 0, 0, 0, ams)
			g := newRig(t, slot)
			effects := fence{high: map[string]int64{}}
			release := make(chan struct{})
			var mu sync.Mutex
			active, most := 0, 0
			wrote := map[int64]bool{}
			canceled := map[int64]bool{}
			job := Job{Name: "sync", At: Weekly(time.Monday, 4, 0, ams), Run: func(ctx context.Context, _ time.Time, token int64) error {
				mu.Lock()
				active++
				most = max(most, active)
				mu.Unlock()
				if token == 1 {
					<-release
				}
				ok := effects.write("sync", token)
				mu.Lock()
				defer mu.Unlock()
				active--
				wrote[token], canceled[token] = ok, ctx.Err() != nil
				return nil
			}}

			a, b := g.start(job), g.runner(job)
			g.store.die("sync")
			synctest.Wait()
			if err := b.RunNow(context.Background(), "sync"); err != nil {
				t.Fatal(err)
			}
			close(release)
			synctest.Wait()
			g.stop(a)
			g.stop(b)

			if most != 2 {
				t.Errorf("%d callbacks at once, want the documented overlap of 2", most)
			}
			if !wrote[2] || wrote[1] || !canceled[1] || canceled[2] {
				t.Errorf("wrote %v, canceled %v: want token 2's write kept and the canceled token 1's refused", wrote, canceled)
			}
			if last := g.store.lastOf("sync"); !last.Equal(slot) {
				t.Errorf("recorded %s", last)
			}
			if len(g.logs.find("schedule: run", "outcome", "failed")) != 1 {
				t.Error("the stale holder's success was recorded")
			}
		})
	})

	t.Run("should hand each run its acquisition's token, rising per job across holders", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ams := zone(t, "Europe/Amsterdam")
			week := func(n int) time.Time { return time.Date(2026, time.March, 2+7*n, 4, 0, 0, 0, ams) }
			g := newRig(t, week(0))
			var mu sync.Mutex
			got := map[string][]int64{}
			record := func(name string) Job {
				return Job{Name: name, At: Weekly(time.Monday, 4, 0, ams), Run: func(_ context.Context, _ time.Time, token int64) error {
					mu.Lock()
					defer mu.Unlock()
					got[name] = append(got[name], token)
					return nil
				}}
			}
			ra, rb := g.runner(record("a"), record("b")), g.runner(record("a"), record("b"))
			ctx := context.Background()
			for _, step := range []struct {
				r    *Runner
				job  string
				when time.Time
			}{{ra, "a", week(0)}, {rb, "b", week(0)}, {rb, "a", week(1)}, {ra, "a", week(1)}, {ra, "a", week(2)}} {
				g.until(step.when)
				if err := step.r.RunNow(ctx, step.job); err != nil {
					t.Fatal(err)
				}
			}
			g.stop(ra)
			g.stop(rb)
			if fmt.Sprint(got) != "map[a:[1 2 4] b:[1]]" {
				t.Errorf("tokens %v", got)
			}
		})
	})

	t.Run("should refuse a runner it can't run", func(t *testing.T) {
		ams := zone(t, "Europe/Amsterdam")
		run := func(context.Context, time.Time, int64) error { return nil }
		store := newMemStore()
		for _, c := range []struct {
			name string
			o    Options
			jobs []Job
		}{
			{"no store", Options{}, nil},
			{"no name", Options{Store: store}, []Job{{At: Weekly(time.Monday, 0, 0, ams), Run: run}}},
			{"a name twice", Options{Store: store}, []Job{{Name: "a", At: Weekly(time.Monday, 0, 0, ams), Run: run}, {Name: "a", At: Weekly(time.Monday, 1, 0, ams), Run: run}}},
			{"no Run", Options{Store: store}, []Job{{Name: "a", At: Weekly(time.Monday, 0, 0, ams)}}},
			{"a bad spec", Options{Store: store}, []Job{{Name: "a", At: Weekly(time.Monday, 24, 0, ams), Run: run}}},
		} {
			if _, err := New(c.o, c.jobs...); err == nil {
				t.Errorf("%s: no error", c.name)
			}
		}
	})
}

type panicky struct{}

func (panicky) Enabled(context.Context, slog.Level) bool { return true }

func (panicky) Handle(context.Context, slog.Record) error { panic("the log is down") }

func (p panicky) WithAttrs([]slog.Attr) slog.Handler { return p }

func (p panicky) WithGroup(string) slog.Handler { return p }

type badRelease struct{ *memStore }

func (s badRelease) Acquire(ctx context.Context, job string) (Hold, bool, error) {
	h, ok, err := s.memStore.Acquire(ctx, job)
	if !ok {
		return h, ok, err
	}

	return badHold{h}, true, nil
}

type badHold struct{ Hold }

func (h badHold) Release(ctx context.Context) error {
	_ = h.Hold.Release(ctx)
	return errors.New("release failed")
}

// fence is a job's effects guarded by the token, as a consumer's conditional write would guard them.
type fence struct {
	mu   sync.Mutex
	high map[string]int64
}

func (f *fence) write(job string, token int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if token < f.high[job] {
		return false
	}
	f.high[job] = token

	return true
}

type stall struct {
	msg     string
	entered chan struct{}
	release chan struct{}
}

func (s *stall) Enabled(context.Context, slog.Level) bool { return true }

func (s *stall) Handle(_ context.Context, r slog.Record) error {
	if r.Message == s.msg {
		close(s.entered)
		<-s.release
	}

	return nil
}

func (s *stall) WithAttrs([]slog.Attr) slog.Handler { return s }

func (s *stall) WithGroup(string) slog.Handler { return s }
