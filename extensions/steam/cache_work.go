package main

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

const cacheDebounce = 200 * time.Millisecond

// cacheWork owns the background jobs of one extension run.
type cacheWork struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	closed bool
	wg     sync.WaitGroup

	notify func(string) error
	views  atomic.Uint32
	push   cacheBatch
}

func (w *cacheWork) init(parent context.Context, notify func(string) error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.closed {
		w.ctx, w.cancel = context.WithCancel(parent)
		w.notify = notify
	}
}

func (w *cacheWork) start(run func(context.Context)) bool {
	if w == nil {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || w.ctx == nil || w.ctx.Err() != nil {
		return false
	}
	w.wg.Go(func() { run(w.ctx) })
	return true
}

func (w *cacheWork) close() {
	w.mu.Lock()
	w.closed = true
	if w.cancel != nil {
		w.cancel()
	}
	w.mu.Unlock()
	w.wg.Wait()
}

const (
	invalidatePage uint32 = 1 << iota
	invalidateSummary
	invalidateAll
)

func (w *cacheWork) invalidate(views uint32) {
	if w == nil || w.notify == nil {
		return
	}
	w.views.Or(views)
	w.push.schedule(w, func(ctx context.Context) {
		pending := w.views.Swap(0)
		if ctx.Err() != nil {
			return
		}
		if pending&invalidateAll != 0 {
			_ = w.notify("")
			return
		}
		if pending&invalidatePage != 0 {
			_ = w.notify(extensionID)
		}
		if pending&invalidateSummary != 0 {
			_ = w.notify(summaryID)
		}
	})
}

// cacheBatch collects a burst of requests into one job and serializes its runs.
// A queued disk write can flush on cancellation. Network and UI jobs honor ctx.
type cacheBatch struct {
	mu      sync.Mutex
	running bool
	pending bool
}

func (b *cacheBatch) schedule(w *cacheWork, run func(context.Context)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pending = true
	if !b.running {
		b.running = w.start(func(ctx context.Context) {
			for {
				timer := time.NewTimer(cacheDebounce)
				select {
				case <-timer.C:
				case <-ctx.Done():
					timer.Stop()
				}

				b.mu.Lock()
				b.pending = false
				b.mu.Unlock()
				run(ctx)

				b.mu.Lock()
				if !b.pending {
					b.running = false
					b.mu.Unlock()
					return
				}
				b.mu.Unlock()
			}
		})
	}
}
