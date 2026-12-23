package curate

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/pressure"
)

// A pressure that stays high must not keep the pass parked: it holds the day's transaction, the run lock and its
// memory. At several points of the day the pressure rises for good; the pass suspends itself, lets everything go, and
// the same process finishes the day later with no model call repeated.
func TestDailyPressure_ALongPauseSuspendsThePassAndTheDayResumes(t *testing.T) {
	wantCalls, wantPrint := referenceDay(t)

	for name, from := range map[string]struct {
		step      string // the pressure rises after this step's at-th reply; "": from the start
		at        int
		reason    string
		inPlace   time.Duration // the longest the pass may stay parked
		committed bool
	}{
		"reading":               {reason: "fg_active", inPlace: 2 * time.Minute},
		"digest":                {step: "daily", at: 2, reason: "fg_active", inPlace: 2 * time.Minute},
		"digest, out of memory": {step: "daily", at: 2, reason: "mem_soft_limit", inPlace: 30 * time.Second},
		"consolidate":           {step: "consolidate", at: 1, reason: "mem_soft_limit", inPlace: 30 * time.Second},
		"signals":               {step: ckptSignalSteps[0], at: 1, reason: "db_fg_pool", inPlace: 2 * time.Minute},
		"exits":                 {step: ckptExportSteps[0], at: 1, reason: "io_psi", inPlace: 2 * time.Minute},
		"stance, committed":     {step: "stance", at: 1, reason: "load_avg", inPlace: 2 * time.Minute, committed: true},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			inner := newCkptStepModel(ckptClock())
			var high atomic.Bool
			high.Store(from.step == "")
			var mu sync.Mutex
			seen := 0
			mdl := modelFunc(func(ctx context.Context, r model.Request) (model.Response, error) {
				resp, err := inner.Complete(ctx, r)
				mu.Lock()
				defer mu.Unlock()
				if err == nil && r.Step == from.step {
					if seen++; seen == from.at {
						high.Store(true)
					}
				}
				return resp, err
			})
			c := openPressureCurator(t, dir, mdl, true)
			c.Pressure = pressureFunc(func(context.Context) pressure.Reading {
				if high.Load() {
					return pressure.Reading{Tier: pressure.L2, Reasons: []string{from.reason}}
				}
				return pressure.Reading{}
			})
			// The governor's clock moves only by the pauses it sleeps.
			var clock sync.Mutex
			start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			now := start
			c.TuneGovernor = func(g *pressure.Governor) {
				g.Now = func() time.Time {
					clock.Lock()
					defer clock.Unlock()
					return now
				}
				g.Sleep = func(ctx context.Context, d time.Duration) error {
					if d > 5*time.Second {
						<-ctx.Done() // the bound on the calls still out: they end by themselves here
						return ctx.Err()
					}
					clock.Lock()
					now = now.Add(d)
					clock.Unlock()
					lockIsFree(t, c)
					return ctx.Err()
				}
			}

			_, err := c.RunDaily(context.Background(), ckptDay, false)
			if !errors.Is(err, pressure.ErrSuspended) || errors.Is(err, context.Canceled) {
				t.Fatalf("err = %v", err)
			}
			clock.Lock()
			parked := now.Sub(start)
			clock.Unlock()
			if parked <= 0 || parked > from.inPlace {
				t.Fatalf("parked %v, want at most %v", parked, from.inPlace)
			}
			if c.DailyInFlight() || c.St.TxnActive() {
				t.Fatal("the suspended pass kept its transaction")
			}
			if !c.runMu.TryLock() {
				t.Fatal("the suspended pass kept the run lock")
			}
			c.runMu.Unlock()
			lockIsFree(t, c)
			if p, running := c.Live.Progress(); running {
				t.Fatalf("still shown as running: %+v", p)
			}
			if pending, committed := PendingDailyCheckpoint(dir, ckptDay); !pending || committed != from.committed {
				t.Fatalf("checkpoint pending=%v committed=%v", pending, committed)
			}

			high.Store(false)
			if _, err := c.RunDaily(context.Background(), ckptDay, false); err != nil {
				t.Fatal(err)
			}
			if pending, _ := PendingDailyCheckpoint(dir, ckptDay); pending {
				t.Fatal("the resumed day left its checkpoint")
			}
			sameDay(t, dir, inner.counts(), wantCalls, wantPrint)
		})
	}
}
