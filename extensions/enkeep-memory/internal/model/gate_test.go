package model

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

type countingGate struct {
	admitted, done atomic.Int64
	err            error
}

func (g *countingGate) Admit(context.Context) (func(), error) {
	if g.err != nil {
		return nil, g.err
	}
	g.admitted.Add(1)
	return func() { g.done.Add(1) }, nil
}

func TestLimiterPassesItsGate(t *testing.T) {
	l := &Limiter{Concurrent: 1, PerMinute: 100}
	g := &countingGate{}
	ctx := WithGate(context.Background(), g)

	release, err := l.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if g.admitted.Load() != 1 || g.done.Load() != 1 {
		t.Fatalf("admitted=%d done=%d", g.admitted.Load(), g.done.Load())
	}

	// A call given up in the queue hands its place at the gate back.
	hold, err := l.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := l.Acquire(cctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	hold()
	if g.admitted.Load() != 2 || g.done.Load() != 2 {
		t.Fatalf("admitted=%d done=%d", g.admitted.Load(), g.done.Load())
	}

	// A call the gate turns away takes no turn.
	g.err = context.Canceled
	if _, err := l.Acquire(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if out, waiting, last := l.Stats(); out != 0 || waiting != 0 || last != 2 {
		t.Fatalf("out=%d waiting=%d lastMinute=%d", out, waiting, last)
	}
}

// A stopped call must not be queued: with a turn free it would take one, and with it one of the minute's.
func TestLimiterGivesNoTurnToAStoppedCall(t *testing.T) {
	l := &Limiter{Concurrent: 4, PerMinute: 100}
	g := &countingGate{}
	ctx, cancel := context.WithCancel(WithGate(context.Background(), g))
	cancel()
	for range 20 {
		if _, err := l.Acquire(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v", err)
		}
	}
	if out, waiting, last := l.Stats(); out != 0 || waiting != 0 || last != 0 {
		t.Fatalf("out=%d waiting=%d lastMinute=%d", out, waiting, last)
	}
	if g.admitted.Load() != 20 || g.done.Load() != 20 {
		t.Fatalf("admitted=%d done=%d", g.admitted.Load(), g.done.Load())
	}
}

func TestWithGateIgnoresANilGate(t *testing.T) {
	var typed *countingGate
	for _, g := range []Gate{nil, typed} {
		l := &Limiter{Concurrent: 1, PerMinute: 10}
		release, err := l.Acquire(WithGate(context.Background(), g))
		if err != nil {
			t.Fatal(err)
		}
		release()
	}
}
