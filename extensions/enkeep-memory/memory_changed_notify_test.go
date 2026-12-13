package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
)

func memoryNotifyTestContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func newCoalescingMemoryNotifier(t *testing.T, sender memoryChangedSendFunc) *memoryChangedNotifier {
	t.Helper()
	n := &memoryChangedNotifier{debounce: time.Hour}
	n.setSender(sender)
	t.Cleanup(n.close)
	return n
}

func TestMemoryChangedParamsWireFormat(t *testing.T) {
	params := memoryChangedParams{
		Contribution:   memorySourceID,
		DataGeneration: 42,
		Reason:         "mark_wrong",
	}
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	const want = `{"contribution":"memory","data_generation":42,"reason":"mark_wrong"}`
	if got := string(raw); got != want {
		t.Fatalf("payload = %s, want %s", got, want)
	}

	empty, err := json.Marshal(memoryChangedParams{})
	if err != nil {
		t.Fatalf("marshal empty params: %v", err)
	}
	if got := string(empty); got != `{}` {
		t.Fatalf("empty payload = %s, want {}", got)
	}
}

func TestMemoryChangedContributionDeclared(t *testing.T) {
	if memorySourceID != "memory" {
		t.Fatalf("memorySourceID = %q, want memory", memorySourceID)
	}
	raw, err := os.ReadFile("persona-extension.json")
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	var manifest struct {
		Contributes struct {
			MemorySources []struct {
				ID string `json:"id"`
			} `json:"memory_sources"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	for _, src := range manifest.Contributes.MemorySources {
		if src.ID == memorySourceID {
			return
		}
	}
	t.Fatalf("manifest does not declare memory_sources id %q", memorySourceID)
}

func TestMemoryChangedGenerationMonotonic(t *testing.T) {
	var got []memoryChangedParams
	n := newCoalescingMemoryNotifier(t, func(p memoryChangedParams) error {
		got = append(got, p)
		return nil
	})
	ctx := memoryNotifyTestContext(t)

	for want := uint64(1); want <= 12; want++ {
		n.notify(nil, "delta")
		if !n.flush(ctx) {
			t.Fatalf("flush timed out at generation %d", want)
		}
	}
	if len(got) != 12 {
		t.Fatalf("sent %d events, want 12", len(got))
	}
	for i, p := range got {
		want := uint64(i + 1)
		if p.DataGeneration != want {
			t.Fatalf("event %d generation = %d, want %d", i, p.DataGeneration, want)
		}
		if p.Contribution != "memory" {
			t.Fatalf("event %d contribution = %q", i, p.Contribution)
		}
		if p.Reason != "delta" {
			t.Fatalf("event %d reason = %q, want delta", i, p.Reason)
		}
	}
}

func TestMemoryChangedCoalescesBurstToLatestGeneration(t *testing.T) {
	var calls atomic.Int32
	var last memoryChangedParams
	n := newCoalescingMemoryNotifier(t, func(p memoryChangedParams) error {
		calls.Add(1)
		last = p
		return nil
	})
	ctx := memoryNotifyTestContext(t)

	const changes = 25
	for i := 0; i < changes; i++ {
		n.notify(nil, "rule_update")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("sender called %d times before debounce elapsed", got)
	}
	if got := n.generation.Load(); got != changes {
		t.Fatalf("generation = %d, want %d", got, changes)
	}
	if !n.flush(ctx) {
		t.Fatal("flush timed out")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("sender called %d times for one burst, want 1", got)
	}
	if last.DataGeneration != changes {
		t.Fatalf("sent generation = %d, want latest %d", last.DataGeneration, changes)
	}
	if last.Reason != "rule_update" {
		t.Fatalf("sent reason = %q, want rule_update", last.Reason)
	}
}

func TestMemoryChangedConcurrentNotify(t *testing.T) {
	var calls atomic.Int32
	var lastGen atomic.Uint64
	n := newCoalescingMemoryNotifier(t, func(p memoryChangedParams) error {
		calls.Add(1)
		lastGen.Store(p.DataGeneration)
		return nil
	})

	const goroutines = 12
	const each = 50
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for g := 0; g < goroutines; g++ {
		go func() {
			defer wg.Done()
			for i := 0; i < each; i++ {
				n.notify(nil, "delta")
			}
		}()
	}
	wg.Wait()

	const total = goroutines * each
	if got := n.generation.Load(); got != total {
		t.Fatalf("generation = %d, want %d", got, total)
	}
	ctx := memoryNotifyTestContext(t)
	if !n.flush(ctx) {
		t.Fatal("flush timed out")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("sender called %d times, want one coalesced send", got)
	}
	if got := lastGen.Load(); got != total {
		t.Fatalf("sent generation = %d, want %d", got, total)
	}
}

func TestMemoryChangedFailureDoesNotBlockOrSkipLaterEvents(t *testing.T) {
	attempts := 0
	var reasons []string
	n := newCoalescingMemoryNotifier(t, func(p memoryChangedParams) error {
		attempts++
		reasons = append(reasons, p.Reason)
		if attempts == 1 {
			return errors.New("synthetic unavailable hub")
		}
		return nil
	})
	ctx := memoryNotifyTestContext(t)

	done := make(chan struct{})
	go func() {
		n.notify(nil, "mark_wrong")
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("notify blocked the caller")
	}
	if !n.flush(ctx) {
		t.Fatal("first flush timed out")
	}

	n.notify(nil, "rule_update")
	if !n.flush(ctx) {
		t.Fatal("second flush timed out")
	}
	if attempts != 2 {
		t.Fatalf("attempts = %d, want 2", attempts)
	}
	if len(reasons) != 2 || reasons[0] != "mark_wrong" || reasons[1] != "rule_update" {
		t.Fatalf("reasons = %v", reasons)
	}
}

func TestMemoryChangedNilAndUninitializedHubDegrade(t *testing.T) {
	var nilApp *app
	nilApp.notifyMemoryChanged("delta") // must not panic

	var noHub app
	noHub.notifyMemoryChanged("delta")
	if got := noHub.memoryNotify.generation.Load(); got != 0 {
		t.Fatalf("nil hub consumed generation %d", got)
	}

	// ext.Hub{}.p is nil; the production wrapper recovers that panic.
	a := &app{hub: &ext.Hub{}}
	a.memoryNotify.debounce = time.Millisecond
	a.notifyMemoryChanged("mark_wrong")
	ctx := memoryNotifyTestContext(t)
	if !a.memoryNotify.waitIdle(ctx) {
		t.Fatal("uninitialized hub notification did not finish")
	}
	a.memoryNotify.close()
}

func TestInvalidateMemoryCachesDropsLocalStateBeforeSend(t *testing.T) {
	a := &app{}
	a.memCache.gen = 41
	a.memCache.memValid = true
	a.memCache.ppValid = true
	a.memoryNotify.debounce = time.Hour

	var observedGen uint64
	var memValid, ppValid bool
	a.memoryNotify.setSender(func(p memoryChangedParams) error {
		observedGen = a.memCacheGeneration()
		a.memCacheMu.RLock()
		memValid = a.memCache.memValid
		ppValid = a.memCache.ppValid
		a.memCacheMu.RUnlock()
		if p.Reason != "mark_wrong" {
			t.Errorf("reason = %q, want mark_wrong", p.Reason)
		}
		if p.Contribution != "memory" {
			t.Errorf("contribution = %q, want memory", p.Contribution)
		}
		return nil
	})
	t.Cleanup(a.memoryNotify.close)

	a.invalidateMemoryCaches("mark_wrong")
	if got := a.memCacheGeneration(); got != 42 {
		t.Fatalf("local generation after invalidate = %d, want 42", got)
	}
	a.memCacheMu.RLock()
	memValidImmediately := a.memCache.memValid
	ppValidImmediately := a.memCache.ppValid
	a.memCacheMu.RUnlock()
	if memValidImmediately || ppValidImmediately {
		t.Fatalf("local caches still valid immediately after invalidate: mem=%t pp=%t", memValidImmediately, ppValidImmediately)
	}

	ctx := memoryNotifyTestContext(t)
	if !a.memoryNotify.flush(ctx) {
		t.Fatal("flush timed out")
	}
	if observedGen != 42 {
		t.Fatalf("sender observed local generation %d, want 42 (invalidation must precede notify)", observedGen)
	}
	if memValid || ppValid {
		t.Fatalf("sender observed stale valid caches: mem=%t pp=%t", memValid, ppValid)
	}
}

func TestInvalidateRulebookCacheNotifiesRuleUpdate(t *testing.T) {
	a := &app{}
	a.memoryNotify.debounce = time.Hour
	var got []memoryChangedParams
	a.memoryNotify.setSender(func(p memoryChangedParams) error {
		got = append(got, p)
		return nil
	})
	t.Cleanup(a.memoryNotify.close)

	a.invalidateRulebookCache("memory")
	ctx := memoryNotifyTestContext(t)
	if !a.memoryNotify.flush(ctx) {
		t.Fatal("flush timed out")
	}
	if len(got) != 1 {
		t.Fatalf("sent %d events, want 1", len(got))
	}
	if got[0].Reason != "rule_update" {
		t.Fatalf("reason = %q, want rule_update", got[0].Reason)
	}
}

func TestMemoryChangedReasonNormalization(t *testing.T) {
	cases := map[string]string{
		"":                      memoryChangedDefaultReason,
		"   ":                   memoryChangedDefaultReason,
		"mark_wrong":            "mark_wrong",
		"  rule_update  ":       "rule_update",
		strings.Repeat("x", 90): strings.Repeat("x", memoryChangedReasonMax),
	}
	for input, want := range cases {
		if got := normalizeMemoryChangedReason(input); got != want {
			t.Errorf("normalize(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestMemoryChangedCloseCancelsPendingAndLaterNotify(t *testing.T) {
	var calls atomic.Int32
	n := newCoalescingMemoryNotifier(t, func(memoryChangedParams) error {
		calls.Add(1)
		return nil
	})
	ctx := memoryNotifyTestContext(t)

	n.notify(nil, "delta")
	n.close()
	if !n.waitIdle(ctx) {
		t.Fatal("notifier did not become idle after close")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("closed notifier sent %d pending events", got)
	}
	n.notify(nil, "delta")
	if got := n.generation.Load(); got != 1 {
		t.Fatalf("notify after close changed generation to %d", got)
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("notify after close sent %d events", got)
	}
}
