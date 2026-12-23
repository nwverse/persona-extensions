package main

import (
	"context"
	"log"
	"slices"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/pressure"
)

// A pass suspended on host pressure (pressure.ErrSuspended) released everything it held and kept its checkpoint. The
// tick runs it again once a cool-off is over and the host is no longer at L2; the cool-off doubles while the same pass
// keeps being suspended, so pressure that the pass itself raises does not restart it every minute.
const (
	suspendCoolOff    = time.Minute
	suspendCoolOffMax = 15 * time.Minute
)

type suspendedPass struct {
	wait time.Duration // the cool-off last given
	next time.Time     // not started before this
}

// suspendLocked books the suspension of a pass under a.mu: it was not a try, and waits out its cool-off.
func (a *app) suspendLocked(kind, period string, now time.Time) {
	key := triedKey(kind, period)
	a.tried = slices.DeleteFunc(a.tried, func(k string) bool { return k == key })
	if a.suspended == nil {
		a.suspended = map[string]suspendedPass{}
	}
	st := a.suspended[key]
	st.wait = min(max(2*st.wait, suspendCoolOff), suspendCoolOffMax)
	st.next = now.Add(st.wait)
	a.suspended[key] = st
	log.Printf("enkeep-memory %s %s: suspended on host pressure; runs again from its checkpoint, in %s at the earliest", kind, period, st.wait)
}

// pressureHeld says whether the suspended pass of key still waits: for its cool-off, or for the host to leave L2.
func (a *app) pressureHeld(ctx context.Context, key string, now time.Time) bool {
	a.mu.Lock()
	st, ok := a.suspended[key]
	a.mu.Unlock()
	if !ok {
		return false
	}
	return now.Before(st.next) || a.c.Pressure != nil && a.c.Pressure.Read(ctx).Tier == pressure.L2
}
