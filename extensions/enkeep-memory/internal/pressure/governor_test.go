package pressure

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// dial is a settable source.
type dial struct {
	mu    sync.Mutex
	r     Reading
	reads int
	onN   map[int]Reading // the reading takes this value from the n-th read on
}

func (d *dial) set(r Reading) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.r = r
}

func (d *dial) Read(context.Context) Reading {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reads++
	if r, ok := d.onN[d.reads]; ok {
		d.r = r
	}
	return d.r
}

// recordedSleeps replaces the governor's sleep with one that only records and advances the clock.
func recordedSleeps(g *Governor) *[]time.Duration {
	clock := &fakeClock{cur: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	var mu sync.Mutex
	got := &[]time.Duration{}
	g.Now = clock.now
	g.Sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		*got = append(*got, d)
		mu.Unlock()
		clock.add(d)
		return ctx.Err()
	}
	return got
}

func TestCheckpointAtL0DoesNotWait(t *testing.T) {
	g := NewGovernor(&dial{}, 4, nil)
	slept := recordedSleeps(g)
	ctx := With(context.Background(), g)
	for range 100 {
		if err := Checkpoint(ctx); err != nil {
			t.Fatal(err)
		}
		done, err := g.Admit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer done() // never released in the loop: L0 has no limit of its own
	}
	if len(*slept) != 0 || g.Summary() != "" {
		t.Fatalf("L0 waited: %v %q", *slept, g.Summary())
	}
}

func TestUngovernedContextIsANoOp(t *testing.T) {
	ctx := context.Background()
	if err := Checkpoint(ctx); err != nil || Step(ctx) != nil || !Quiet(ctx) {
		t.Fatal("an ungoverned context waited")
	}
	var g *Governor
	if g.Waited() != 0 || g.Stats().Holds != 0 || g.Summary() != "" {
		t.Fatal("nil governor is not empty")
	}
}

func TestCheckpointClampsTheWaits(t *testing.T) {
	cases := []struct {
		tier        Tier
		hint, waits time.Duration
	}{
		{L1, 0, 500 * time.Millisecond},
		{L1, 100 * time.Millisecond, 500 * time.Millisecond},
		{L1, 2 * time.Second, 2 * time.Second},
		{L1, time.Minute, 5 * time.Second},
		{L2, 0, 5 * time.Second},
		{L2, 100 * time.Millisecond, 2 * time.Second},
		{L2, 7 * time.Second, 7 * time.Second},
		{L2, time.Hour, 30 * time.Second},
	}
	for _, tc := range cases {
		// L2 falls to L0 at the second read, so exactly one step is waited.
		src := &dial{onN: map[int]Reading{1: {Tier: tc.tier, RetryAfter: tc.hint}, 2: {}}}
		g := NewGovernor(src, 4, nil)
		slept := recordedSleeps(g)
		if err := Checkpoint(With(context.Background(), g)); err != nil {
			t.Fatal(err)
		}
		if len(*slept) != 1 || (*slept)[0] != tc.waits {
			t.Errorf("%v hint %v slept %v, want %v", tc.tier, tc.hint, *slept, tc.waits)
		}
	}
}

func TestHoldResumesWhenThePressureFalls(t *testing.T) {
	high := Reading{Tier: L2, Reasons: []string{"io_psi"}}
	for _, after := range []Tier{L0, L1} {
		src := &dial{onN: map[int]Reading{1: high, 18: {Tier: after}}}
		logs := &logBook{}
		g := NewGovernor(src, 4, logs.logf)
		slept := recordedSleeps(g)
		if err := Checkpoint(With(context.Background(), g)); err != nil {
			t.Fatal(err)
		}
		s := g.Stats()
		if len(*slept) != 17 || s.Holds != 1 || s.Eases != 0 || s.Waited != 17*holdDefault || s.Reasons["io_psi"] != 1 {
			t.Fatalf("after %v: sleeps=%d stats=%+v", after, len(*slept), s)
		}
		// One line per change of tier and one every holdLogEvery, never one per look.
		if n := logs.count("->"); n != 2 {
			t.Fatalf("tier lines = %d", n)
		}
		if n := logs.count("still L2"); n != 1 {
			t.Fatalf("still-waiting lines = %d", n)
		}
		if !strings.HasPrefix(g.Summary(), "l1_yields=0 l2_pauses=1 suspended=0 wait_ms=85000 reasons=io_psi=1") {
			t.Fatalf("summary = %q", g.Summary())
		}
	}
}

func TestCancelEndsAWaitAtOnce(t *testing.T) {
	for _, tier := range []Tier{L1, L2} {
		for name, wait := range map[string]func(context.Context, *Governor) error{
			"checkpoint": func(ctx context.Context, _ *Governor) error { return Checkpoint(ctx) },
			"admit": func(ctx context.Context, g *Governor) error {
				_, err := g.Admit(ctx)
				return err
			},
		} {
			// The real sleep, with the longest hint: only the cancel can end it in time.
			g := NewGovernor(&dial{r: Reading{Tier: tier, RetryAfter: time.Hour}}, 4, nil)
			ctx, cancel := context.WithCancel(With(context.Background(), g))
			got := make(chan error, 1)
			go func() { got <- wait(ctx, g) }()
			time.Sleep(20 * time.Millisecond)
			start := time.Now()
			cancel()
			select {
			case err := <-got:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("%v %s: %v", tier, name, err)
				}
			case <-time.After(time.Second):
				t.Fatalf("%v %s: still waiting %v after the cancel", tier, name, time.Since(start))
			}
			g.mu.Lock()
			running := g.running
			g.mu.Unlock()
			if running != 0 {
				t.Fatalf("%v %s: a canceled wait kept a place", tier, name)
			}
		}
	}
}

func TestAdmitHalvesTheCallsAtL1WithoutTouchingThoseOut(t *testing.T) {
	src := &dial{}
	g := NewGovernor(src, 4, nil)
	recordedSleeps(g)
	ctx := With(context.Background(), g)
	var out []func()
	for range 4 {
		done, err := g.Admit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, done)
	}
	src.set(Reading{Tier: L1})
	admitted := make(chan func(), 1)
	go func() {
		done, err := g.Admit(ctx)
		if err == nil {
			admitted <- done
		}
	}()
	// Four are out and the limit is two: the fifth waits until fewer than two remain.
	for i, done := range out[:3] {
		done()
		done() // a second done is nothing
		if i < 2 {
			select {
			case <-admitted:
				t.Fatalf("admitted with %d still out", 3-i)
			case <-time.After(30 * time.Millisecond):
			}
		}
	}
	select {
	case done := <-admitted:
		done()
	case <-time.After(5 * time.Second):
		t.Fatal("not admitted with one call out")
	}
	out[3]()
	if g.limit(L1) != 2 || NewGovernor(src, 1, nil).limit(L1) != 1 || NewGovernor(src, 0, nil).limit(L1) != 1 {
		t.Fatal("the L1 limit is half, at least one")
	}
}

func TestAdmitUnderConcurrency(t *testing.T) {
	for _, tier := range []Tier{L0, L1} {
		src := &dial{r: Reading{Tier: tier}}
		g := NewGovernor(src, 4, nil)
		g.Sleep = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
		ctx := With(context.Background(), g)
		var cur, peak atomic.Int64
		var wg sync.WaitGroup
		for range 64 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				done, err := g.Admit(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				n := cur.Add(1)
				for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
				}
				time.Sleep(time.Millisecond)
				cur.Add(-1)
				done()
				_ = g.Stats()
			}()
		}
		wg.Wait()
		if tier == L1 && peak.Load() > 2 {
			t.Fatalf("L1 peak = %d", peak.Load())
		}
		if g.running != 0 {
			t.Fatalf("running = %d", g.running)
		}
	}
}

func TestAdmitSignsNothingAtL2(t *testing.T) {
	// The tier rises during the L1 gap: the call gives its place back and waits for the pressure to fall.
	src := &dial{onN: map[int]Reading{1: {Tier: L1}, 2: {Tier: L2}, 6: {}}}
	g := NewGovernor(src, 4, nil)
	slept := recordedSleeps(g)
	done, err := g.Admit(With(context.Background(), g))
	if err != nil {
		t.Fatal(err)
	}
	done()
	if src.reads < 6 || len(*slept) < 3 || g.Stats().Holds != 1 {
		t.Fatalf("reads=%d sleeps=%v stats=%+v", src.reads, *slept, g.Stats())
	}
}

func TestStepTakesOneGapPerBatchAtL1(t *testing.T) {
	g := NewGovernor(&dial{r: Reading{Tier: L1}}, 4, nil)
	slept := recordedSleeps(g)
	ctx := With(context.Background(), g)
	for range 3*scanBatch + 1 {
		if err := Step(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(*slept) != 4 || g.Stats().Eases != 4 {
		t.Fatalf("sleeps = %d, stats = %+v", len(*slept), g.Stats())
	}
	// A boundary between batches always takes its gap.
	if err := Checkpoint(ctx); err != nil || len(*slept) != 5 {
		t.Fatalf("err = %v sleeps = %d", err, len(*slept))
	}
}

func TestQuietNeedsAFreshL0(t *testing.T) {
	h := &stubHub{body: `{"tier":"L0"}`}
	c, clock, _ := newTestClient(h)
	ctx := With(context.Background(), NewGovernor(c, 4, nil))
	if Quiet(ctx) || h.calls.Load() != 0 {
		t.Fatal("an empty cache is quiet, or Quiet called the hub")
	}
	c.Read(ctx)
	if !Quiet(ctx) {
		t.Fatal("a fresh L0 is not quiet")
	}
	clock.add(DefaultTTL)
	if Quiet(ctx) {
		t.Fatal("a stale L0 is quiet")
	}
	h.set(`{"tier":"L1"}`, nil)
	c.Read(ctx)
	if Quiet(ctx) || h.calls.Load() != 2 {
		t.Fatal("L1 is quiet")
	}
}

// A pressure that is high on two looks of every three must still let calls through.
func TestAdmitProgressesUnderFlappingPressure(t *testing.T) {
	var reads atomic.Int64
	src := sourceFunc(func() Reading {
		if reads.Add(1)%3 != 0 {
			return Reading{Tier: L2}
		}
		return Reading{}
	})
	g := NewGovernor(src, 4, nil)
	recordedSleeps(g)
	ctx := With(context.Background(), g)
	for range 100 {
		done, err := g.Admit(ctx)
		if err != nil {
			t.Fatal(err)
		}
		done()
	}
	if g.Stats().Holds != 100 || reads.Load() != 300 {
		t.Fatalf("holds = %d reads = %d", g.Stats().Holds, reads.Load())
	}
}

type sourceFunc func() Reading

func (f sourceFunc) Read(context.Context) Reading { return f() }
