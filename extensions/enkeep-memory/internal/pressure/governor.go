package pressure

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// How long a governor waits, taken from the hub's retry_after_ms and kept within these bounds.
const (
	easeMin      = 500 * time.Millisecond // L1: the gap between steps
	easeMax      = 5 * time.Second
	holdMin      = 2 * time.Second // L2: the gap between looks at the pressure
	holdMax      = 30 * time.Second
	holdDefault  = 5 * time.Second // L2 with no hint
	holdLogEvery = time.Minute     // a long pause says it is still waiting this often
	scanBatch    = 16              // L1: a reading loop takes its gap once per this many items
)

// A pause in place keeps what the pass holds: its transaction (the foreground cannot write meanwhile), the run lock and
// its memory. So it is bounded: an L2 episode older than suspendAfter suspends the pass, after giving the calls already
// out up to suspendGrace to end. When the host is short of memory, which the paused pass is itself holding, both are
// shorter.
const (
	suspendAfter    = 90 * time.Second
	suspendGrace    = 30 * time.Second // suspendAfter+suspendGrace: at most two minutes in place
	memSuspendAfter = 20 * time.Second
	memSuspendGrace = 10 * time.Second // memSuspendAfter+memSuspendGrace: at most half a minute in place

	memReason = "mem_soft_limit"
)

// ErrSuspended is why a pass ended on a pause that went on too long. It is not a failure: the pass keeps its checkpoint
// and is run again once the pressure has come down.
var ErrSuspended = errors.New("suspended while the host is under high pressure")

// Stats is what one pass gave way to the host.
type Stats struct {
	Eases     int            // L1 gaps taken
	Holds     int            // L2 episodes waited out (once however long, and however many calls waited)
	Suspended int            // 1: an episode outlasted the pause in place and ended the pass for now
	Waited    time.Duration  // wall time in which something of the pass was held back
	Reasons   map[string]int // the hub's reasons, counted per L1 gap and once per L2 episode
}

// Governor holds one pass back while the host is under pressure. A wait ends with the context's error, at once; a pause
// that outlasts its bound suspends the pass (Attach, ErrSuspended). Safe for concurrent use.
type Governor struct {
	src  Source
	base int // model calls at once at L0
	logf func(format string, args ...any)

	// Now and Sleep are the clock; tests replace them before the pass starts. Sleep returns ctx's error as soon
	// as ctx is done.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error

	mu        sync.Mutex
	tier      Tier
	steps     int           // loop items passed at L1
	running   int           // model calls admitted and not yet done
	freed     chan struct{} // closed and replaced whenever a call is done
	eases     int
	holds     int
	reasons   map[string]int
	holding   int       // waits in progress
	since     time.Time // when the first of them began
	waited    time.Duration
	l2        episode // the L2 episode being waited out
	suspended bool
	suspend   context.CancelCauseFunc // ends the attached pass; nil: not attached
}

// episode is one stretch of L2 as the pass's waits see it: it opens with the first wait and ends with the first answer
// below L2. Everything counted or logged about a pause is kept here, once for all the calls waiting in it.
type episode struct {
	since  time.Time // zero: none
	logged time.Time
	memory bool // the host was short of memory at some point of it
	seen   map[string]bool
}

// NewGovernor governs a pass that makes up to concurrency model calls at once. logf may be nil.
func NewGovernor(src Source, concurrency int, logf func(format string, args ...any)) *Governor {
	return &Governor{src: src, base: max(concurrency, 1), logf: logf, Now: time.Now, Sleep: sleepCtx,
		freed: make(chan struct{}), reasons: map[string]int{}}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type ctxKey struct{}

// With marks ctx as a governed pass's: Checkpoint and Elevated act on g.
func With(ctx context.Context, g *Governor) context.Context {
	return context.WithValue(ctx, ctxKey{}, g)
}

// Attach marks ctx as With does and lets the governor end it: a pause that outlasts its bound cancels the returned
// context with ErrSuspended as its cause (see Suspended). stop releases the context.
func (g *Governor) Attach(ctx context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(ctx)
	g.mu.Lock()
	g.suspend = cancel
	g.mu.Unlock()
	return With(ctx, g), func() { cancel(nil) }
}

// Suspended says whether ctx ended because its governor suspended the pass, not because its parent did.
func Suspended(ctx context.Context) bool { return errors.Is(context.Cause(ctx), ErrSuspended) }

// From is the governor ctx carries, nil when the work is not governed (every method of a nil governor is a no-op).
func From(ctx context.Context) *Governor {
	g, _ := ctx.Value(ctxKey{}).(*Governor)
	return g
}

// Quiet says, without calling the hub, that a safe point reached with ctx has nothing to wait for. A caller
// holding a lock asks this first and lets the lock go only when it may have to wait or ask.
func Quiet(ctx context.Context) bool {
	g := From(ctx)
	if g == nil {
		return true
	}
	p, ok := g.src.(interface{ Peek() (Reading, bool) })
	if !ok {
		return false
	}
	r, fresh := p.Peek()
	return fresh && r.Tier == L0
}

// Checkpoint is a safe point of the pass (a stage boundary, before a batch write): at L0 it returns at once, at L1
// after a short gap, and at L2 when the pressure has come down. The caller holds no lock the foreground needs. The
// error is ctx's, or ErrSuspended when the pause outlasted its bound.
func Checkpoint(ctx context.Context) error { return checkpoint(ctx, false) }

// Step is the safe point of a reading loop, before each item: like Checkpoint, but at L1 the gap is taken only once
// per batch of items.
func Step(ctx context.Context) error { return checkpoint(ctx, true) }

func checkpoint(ctx context.Context, item bool) error {
	g := From(ctx)
	if g == nil {
		return ctx.Err()
	}
	switch r := g.read(ctx); r.Tier {
	case L1:
		if item && !g.batchStart() {
			return ctx.Err()
		}
		return g.ease(ctx, r)
	case L2:
		_, err := g.hold(ctx, r)
		return err
	}
	return ctx.Err()
}

// batchStart says whether this loop item opens a batch.
func (g *Governor) batchStart() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.steps++
	return g.steps%scanBatch == 1
}

// read is the current reading; a change of tier is logged, once.
func (g *Governor) read(ctx context.Context) Reading {
	r := g.src.Read(ctx)
	if ctx.Err() != nil {
		return r // not an answer about the host
	}
	g.mu.Lock()
	was := g.tier
	g.tier = r.Tier
	if r.Tier != L2 {
		g.l2 = episode{}
	}
	g.mu.Unlock()
	if was != r.Tier {
		g.log("host pressure %s -> %s (reasons: %s)", was, r.Tier, strings.Join(r.Reasons, ","))
	}
	return r
}

func (g *Governor) log(format string, args ...any) {
	if g.logf != nil {
		g.logf(format, args...)
	}
}

// wait sleeps d, or less when ctx ends, and counts the time.
func (g *Governor) wait(ctx context.Context, d time.Duration) error {
	defer g.held()()
	if err := ctx.Err(); err != nil {
		return err
	}
	return g.Sleep(ctx, d)
}

// held counts the time from now until the returned func is called as held back; overlapping waits count once.
func (g *Governor) held() (end func()) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holding == 0 {
		g.since = g.Now()
	}
	g.holding++
	return func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.holding--; g.holding == 0 {
			g.waited += g.Now().Sub(g.since)
		}
	}
}

func easeFor(r Reading) time.Duration { return min(max(r.RetryAfter, easeMin), easeMax) }

func holdFor(r Reading) time.Duration {
	if r.RetryAfter <= 0 {
		return holdDefault
	}
	return min(max(r.RetryAfter, holdMin), holdMax)
}

func (g *Governor) ease(ctx context.Context, r Reading) error {
	g.mu.Lock()
	g.eases++
	for _, reason := range r.Reasons {
		g.reasons[reason]++
	}
	g.mu.Unlock()
	return g.wait(ctx, easeFor(r))
}

// hold waits in steps until the tier is no longer L2, and returns the reading that ended the wait. The caller acts
// on that reading rather than asking again, so a pressure that comes and goes cannot keep it waiting for ever. An
// episode that outlasts its bound suspends the pass instead.
func (g *Governor) hold(ctx context.Context, r Reading) (Reading, error) {
	for r.Tier == L2 {
		left, grace := g.pause(r)
		if left <= 0 {
			return r, g.giveUp(ctx, r, grace)
		}
		if err := g.wait(ctx, min(holdFor(r), left)); err != nil {
			return r, err
		}
		r = g.read(ctx)
		if err := ctx.Err(); err != nil {
			return r, err
		}
	}
	return r, nil
}

// pause books a wait at the L2 reading r into the episode: how long the episode may still be waited out in place, and
// how long the calls already out are then given.
func (g *Governor) pause(r Reading) (left, grace time.Duration) {
	g.mu.Lock()
	now := g.Now()
	if g.l2.since.IsZero() {
		g.l2 = episode{since: now, logged: now, seen: map[string]bool{}}
		g.holds++
	}
	for _, reason := range r.Reasons {
		if !g.l2.seen[reason] {
			g.l2.seen[reason] = true
			g.reasons[reason]++
		}
		g.l2.memory = g.l2.memory || reason == memReason
	}
	after, grace := suspendAfter, suspendGrace
	if g.l2.memory {
		after, grace = memSuspendAfter, memSuspendGrace
	}
	age := now.Sub(g.l2.since)
	still := now.Sub(g.l2.logged) >= holdLogEvery
	if still {
		g.l2.logged = now
	}
	g.mu.Unlock()
	if still {
		g.log("host pressure still L2 after %s (reasons: %s)", age.Round(time.Second), strings.Join(r.Reasons, ","))
	}
	return after - age, grace
}

// giveUp ends the attached pass with ErrSuspended once the calls already out are over (or grace has passed). The error
// is that of ctx when it has ended, as any stop of the pass, and ErrSuspended otherwise.
func (g *Governor) giveUp(ctx context.Context, r Reading, grace time.Duration) error {
	g.finishCalls(ctx, grace)
	if err := ctx.Err(); err != nil {
		return err
	}
	g.mu.Lock()
	first, suspend := !g.suspended, g.suspend
	g.suspended = true
	g.mu.Unlock()
	if first {
		g.log("host pressure L2 too long to wait out in place: suspending the pass (reasons: %s)", strings.Join(r.Reasons, ","))
	}
	if suspend != nil {
		suspend(ErrSuspended)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return ErrSuspended
}

// finishCalls waits until no admitted call is out, for at most grace: what a call answers is kept by the pass's
// checkpoint, while ending the pass under it would have the call asked again.
func (g *Governor) finishCalls(ctx context.Context, grace time.Duration) {
	var over chan struct{}
	for {
		g.mu.Lock()
		running, freed := g.running, g.freed
		g.mu.Unlock()
		if running == 0 {
			return
		}
		if over == nil {
			defer g.held()()
			timer, stop := context.WithCancel(ctx)
			defer stop()
			over = make(chan struct{})
			go func(over chan<- struct{}) {
				defer close(over)
				_ = g.Sleep(timer, grace)
			}(over)
		}
		select {
		case <-freed:
		case <-over:
			return
		}
	}
}

// limit is how many model calls may be out at tier t (0: no limit of the governor's own).
func (g *Governor) limit(t Tier) int {
	if t == L0 {
		return 0
	}
	return max(g.base/2, 1)
}

// Admit is the safe point before a new model call (it is the model package's Gate). At L1 half as many calls may be
// out, spaced by a gap; at L2 none is admitted. A pause leaves calls already out alone. done gives the place back.
func (g *Governor) Admit(ctx context.Context) (done func(), err error) {
	if g == nil {
		return func() {}, ctx.Err()
	}
	r := g.read(ctx)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if r.Tier == L2 {
			if r, err = g.hold(ctx, r); err != nil {
				return nil, err
			}
		}
		g.mu.Lock()
		freed := g.freed
		limit := g.limit(r.Tier)
		ok := limit == 0 || g.running < limit
		if ok {
			g.running++
		}
		g.mu.Unlock()
		if !ok {
			if err := g.awaitPlace(ctx, freed, easeFor(r)); err != nil {
				return nil, err
			}
			r = g.read(ctx)
			continue
		}
		done = sync.OnceFunc(g.done)
		if r.Tier == L0 {
			return done, nil
		}
		if err := g.ease(ctx, r); err != nil {
			done()
			return nil, err
		}
		r = g.read(ctx)
		if err := ctx.Err(); err != nil {
			done()
			return nil, err
		}
		if r.Tier == L2 {
			done() // the pressure rose during the gap: wait without keeping a place
			continue
		}
		return done, nil
	}
}

// awaitPlace waits until a call is over, or until it is time to look at the pressure again.
func (g *Governor) awaitPlace(ctx context.Context, freed <-chan struct{}, again time.Duration) error {
	defer g.held()()
	t := time.NewTimer(again)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-freed:
	case <-t.C:
	}
	return nil
}

func (g *Governor) done() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.running--
	close(g.freed)
	g.freed = make(chan struct{})
}

// Waited is the wall time in which something of the pass was held back, the current wait included. A pass with a
// time budget of its own does not count it against the budget.
func (g *Governor) Waited() time.Duration {
	if g == nil {
		return 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.waitedLocked()
}

func (g *Governor) waitedLocked() time.Duration {
	d := g.waited
	if g.holding > 0 {
		d += g.Now().Sub(g.since)
	}
	return d
}

// Stats is what the pass gave way to so far, taken at one moment.
func (g *Governor) Stats() Stats {
	if g == nil {
		return Stats{}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	s := Stats{Eases: g.eases, Holds: g.holds, Waited: g.waitedLocked(), Reasons: maps.Clone(g.reasons)}
	if g.suspended {
		s.Suspended = 1
	}
	return s
}

// Summary is one line for the log, "" when the pass never gave way.
func (g *Governor) Summary() string {
	s := g.Stats()
	if s.Eases == 0 && s.Holds == 0 {
		return ""
	}
	var reasons []string
	for _, k := range slices.Sorted(maps.Keys(s.Reasons)) {
		reasons = append(reasons, fmt.Sprintf("%s=%d", k, s.Reasons[k]))
	}
	return fmt.Sprintf("l1_yields=%d l2_pauses=%d suspended=%d wait_ms=%d reasons=%s",
		s.Eases, s.Holds, s.Suspended, s.Waited.Milliseconds(), strings.Join(reasons, ","))
}
