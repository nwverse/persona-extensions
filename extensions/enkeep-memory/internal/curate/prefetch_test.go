package curate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stub"
	"github.com/nwverse/persona/sdk/go/wire"
)

// locked makes the stub safe to call from several goroutines (it counts calls in a map) and counts what it was asked.
type locked struct {
	mu    sync.Mutex
	m     *stub.Model
	steps map[string]int
}

func (l *locked) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.steps == nil {
		l.steps = map[string]int{}
	}
	l.steps[r.Step]++
	return l.m.Complete(ctx, r)
}

// outcome is what a run produced, in a comparable form.
func outcome(t *testing.T, c *Curator) string {
	t.Helper()
	s := c.St.S
	for _, d := range s.Digests {
		slices.Sort(d.Items) // ingest walks the three classes in map order: the order of a digest's items is not stable
	}
	b, err := json.Marshal(map[string]any{"items": s.Items, "digests": s.Digests, "entries": s.Entries,
		"rejections": s.Rejections, "funnel": s.Funnel, "proposals": len(s.Proposals), "graph": s.Graph})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestWorkersSameResultAsSequential: with Workers=4 the daily pass makes its calls concurrently up front and still
// produces exactly the items, digests, memory and graph of the sequential pass; every call the model answered is
// metered once (usage calls = model calls), and the digests are not asked twice.
func TestWorkersSameResultAsSequential(t *testing.T) {
	ctx := context.Background()
	prefetchedCalls := 0
	run := func(workers int) (*Curator, *locked, int) {
		m := &locked{m: &stub.Model{}}
		c, _ := newCurator(t, m, "review")
		c.Workers = workers
		c.Logf = func(format string, args ...any) {
			if strings.HasPrefix(format, "prefetched ") {
				prefetchedCalls += args[0].(int)
			}
		}
		calls := 0
		for _, day := range []string{"2026-11-03", "2026-11-04"} {
			r, err := c.RunDaily(ctx, day, false)
			if err != nil {
				t.Fatal(err)
			}
			calls += r.Counts["model_calls"]
		}
		return c, m, calls
	}
	seq, seqM, seqCalls := run(1)
	if prefetchedCalls != 0 {
		t.Errorf("Workers=1 prefetched %d calls", prefetchedCalls)
	}
	par, parM, parCalls := run(4)
	if prefetchedCalls < parM.steps["daily"] {
		t.Errorf("Workers=4 prefetched %d calls, fewer than the %d digests", prefetchedCalls, parM.steps["daily"])
	}
	if len(seq.St.S.Items) == 0 || len(seq.St.S.Digests) == 0 {
		t.Fatalf("the sample produced nothing: %d items, %d digests", len(seq.St.S.Items), len(seq.St.S.Digests))
	}
	if a, b := outcome(t, seq), outcome(t, par); a != b {
		i := 0
		for i < len(a) && i < len(b) && a[i] == b[i] {
			i++
		}
		t.Errorf("Workers=4 differs from Workers=1 at byte %d:\n…%s\n…%s", i, a[max(0, i-200):min(len(a), i+200)], b[max(0, i-200):min(len(b), i+200)])
	}
	if seqM.steps["daily"] != parM.steps["daily"] || seqM.steps["triage"] != parM.steps["triage"] {
		t.Errorf("calls: sequential %v, concurrent %v", seqM.steps, parM.steps)
	}
	total := func(m *locked) int {
		n := 0
		for _, v := range m.steps {
			n += v
		}
		return n
	}
	usage := func(c *Curator) int {
		n := 0
		for _, u := range c.St.S.Usage {
			n += u.Calls
		}
		return n
	}
	if seqCalls != total(seqM) || parCalls != total(parM) || usage(seq) != seqCalls || usage(par) != parCalls {
		t.Errorf("metering: sequential %d calls (model %d, usage %d), concurrent %d (model %d, usage %d)",
			seqCalls, total(seqM), usage(seq), parCalls, total(parM), usage(par))
	}
	// A rerun of an unchanged day asks nothing, concurrently or not.
	before := total(parM)
	if _, err := par.RunDaily(ctx, "2026-11-04", false); err != nil {
		t.Fatal(err)
	}
	if after := total(parM); after != before {
		t.Errorf("rerun made %d calls", after-before)
	}
}

// synthPrefetchKB is a minimal in-memory kbsrc.Source serving purely synthetic chats for prefetch tests.
type synthPrefetchKB struct {
	entries []wire.KBEntry
	details map[string]wire.KBDetail
	days    map[string]wire.KBDayResult
}

func (s *synthPrefetchKB) List(context.Context, string) ([]wire.KBEntry, error) { return nil, nil }
func (s *synthPrefetchKB) Get(_ context.Context, kind, id string) (wire.KBDetail, error) {
	if d, ok := s.details[kind+"/"+id]; ok {
		return d, nil
	}
	return wire.KBDetail{}, kbsrc.ErrNotFound
}
func (s *synthPrefetchKB) Day(_ context.Context, chat, day string) (wire.KBDayResult, error) {
	if r, ok := s.days[chat+"@"+day]; ok {
		return r, nil
	}
	return wire.KBDayResult{Day: day}, nil
}
func (s *synthPrefetchKB) Recent(context.Context, time.Time, time.Time) ([]wire.KBEntry, error) {
	return s.entries, nil
}
func (s *synthPrefetchKB) Update(context.Context, wire.KBUpdateParams) (map[string]json.RawMessage, error) {
	return nil, nil
}
func (s *synthPrefetchKB) Owner(context.Context) (wire.KBOwner, error) {
	return wire.KBOwner{Name: "Orchard Keeper"}, nil
}

func buildSynthOrchardKB(t *testing.T, day, prefix string, count int) *synthPrefetchKB {
	t.Helper()
	dayBase, err := time.Parse("2006-01-02", day)
	if err != nil {
		t.Fatal(err)
	}
	dayBase = dayBase.Add(9 * time.Hour)
	kb := &synthPrefetchKB{
		entries: make([]wire.KBEntry, 0, count),
		details: make(map[string]wire.KBDetail, count),
		days:    make(map[string]wire.KBDayResult, count),
	}
	for i := 1; i <= count; i++ {
		id := fmt.Sprintf("%s-%03d", prefix, i)
		name := fmt.Sprintf("Orchard Plot %03d", i)
		meta, err := json.Marshal(map[string]any{
			"id":     id,
			"source": "synth",
			"kind":   "dm",
			"name":   name,
			"mine":   true,
		})
		if err != nil {
			t.Fatal(err)
		}
		kb.entries = append(kb.entries, wire.KBEntry{
			Kind:    "chats",
			ID:      id,
			Name:    name,
			Updated: dayBase,
			Source:  "synth",
			Extra:   "dm",
		})
		kb.details["chats/"+id] = wire.KBDetail{Kind: "chats", ID: id, Meta: meta}
		kb.days[id+"@"+day] = wire.KBDayResult{
			Day: day,
			Messages: []wire.KBDayMessage{
				{N: 1, Text: fmt.Sprintf("09:00 我: 合成果园第 %03d 号地块上午完成灌溉检查。", i)},
				{N: 2, Text: fmt.Sprintf("09:01 园丁甲: 收到第 %03d 号地块灌溉记录。", i)},
			},
		}
	}
	return kb
}

type earlyAbortStubModel struct {
	prefix     string
	failOnUnit int
	failErr    error
	delay      time.Duration

	calls      atomic.Int64
	maxUnitIdx atomic.Int64
}

func (m *earlyAbortStubModel) Complete(ctx context.Context, r model.Request) (model.Response, error) {
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return model.Response{}, ctx.Err()
		}
	}
	m.calls.Add(1)
	if r.Step != "daily" {
		return model.Response{Text: `{}`, InTokens: 10, OutTokens: 5}, nil
	}
	var in struct {
		Chat string `json:"chat"`
	}
	if err := json.Unmarshal([]byte(r.User), &in); err == nil {
		if rawIdx, ok := strings.CutPrefix(in.Chat, "chats/"+m.prefix+"-"); ok {
			if idx, err := strconv.Atoi(rawIdx); err == nil {
				for {
					prev := m.maxUnitIdx.Load()
					if int64(idx) <= prev || m.maxUnitIdx.CompareAndSwap(prev, int64(idx)) {
						break
					}
				}
				if m.failOnUnit > 0 && idx == m.failOnUnit && m.failErr != nil {
					return model.Response{}, m.failErr
				}
			}
		}
	}
	return model.Response{
		Text:      `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`,
		InTokens:  120,
		OutTokens: 40,
	}, nil
}

func newSynthPrefetchCurator(t *testing.T, kb kbsrc.Source, m model.Model, workers int) *Curator {
	t.Helper()
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Defaults()
	cfg.Mode = "shadow"
	cfg.Graph = true
	cfg.Tiers = true
	cfg.AdmitAllBelowTokens = 0
	now := time.Date(2026, 12, 7, 4, 0, 0, 0, time.UTC)
	return &Curator{
		Src:     kb,
		Model:   m,
		St:      st,
		Cfg:     cfg,
		Loc:     time.UTC,
		Now:     func() time.Time { return now },
		Workers: workers,
	}
}

// TestPrefetchWindowEarlyAbortBoundsCalls verifies that early stage-2 aborts (model unavailable,
// gateway error at part 18, or background pause at unit 5) cap total model calls to the bounded
// window ahead of the consumer instead of running all N units up front.
func TestPrefetchWindowEarlyAbortBoundsCalls(t *testing.T) {
	const (
		day     = "2026-12-06"
		totalN  = 60
		workers = 4
		windowK = 8
	)

	t.Run("err_unavailable_part_18", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		kb := buildSynthOrchardKB(t, day, "orchard-dm", totalN)
		stubM := &earlyAbortStubModel{
			prefix:     "orchard-dm",
			failOnUnit: 18,
			failErr:    model.ErrUnavailable,
		}
		c := newSynthPrefetchCurator(t, kb, stubM, workers)

		_, err := c.RunDaily(ctx, day, false)
		if !errors.Is(err, ErrModelDown) {
			t.Fatalf("RunDaily err = %v, want ErrModelDown", err)
		}
		// Hand-computed bound: 18 + W(4) + K(8) + 1 live retry = 31.
		const maxCalls = 18 + workers + windowK + 1
		if got := stubM.calls.Load(); got > maxCalls {
			t.Errorf("total model calls = %d, want <= %d (18 + W + K + 1)", got, maxCalls)
		}
		// Hand-computed lookahead bound: 18 + W(4) + K(8) = 30.
		const maxLookahead = 18 + workers + windowK
		if got := stubM.maxUnitIdx.Load(); got > maxLookahead {
			t.Errorf("max prefetched unit index = %d, want <= %d (must not dispatch far ahead of part 18)", got, maxLookahead)
		}
		doneCount, derr := c.St.DoneCount()
		if derr != nil {
			t.Fatal(derr)
		}
		if doneCount != 17 {
			t.Errorf("done count = %d, want 17 (units 1..17 completed before abort at 18)", doneCount)
		}
	})

	t.Run("gateway_error_part_18", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		kb := buildSynthOrchardKB(t, day, "orchard-dm", totalN)
		stubM := &earlyAbortStubModel{
			prefix:     "orchard-dm",
			failOnUnit: 18,
			failErr:    errors.New("synthetic gateway 502 error"),
		}
		c := newSynthPrefetchCurator(t, kb, stubM, workers)

		_, err := c.RunDaily(ctx, day, false)
		if !errors.Is(err, ErrModelDown) {
			t.Fatalf("RunDaily err = %v, want ErrModelDown", err)
		}
		// Hand-computed bound: 18 + W(4) + K(8) + 1 live retry = 31.
		const maxCalls = 18 + workers + windowK + 1
		if got := stubM.calls.Load(); got > maxCalls {
			t.Errorf("total model calls = %d, want <= %d (18 + W + K + 1)", got, maxCalls)
		}
		doneCount, derr := c.St.DoneCount()
		if derr != nil {
			t.Fatal(derr)
		}
		if doneCount != 17 {
			t.Errorf("done count = %d, want 17 (units 1..17 completed before abort at 18)", doneCount)
		}
	})

	t.Run("background_paused_unit_5", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		kb := buildSynthOrchardKB(t, day, "orchard-dm", totalN)
		stubM := &earlyAbortStubModel{prefix: "orchard-dm"}
		c := newSynthPrefetchCurator(t, kb, stubM, workers)
		var pauseChecks atomic.Int64
		c.IsPaused = func() bool {
			return pauseChecks.Add(1) >= 5
		}

		_, err := c.RunDaily(ctx, day, false)
		if !errors.Is(err, ErrBackgroundPaused) {
			t.Fatalf("RunDaily err = %v, want ErrBackgroundPaused", err)
		}
		// Hand-computed bound: 5 + W(4) + K(8) = 17.
		const maxCalls = 5 + workers + windowK
		if got := stubM.calls.Load(); got > maxCalls {
			t.Errorf("total model calls = %d, want <= %d (5 + W + K)", got, maxCalls)
		}
		doneCount, derr := c.St.DoneCount()
		if derr != nil {
			t.Fatal(derr)
		}
		if doneCount != 5 {
			t.Errorf("done count = %d, want 5 (units 1..5 completed before pause)", doneCount)
		}
	})
}
