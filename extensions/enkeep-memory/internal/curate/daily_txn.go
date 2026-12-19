package curate

import (
	"context"
	"errors"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// The daily pass runs as one transaction on the store (store/txn.go): from its start to its Stage 5 commit nothing
// it changes reaches the disk, whoever saves meanwhile, and the snapshot the pages read is not republished. A pass
// that stops before its commit leaves the store poisoned; the store is read again from the disk (here, or by the
// next holder of the run lock), so a pass run again in the same process starts from the committed state.

// DailyInFlight reports whether a daily pass's transaction fences the store's writes (also while a stopped pass waits
// for the store to be read again). Writers that must not lose a change check it and queue or refuse the change.
// Safe without any lock.
func (c *Curator) DailyInFlight() bool { return c != nil && c.St != nil && c.St.TxnActive() }

// ErrDailyInFlight is what a write that cannot wait for the daily pass's commit returns meanwhile.
var ErrDailyInFlight = errors.New("the daily pass is writing the memory; try again after it")

// reloadIfPoisonedLocked reads the store again when a stopped daily pass left memory the disk does not hold, and
// publishes the committed state. Call it with c.St's lock held.
func (c *Curator) reloadIfPoisonedLocked() error {
	if c == nil || c.St == nil || !c.St.TxnPoisoned() {
		return nil
	}
	if err := c.St.ReloadFromDiskLocked(); err != nil {
		c.logf("store: reading the state again after a stopped daily pass: %v", err)
		return err
	}
	c.logf("store: state read again from the disk after a daily pass stopped before its commit")
	c.Publish()
	return nil
}

// RecoverStoppedDaily reads the store again after a daily pass stopped before its commit (a drain that keeps the
// process running); a no-op otherwise.
func (c *Curator) RecoverStoppedDaily() error {
	if c == nil || c.St == nil || !c.St.TxnPoisoned() {
		return nil
	}
	c.runMu.Lock()
	defer c.runMu.Unlock()
	c.St.Lock()
	defer c.St.Unlock()
	return c.reloadIfPoisonedLocked()
}

// lockRun takes the run lock, reading the store again first when a stopped daily pass left it poisoned.
func (c *Curator) lockRun() {
	c.runMu.Lock()
	if c.St != nil && c.St.TxnPoisoned() {
		c.St.Lock()
		_ = c.reloadIfPoisonedLocked()
		c.St.Unlock()
	}
}

// dailyPause is how runDaily reports a pause (the model away or held, the assistant's computer away): the wrapper
// notes it on the committed state once the store was read again, so only the lightweight pause marker is saved.
type dailyPause struct {
	cause error
	what  string
}

func (p *dailyPause) Error() string { return p.cause.Error() }
func (p *dailyPause) Unwrap() error { return p.cause }

// DailyCommitHooks are what the caller of a daily pass adds to it: PreCommit runs with the store's lock held right
// before the Stage 5 commit, so what it changes is written by that one commit (and nowhere else); Committed runs
// after a successful commit, outside the lock, unless the pass is being stopped.
type DailyCommitHooks struct {
	PreCommit func(day string, run *store.Run)
	Committed func(day string)
}

type dailyCommitHooksKey struct{}

// WithDailyCommitHooks returns ctx carrying h for the daily pass run with it.
func WithDailyCommitHooks(ctx context.Context, h DailyCommitHooks) context.Context {
	return context.WithValue(ctx, dailyCommitHooksKey{}, h)
}

func dailyCommitHooksOf(ctx context.Context) DailyCommitHooks {
	h, _ := ctx.Value(dailyCommitHooksKey{}).(DailyCommitHooks)
	return h
}
