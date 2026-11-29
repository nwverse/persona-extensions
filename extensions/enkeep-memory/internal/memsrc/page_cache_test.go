package memsrc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/profile"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func resetAllCaches() {
	pagePoolCache.mu.Lock()
	pagePoolCache.st = nil
	pagePoolCache.entries = nil
	pagePoolCache.mu.Unlock()

	standingCache.Lock()
	standingCache.st = nil
	standingCache.key = ""
	standingCache.set = nil
	standingCache.Unlock()
}

func makeSyntheticState(n int, day string) (*store.State, *profile.Summary, []Extra) {
	st := &store.State{
		Entries: make(map[string]*entry.Entry, n),
		Types:   map[entry.Facet][]entry.TypeDef{},
		Contacts: map[string]*entry.Contact{
			"person:alice": {ID: "person:alice", Name: "Alice"},
		},
	}
	facets := []entry.Facet{
		entry.Interaction, entry.Tools, entry.Judgement, entry.Workflow, entry.World, entry.Persona,
	}
	statuses := []entry.Status{
		entry.Stable, entry.Candidate, entry.Dormant, entry.Shifting,
	}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("e-%06d", i)
		f := facets[i%len(facets)]
		s := statuses[i%len(statuses)]
		e := &entry.Entry{
			ID:        id,
			Facet:     f,
			Status:    s,
			Type:      "preference",
			Statement: fmt.Sprintf("Entry %d statement about workflow and tool usage", i),
			First:     "2026-10-01",
			Last:      day,
			Updated:   day,
			Count:     1 + (i % 5),
			Tagged:    i%3 != 0,
		}
		if i%10 == 0 {
			e.Evidence = []entry.Evidence{{Who: entry.WhoSelf, Day: day, Quote: fmt.Sprintf("原话内容第 %d 条", i)}}
		}
		if i%25 == 0 {
			e.Facet = entry.Tools
			e.MemoryClass = entry.ClassOpsRunbook
			e.Last = "2026-09-01" // > 60d old ops runbook
		}
		if i%40 == 0 {
			e.Facet = entry.World
			e.Predicate = "about"
			e.Subject = "proj-a"
			e.Target = "proj-b"
		}
		if i == 1 {
			e.Pinned = true
			e.Origin = entry.SelfReport
			e.Facet = entry.Interaction
			e.Status = entry.Stable
			e.Statement = "Always reply concisely with bullet points"
		}
		st.Entries[id] = e
	}
	sum := &profile.Summary{
		SourceCount: n,
		Day:         day,
		Overview:    "Prefers concise direct answers and automated verification.",
		Recent:      []string{"Optimizing memory.entries latency"},
		Sections: []profile.Section{
			{
				Facet:   entry.Interaction,
				Summary: "Direct and concise collaboration.",
				Points:  []profile.Point{{Text: "Be concise"}},
			},
		},
	}
	extras := []Extra{
		{
			Entry:  Entry{ID: "ov:prof:1", Text: "Profile L1 summary", Facet: string(entry.Persona), Status: "active", Rank: 950},
			Last:   day,
			Score:  90,
			Kind:   entry.KindUnderstanding,
			L1Kind: BucketProfile,
			Body:   "Profile L1 summary",
		},
		{
			Entry:  Entry{ID: "ov:prin:1", Text: "Principle L1 summary", Facet: string(entry.Judgement), Status: "active", Rank: 940},
			Last:   day,
			Score:  88,
			Kind:   entry.KindUnderstanding,
			L1Kind: BucketPrinciple,
			Body:   "Principle L1 summary",
		},
		{
			Entry:  Entry{ID: "ov:cont:1", Text: "Contract L1 rule", Facet: string(entry.Interaction), Status: "active", Rank: 960},
			Last:   day,
			Score:  95,
			Kind:   entry.KindRules,
			L1Kind: BucketContract,
			Hard:   true,
			Body:   "Contract L1 rule",
		},
	}
	return st, sum, extras
}

func collectAllPages(t *testing.T, st *store.State, sum *profile.Summary, extras []Extra, limit, room int, resetEachPage bool) ([]Result, []Counts) {
	t.Helper()
	var results []Result
	var counts []Counts
	after := ""
	for {
		if resetEachPage {
			resetAllCaches()
		}
		res, c, err := PageWith(st, sum, extras, Params{
			Contribution:  "memory",
			Limit:         limit,
			After:         after,
			ResidentBytes: room,
		})
		if err != nil {
			t.Fatalf("PageWith(after=%q) error: %v", after, err)
		}
		results = append(results, res)
		counts = append(counts, c)
		if !res.HasMore {
			break
		}
		after = res.After
	}
	return results, counts
}

func assertPagesEqual(t *testing.T, label string, wantRes []Result, wantCnt []Counts, gotRes []Result, gotCnt []Counts) {
	t.Helper()
	if len(wantRes) != len(gotRes) {
		t.Fatalf("%s: page count mismatch: want %d, got %d", label, len(wantRes), len(gotRes))
	}
	for i := range wantRes {
		if wantCnt[i] != gotCnt[i] {
			t.Fatalf("%s page %d: counts mismatch: want %+v, got %+v", label, i, wantCnt[i], gotCnt[i])
		}
		wb, err := json.Marshal(wantRes[i])
		if err != nil {
			t.Fatal(err)
		}
		gb, err := json.Marshal(gotRes[i])
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(wb, gb) {
			t.Fatalf("%s page %d: JSON mismatch:\nwant: %s\ngot:  %s", label, i, wb, gb)
		}
	}
}

func TestPagePoolCacheEquivalence(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st, sum, extras := makeSyntheticState(120, "2026-11-29")

	// 1. Multi-page traversal: cold (reset every page) vs warm (single cache build).
	coldRes, coldCnt := collectAllPages(t, st, sum, extras, 17, 4096, true)
	resetAllCaches()
	warmRes, warmCnt := collectAllPages(t, st, sum, extras, 17, 4096, false)
	assertPagesEqual(t, "multi-page 4096", coldRes, coldCnt, warmRes, warmCnt)
	if len(warmRes) < 5 {
		t.Fatalf("expected >= 5 pages, got %d", len(warmRes))
	}

	// 2. Different ResidentBytes on the same *store.State must not cross-hit.
	coldRes16k, coldCnt16k := collectAllPages(t, st, sum, extras, 25, 16384, true)
	warmRes16k, warmCnt16k := collectAllPages(t, st, sum, extras, 25, 16384, false)
	assertPagesEqual(t, "residentBytes 16384", coldRes16k, coldCnt16k, warmRes16k, warmCnt16k)

	// 3. Different sum (nil vs non-nil, and in-place mutation of sum) must not return stale data.
	coldNilSum, coldNilSumCnt := collectAllPages(t, st, nil, extras, 50, 4096, true)
	warmNilSum, warmNilSumCnt := collectAllPages(t, st, nil, extras, 50, 4096, false)
	assertPagesEqual(t, "nil sum", coldNilSum, coldNilSumCnt, warmNilSum, warmNilSumCnt)

	sum.Overview = "Updated overview text in place"
	warmMutSum, warmMutSumCnt := collectAllPages(t, st, sum, extras, 50, 4096, false)
	coldMutSum, coldMutSumCnt := collectAllPages(t, st, sum, extras, 50, 4096, true)
	assertPagesEqual(t, "mutated sum", coldMutSum, coldMutSumCnt, warmMutSum, warmMutSumCnt)

	// 4. Different extras (in-place mutation and fresh copy) must not return stale data.
	extrasCopy := append([]Extra(nil), extras...)
	warmCopyExtras, warmCopyExtrasCnt := collectAllPages(t, st, sum, extrasCopy, 50, 4096, false)
	assertPagesEqual(t, "cloned extras", coldMutSum, coldMutSumCnt, warmCopyExtras, warmCopyExtrasCnt)

	extras[2].Body = "Mutated contract body in place"
	extras[2].Entry.Text = "Mutated contract body in place"
	warmMutExtras, warmMutExtrasCnt := collectAllPages(t, st, sum, extras, 50, 4096, false)
	coldMutExtras, coldMutExtrasCnt := collectAllPages(t, st, sum, extras, 50, 4096, true)
	assertPagesEqual(t, "mutated extras", coldMutExtras, coldMutExtrasCnt, warmMutExtras, warmMutExtrasCnt)

	// 5. New *store.State replaces active cached state cleanly.
	st2, sum2, extras2 := makeSyntheticState(40, "2026-11-29")
	warmSt2, warmSt2Cnt := collectAllPages(t, st2, sum2, extras2, 15, 4096, false)
	coldSt2, coldSt2Cnt := collectAllPages(t, st2, sum2, extras2, 15, 4096, true)
	assertPagesEqual(t, "new state st2", coldSt2, coldSt2Cnt, warmSt2, warmSt2Cnt)
}

func TestPagePoolCacheConcurrent(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st, sum, extras := makeSyntheticState(200, "2026-11-29")
	resetAllCaches()

	// Reference single-threaded result for 4096 and 16384.
	want4k, cnt4k := collectAllPages(t, st, sum, extras, 30, 4096, false)
	want16k, cnt16k := collectAllPages(t, st, sum, extras, 30, 16384, false)

	resetAllCaches()
	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			room := 4096
			wantR, wantC := want4k, cnt4k
			if id%2 == 1 {
				room = 16384
				wantR, wantC = want16k, cnt16k
			}
			after := ""
			page := 0
			for {
				res, c, err := PageWith(st, sum, extras, Params{
					Contribution:  "memory",
					Limit:         30,
					After:         after,
					ResidentBytes: room,
				})
				if err != nil {
					errCh <- fmt.Errorf("goroutine %d page %d: %w", id, page, err)
					return
				}
				if page >= len(wantR) {
					errCh <- fmt.Errorf("goroutine %d: too many pages", id)
					return
				}
				if c != wantC[page] {
					errCh <- fmt.Errorf("goroutine %d page %d: counts %+v != %+v", id, page, c, wantC[page])
					return
				}
				wb, _ := json.Marshal(wantR[page])
				gb, _ := json.Marshal(res)
				if !bytes.Equal(wb, gb) {
					errCh <- fmt.Errorf("goroutine %d page %d: JSON mismatch", id, page)
					return
				}
				if !res.HasMore {
					break
				}
				after = res.After
				page++
			}
		}(g)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func BenchmarkPageWith10K(b *testing.B) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st, sum, extras := makeSyntheticState(12000, "2026-11-29")

	b.Run("ColdFirstPage", func(b *testing.B) {
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			b.StopTimer()
			resetAllCaches()
			b.StartTimer()
			res, _, err := PageWith(st, sum, extras, Params{Contribution: "memory", Limit: 200, ResidentBytes: 4096})
			if err != nil || len(res.Entries) == 0 {
				b.Fatalf("unexpected result: len=%d err=%v", len(res.Entries), err)
			}
		}
	})

	b.Run("WarmNextPages", func(b *testing.B) {
		resetAllCaches()
		first, _, err := PageWith(st, sum, extras, Params{Contribution: "memory", Limit: 200, ResidentBytes: 4096})
		if err != nil || !first.HasMore {
			b.Fatalf("warm setup failed: %v", err)
		}
		// Collect cursors for pages 2..10 so the benchmark walks real subsequent pages.
		cursors := []string{first.After}
		after := first.After
		for len(cursors) < 10 {
			r, _, err := PageWith(st, sum, extras, Params{Contribution: "memory", Limit: 200, After: after, ResidentBytes: 4096})
			if err != nil || !r.HasMore {
				break
			}
			after = r.After
			cursors = append(cursors, after)
		}
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			cur := cursors[i%len(cursors)]
			res, _, err := PageWith(st, sum, extras, Params{Contribution: "memory", Limit: 200, After: cur, ResidentBytes: 4096})
			if err != nil || len(res.Entries) == 0 {
				b.Fatalf("unexpected warm page: len=%d err=%v", len(res.Entries), err)
			}
		}
	})
}
