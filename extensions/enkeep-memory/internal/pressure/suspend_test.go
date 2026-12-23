package pressure

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func total(ds []time.Duration) (sum time.Duration) {
	for _, d := range ds {
		sum += d
	}
	return sum
}

// attached is a governor over src with a recorded clock and the context it may end.
func attached(t *testing.T, src Source, logs *logBook) (*Governor, context.Context, *[]time.Duration) {
	t.Helper()
	var logf func(string, ...any)
	if logs != nil {
		logf = logs.logf
	}
	g := NewGovernor(src, 4, logf)
	slept := recordedSleeps(g)
	ctx, stop := g.Attach(context.Background())
	t.Cleanup(stop)
	return g, ctx, slept
}

func TestAPauseThatLastsSuspendsThePass(t *testing.T) {
	cases := []struct {
		name    string
		src     *dial
		inPlace time.Duration
	}{
		{"any reason", &dial{r: Reading{Tier: L2, Reasons: []string{"fg_active"}}}, suspendAfter},
		{"short of memory", &dial{r: Reading{Tier: L2, Reasons: []string{"mem_soft_limit"}}}, memSuspendAfter},
		{"a long hint does not stretch it", &dial{r: Reading{Tier: L2, RetryAfter: 25 * time.Second}}, suspendAfter},
		// Memory runs short 65s into the episode: what was waited already is over the shorter bound.
		{"memory runs short meanwhile", &dial{r: Reading{Tier: L2}, onN: map[int]Reading{14: {Tier: L2, Reasons: []string{"mem_soft_limit"}}}}, 65 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := &logBook{}
			g, ctx, slept := attached(t, tc.src, logs)
			err := Checkpoint(ctx)
			if !errors.Is(err, context.Canceled) || !Suspended(ctx) || !errors.Is(context.Cause(ctx), ErrSuspended) {
				t.Fatalf("err = %v cause = %v", err, context.Cause(ctx))
			}
			s := g.Stats()
			if total(*slept) != tc.inPlace || s.Waited != tc.inPlace || s.Holds != 1 || s.Suspended != 1 {
				t.Fatalf("slept %v, stats %+v, want %v in place", total(*slept), s, tc.inPlace)
			}
			if logs.count("suspending the pass") != 1 {
				t.Fatalf("suspension lines = %d", logs.count("suspending the pass"))
			}
			// Every later safe point of the ended pass returns at once.
			if _, err := g.Admit(ctx); !errors.Is(err, context.Canceled) || total(*slept) != tc.inPlace {
				t.Fatalf("admit after the end: %v, slept %v", err, total(*slept))
			}
		})
	}
}

func TestAnUnattachedPauseEndsWithErrSuspended(t *testing.T) {
	g := NewGovernor(&dial{r: Reading{Tier: L2}}, 4, nil)
	recordedSleeps(g)
	if err := Checkpoint(With(context.Background(), g)); !errors.Is(err, ErrSuspended) {
		t.Fatalf("err = %v", err)
	}
}

func TestAnEpisodeStartsOverAfterThePressureFell(t *testing.T) {
	high := Reading{Tier: L2, Reasons: []string{"load_avg"}}
	src := &dial{r: high, onN: map[int]Reading{11: {}, 12: high, 22: {}}}
	g, ctx, slept := attached(t, src, nil)
	for range 2 {
		if err := Checkpoint(ctx); err != nil {
			t.Fatal(err)
		}
	}
	s := g.Stats()
	if total(*slept) != 100*time.Second || s.Holds != 2 || s.Reasons["load_avg"] != 2 || s.Suspended != 0 || ctx.Err() != nil {
		t.Fatalf("slept %v stats %+v", total(*slept), s)
	}
}

func TestOneEpisodeIsCountedOnceForAllItsWaiters(t *testing.T) {
	const waiters = 32
	src := &dial{r: Reading{Tier: L2, Reasons: []string{"db_fg_pool"}}}
	logs := &logBook{}
	g := NewGovernor(src, 4, logs.logf)
	var waiting atomic.Int64
	all, release := make(chan struct{}), make(chan struct{})
	clock := &fakeClock{cur: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	g.Now = clock.now
	g.Sleep = func(context.Context, time.Duration) error {
		if waiting.Add(1) == waiters {
			close(all)
		}
		<-release
		return nil
	}
	ctx, stop := g.Attach(context.Background())
	defer stop()
	var wg sync.WaitGroup
	for range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := Checkpoint(ctx); err != nil {
				t.Error(err)
			}
		}()
	}
	<-all
	src.set(Reading{})
	clock.add(time.Second)
	close(release)
	wg.Wait()
	s := g.Stats()
	if s.Holds != 1 || s.Reasons["db_fg_pool"] != 1 || s.Waited != time.Second || logs.count("->") != 2 {
		t.Fatalf("stats %+v, tier lines %d", s, logs.count("->"))
	}
}

// heldCall admits one call at L0, then raises the pressure. Its sleeps are recorded, but the one that bounds the wait
// for calls still out lasts until it is stopped, and says that it began.
func heldCall(t *testing.T) (g *Governor, ctx context.Context, done func(), inGrace chan struct{}) {
	t.Helper()
	src := &dial{}
	g = NewGovernor(src, 4, nil)
	recordedSleeps(g)
	recorded := g.Sleep
	inGrace = make(chan struct{}, 1)
	g.Sleep = func(ctx context.Context, d time.Duration) error {
		if d != suspendGrace {
			return recorded(ctx, d)
		}
		inGrace <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	ctx, stop := g.Attach(context.Background())
	t.Cleanup(stop)
	done, err := g.Admit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	src.set(Reading{Tier: L2})
	return g, ctx, done, inGrace
}

func TestACallAlreadyOutIsLetEndBeforeThePassIsSuspended(t *testing.T) {
	_, ctx, done, inGrace := heldCall(t)
	got := make(chan error, 1)
	go func() { got <- Checkpoint(ctx) }()
	<-inGrace
	if ctx.Err() != nil {
		t.Fatal("the pass ended under a call still out")
	}
	done()
	if err := <-got; !errors.Is(err, context.Canceled) || !Suspended(ctx) {
		t.Fatalf("err = %v suspended = %v", err, Suspended(ctx))
	}
}

func TestACallThatOutlastsTheGraceDoesNotHoldThePass(t *testing.T) {
	src := &dial{}
	g, ctx, slept := attached(t, src, nil)
	done, err := g.Admit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	src.set(Reading{Tier: L2})
	if err := Checkpoint(ctx); !errors.Is(err, context.Canceled) || !Suspended(ctx) {
		t.Fatalf("err = %v", err)
	}
	if got := total(*slept); got != suspendAfter+suspendGrace {
		t.Fatalf("slept %v", got)
	}
}

func TestAStopDuringTheGraceIsNotASuspension(t *testing.T) {
	g, governed, done, inGrace := heldCall(t)
	defer done()
	ctx, cancel := context.WithCancel(governed)
	got := make(chan error, 1)
	go func() { got <- Checkpoint(ctx) }()
	<-inGrace
	cancel()
	if err := <-got; !errors.Is(err, context.Canceled) || Suspended(ctx) || g.Stats().Suspended != 0 {
		t.Fatalf("err = %v suspended = %v", err, Suspended(ctx))
	}
}

func TestAdmitReturnsTheStopThatCameDuringItsGap(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var reads atomic.Int64
	g := NewGovernor(sourceFunc(func() Reading {
		if reads.Add(1) == 2 {
			cancel() // the look after the gap finds the pass stopped
		}
		return Reading{Tier: L1}
	}), 4, nil)
	recordedSleeps(g)
	done, err := g.Admit(With(ctx, g))
	if done != nil || !errors.Is(err, context.Canceled) || g.running != 0 {
		t.Fatalf("done = %v err = %v running = %d", done != nil, err, g.running)
	}
}

// The tier swings between all three levels while calls, loops and readers of the stats run together.
func TestConcurrentWaitsUnderAnOscillatingPressure(t *testing.T) {
	var reads atomic.Int64
	g := NewGovernor(sourceFunc(func() Reading {
		switch reads.Add(1) / 7 % 3 {
		case 1:
			return Reading{Tier: L1, Reasons: []string{"load_avg"}}
		case 2:
			return Reading{Tier: L2, Reasons: []string{"io_psi"}}
		}
		return Reading{}
	}), 4, func(string, ...any) {})
	g.Sleep = func(ctx context.Context, _ time.Duration) error { return sleepCtx(ctx, 50*time.Microsecond) }
	ctx, stop := g.Attach(context.Background())
	defer stop()
	var wg sync.WaitGroup
	for worker := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				switch worker % 4 {
				case 0:
					if err := Checkpoint(ctx); err != nil {
						t.Error(err)
					}
				case 1:
					if err := Step(ctx); err != nil {
						t.Error(err)
					}
				default:
					done, err := g.Admit(ctx)
					if err != nil {
						t.Error(err)
						return
					}
					done()
				}
				_, _, _ = g.Stats(), g.Waited(), g.Summary()
			}
		}()
	}
	wg.Wait()
	if g.running != 0 || g.holding != 0 || ctx.Err() != nil {
		t.Fatalf("running = %d holding = %d err = %v", g.running, g.holding, ctx.Err())
	}
}
