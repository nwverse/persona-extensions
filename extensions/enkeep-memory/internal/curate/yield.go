package curate

import (
	"context"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/pressure"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// The daily pass gives way to the host's foreground (internal/pressure). The governor travels with the pass's
// context, so only that pass waits: the same readers and model calls made by tools and other passes do not.
//
//   - reading loops and the units' loop: yieldStep; the points before consolidation, signals and the commit:
//     yieldPoint;
//   - every new model call: the governor is the limiter's gate (model.WithGate).
//
// A pause that outlasts its bound (pressure.ErrSuspended) cancels the pass's context, so the pass stops the way a drain
// stops it: the transaction is dropped, the checkpoint kept, and the scheduler runs the day again later.

// governDaily puts the pass of day under the host's pressure; done logs what it gave way to and releases the context.
func (c *Curator) governDaily(ctx context.Context, day string) (context.Context, func()) {
	if c.Pressure == nil {
		return ctx, func() {}
	}
	gov := pressure.NewGovernor(c.Pressure, min(c.Workers, model.LimitConcurrent), func(format string, args ...any) {
		c.logf("daily %s: "+format, append([]any{day}, args...)...)
	})
	if c.TuneGovernor != nil {
		c.TuneGovernor(gov)
	}
	ctx, stop := gov.Attach(ctx)
	return model.WithGate(ctx, gov), func() {
		defer stop()
		if s := gov.Summary(); s != "" {
			c.logf("daily %s gave way to the host: %s", day, s)
		}
	}
}

// yieldPoint is a safe point of a governed pass: while the host is under pressure it waits here. The store's lock is
// let go for the wait (and for asking the hub) when ctx is the lock holder's own (withStoreIO), so the foreground is
// not kept off the state. The error is ctx's.
func yieldPoint(ctx context.Context) error { return yieldAt(ctx, pressure.Checkpoint) }

// yieldStep is yieldPoint for one item of a reading loop (pressure.Step).
func yieldStep(ctx context.Context) error { return yieldAt(ctx, pressure.Step) }

func yieldAt(ctx context.Context, at func(context.Context) error) (err error) {
	if pressure.Quiet(ctx) {
		return ctx.Err()
	}
	storeIOOf(ctx).do(func() { err = at(ctx) })
	return err
}

// noteYields keeps in the run what the pass gave way to up to its commit; nothing when it never did. Waits of the
// passes that follow the commit are only in the log line.
func noteYields(ctx context.Context, run *store.Run) {
	s := pressure.From(ctx).Stats()
	if s.Eases == 0 && s.Holds == 0 {
		return
	}
	run.Counts["pressure_l1_yields"] = s.Eases
	run.Counts["pressure_l2_pauses"] = s.Holds
	run.Counts["pressure_wait_ms"] = int(s.Waited.Milliseconds())
	for reason, n := range s.Reasons {
		run.Counts["pressure_reason:"+reason] = n
	}
}

// heldSince is how long the pass has been held back from now on: a pass with a wall-clock budget does not count it.
func heldSince(ctx context.Context) func() time.Duration {
	gov := pressure.From(ctx)
	before := gov.Waited()
	return func() time.Duration { return gov.Waited() - before }
}
