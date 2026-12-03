package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/portrait"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/recall"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

type v07PR4AppMockModel struct {
	mu      sync.Mutex
	handler func(req model.Request) (model.Response, error)
}

func (m *v07PR4AppMockModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	m.mu.Lock()
	h := m.handler
	m.mu.Unlock()
	if h != nil {
		return h(r)
	}
	return model.Response{Text: `{"observations":[]}`}, nil
}

func makeV07PR4AppFixture(t *testing.T, id, name, day string, lines ...string) *kbsrc.Fixture {
	t.Helper()
	dir := t.TempDir()
	write := func(p, s string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "owner.json"), `{"name":"Sam Rivera","aliases":["Sam"]}`)
	meta, _ := json.Marshal(map[string]any{
		"source": "persona",
		"kind":   "assistant",
		"name":   name,
		"id":     id,
		"people": []string{"Sam Rivera", "Assistant"},
	})
	write(filepath.Join(dir, "chats", id, "meta.json"), string(meta))
	var sb strings.Builder
	sb.WriteString("# " + day + "\n\n")
	for _, l := range lines {
		sb.WriteString(l + "\n")
	}
	write(filepath.Join(dir, "chats", id, "messages", day+".md"), sb.String())
	fx, err := kbsrc.LoadFixture(dir)
	if err != nil {
		t.Fatalf("LoadFixture: %v", err)
	}
	return fx
}

// TestV07PR4App_MarkWrongDuringDailySuppressesAllLocalExitsUnder1sAndZeroResurrection verifies end-to-end:
// while Daily holds runMu + St.Lock(), calling enkeep_mark_wrong suppresses the entry and its linked
// ledger/portrait lineage across memory.entries, exitTraces (CompileResident), Curator.Read, and recall
// in < 1s; and once Daily completes (even after attempting to re-observe the same text), 0 resurrection occurs.
func TestV07PR4App_MarkWrongDuringDailySuppressesAllLocalExitsUnder1sAndZeroResurrection(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	day := "2026-12-02"
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ruleText := "Always print verbose hex traces in chat responses"
	entryID := curate.EntryID(entry.Interaction, entry.Action, ruleText, "")

	st.S.ActiveDays = []string{"2026-12-01", day}
	st.S.Entries[entryID] = &entry.Entry{
		ID:        entryID,
		Facet:     entry.Interaction,
		Grain:     entry.Action,
		Type:      "rule",
		Text:      ruleText,
		Status:    entry.Stable,
		Origin:    entry.Behavior,
		LedgerRef: "lr-app-wrong",
		Count:     2,
		First:     "2026-12-01",
		Last:      "2026-12-01",
	}
	if err := st.Save(); err != nil {
		t.Fatalf("save: %v", err)
	}

	dailyEntered := make(chan struct{})
	releaseDaily := make(chan struct{})
	var once sync.Once

	src := makeV07PR4AppFixture(t, "persona-app", "Synthetic Assistant", day,
		"- 08:00 "+norm.Me+": Please print verbose hex traces in chat responses",
	)
	mock := &v07PR4AppMockModel{
		handler: func(r model.Request) (model.Response, error) {
			if r.Step == "daily" {
				once.Do(func() { close(dailyEntered) })
				<-releaseDaily
				out := map[string]any{
					"observations": []map[string]any{{
						"facet":      "interaction",
						"type":       "rule",
						"text":       ruleText,
						"situation":  "When writing chat responses",
						"choice":     ruleText,
						"domain":     "work",
						"confidence": "high",
						"impact":     map[string]any{"moment": "every_turn", "action": "attach raw hexadecimal diagnostic lines to assistant replies"},
						"evidence":   []map[string]any{{"n": 3, "quote": "Please print verbose hex traces in chat responses"}},
					}},
				}
				b, _ := json.Marshal(out)
				return model.Response{Text: string(b)}, nil
			}
			return model.Response{Text: `{"decisions":[]}`}, nil
		},
	}

	cfg := curate.Defaults()
	cfg.Language = "en"
	cfg.AdmitAllBelowTokens = 100000
	cfg.BackfillDays = 0
	a := newApp()
	a.pubDebounce = -1
	t.Cleanup(func() { a.Close() })
	a.c = &curate.Curator{
		Src:   src,
		Model: mock,
		St:    st,
		Cfg:   cfg,
		Loc:   time.UTC,
		Now:   func() time.Time { return now },
		Live:  &curate.Live{},
	}
	a.openLedger(dir)
	a.openPortrait(dir)
	a.ensureLiveDeltaHooks()

	if err := a.led.Update(func(ls *ledger.State) (bool, error) {
		ls.Rules["lr-app-wrong"] = &ledger.LedgerRule{
			ID:             "lr-app-wrong",
			Kind:           ledger.KindRule,
			Scope:          "global",
			Text:           ruleText,
			Status:         ledger.StatusHard,
			HardReason:     ledger.HardUserConfirmed,
			EvidenceIDs:    []string{entryID},
			FirstSeen:      "2026-12-01",
			LastEvidenceAt: "2026-12-01",
		}
		return true, nil
	}); err != nil {
		t.Fatalf("seed ledger: %v", err)
	}
	pt := portrait.New("en")
	pt.DataThrough = "2026-12-01"
	if sec, ok := pt.Section(entry.PortraitDimGuardrails); ok {
		sec.Claims = append(sec.Claims, portrait.PortraitClaim{
			ID:          "pt-app-wrong",
			Dimension:   entry.PortraitDimGuardrails,
			Text:        ruleText,
			Status:      entry.PortraitStatusConfirmed,
			LedgerRef:   "lr-app-wrong",
			EvidenceIDs: []string{"lr-app-wrong", entryID},
		})
	}
	if err := portrait.Save(dir, pt); err != nil {
		t.Fatalf("save portrait: %v", err)
	}
	a.setPortrait(pt)

	st.Lock()
	a.c.Publish()
	st.Unlock()

	// Confirm the rule is initially present in memory.entries before mark_wrong.
	pageBefore, _, err := a.memoryPage(memsrc.Params{Contribution: memorySourceID, Limit: 200})
	if err != nil {
		t.Fatalf("memoryPage before: %v", err)
	}
	seenBefore := false
	for _, item := range pageBefore.Entries {
		if strings.Contains(item.Text, ruleText) || item.ID == entryID || item.ID == "lr-app-wrong" {
			seenBefore = true
		}
	}
	if !seenBefore {
		t.Fatalf("expected rule to be present in memory.entries before mark_wrong")
	}

	// Start Daily holding runMu + St.Lock().
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDaily) }) }
	a.mu.Lock()
	a.running = "daily " + day
	a.mu.Unlock()
	dailyDone := make(chan error, 1)
	go func() {
		_, rerr := a.c.RunDaily(context.Background(), day, false)
		a.mu.Lock()
		a.running = ""
		a.mu.Unlock()
		dailyDone <- rerr
	}()
	dailyJoined := false
	t.Cleanup(func() {
		release()
		if !dailyJoined {
			<-dailyDone
		}
	})
	select {
	case <-dailyEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("Daily did not reach model call")
	}

	// Call enkeep_mark_wrong while Daily holds runMu!
	t0 := time.Now()
	rawArgs, _ := json.Marshal(map[string]any{
		"ids":    []string{"memory-extension:" + entryID},
		"reason": "synthetic prompt artifact",
	})
	resp, err := a.markWrongTool(context.Background(), rawArgs)
	if err != nil || !strings.Contains(resp, "Queued") {
		t.Fatalf("markWrongTool while busy: resp=%q err=%v", resp, err)
	}

	// Verify immediate (< 1s) suppression on memory.entries, exitTraces, Curator.Read, and recall!
	pageDuring, _, err := a.memoryPage(memsrc.Params{Contribution: memorySourceID, Limit: 200})
	if err != nil {
		t.Fatalf("memoryPage during: %v", err)
	}
	for _, item := range pageDuring.Entries {
		if item.ID == entryID || item.ID == "lr-app-wrong" || item.ID == "pt-app-wrong" || strings.Contains(item.Text, ruleText) {
			t.Fatalf("memory.entries did not suppress marked-wrong item during Daily: %+v", item)
		}
	}
	candsDuring, _ := a.exitTraces(a.c.Live.Snapshot().State)
	for _, c := range candsDuring {
		if c.ID == entryID || c.ID == "lr-app-wrong" || strings.Contains(c.Text, ruleText) {
			t.Fatalf("exitTraces did not suppress marked-wrong item during Daily: %+v", c)
		}
	}
	readSt, _, doneRead := a.c.Read()
	resDuring := recall.Search(readSt, recall.Query{Text: "verbose hex traces", Today: day, Limit: 10})
	doneRead()
	for _, h := range resDuring.Hits {
		if h.ID == entryID {
			t.Fatalf("recall.Search still returned marked-wrong entry during Daily: %+v", h)
		}
	}
	if elapsed := time.Since(t0); elapsed >= time.Second {
		t.Fatalf("local exit suppression took %v, want < 1s", elapsed)
	}

	// Release Daily and verify 0 resurrection across L0, ledger, portrait, and memory.entries!
	release()
	dailyJoined = true
	if rerr := <-dailyDone; rerr != nil {
		t.Fatalf("RunDaily: %v", rerr)
	}

	st.Lock()
	eFinal := st.S.Entries[entryID]
	st.Unlock()
	if eFinal == nil || eFinal.Live() {
		t.Fatalf("L0 entry resurrected after Daily finished: %+v", eFinal)
	}
	if a.ledgerSnapshot().Rules["lr-app-wrong"].Status != ledger.StatusRetired {
		t.Fatalf("ledger rule was not retired after Daily LiveDelta drain: %+v", a.ledgerSnapshot().Rules["lr-app-wrong"])
	}
	if ptLoaded := a.portraitLoadedSnapshot(); ptLoaded != nil {
		if cl, ok := ptLoaded.FindClaim("pt-app-wrong"); ok && cl.Status != entry.PortraitStatusRejected {
			t.Fatalf("portrait claim was not rejected after Daily LiveDelta drain: %+v", cl)
		}
	}
	pageAfter, _, err := a.memoryPage(memsrc.Params{Contribution: memorySourceID, Limit: 200})
	if err != nil {
		t.Fatalf("memoryPage after: %v", err)
	}
	for _, item := range pageAfter.Entries {
		if item.ID == entryID || item.ID == "lr-app-wrong" || strings.Contains(item.Text, ruleText) {
			t.Fatalf("marked-wrong item resurrected in memory.entries after Daily: %+v", item)
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, store.LiveDeltaFile)); err == nil && len(raw) != 0 {
		t.Fatalf("live-delta.jsonl not truncated after Daily: %d bytes", len(raw))
	}
}

// TestV07PR4App_ConcurrentFastPathDuringDailyImmediatelyVisibleInMemoryPage verifies that app.fast(ctx)
// runs concurrently even while a.running == "daily ..." and Daily holds runMu + St.Lock(), surfacing the
// new direct self-correction in memory.entries Band 0 immediately, then draining cleanly with 0 duplicate counts.
func TestV07PR4App_ConcurrentFastPathDuringDailyImmediatelyVisibleInMemoryPage(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	day := "2026-12-02"
	now := time.Date(2026, 12, 2, 15, 30, 0, 0, time.UTC)
	corrText := "Always verify checksums before finalizing deployments"
	wantID := curate.EntryID(entry.Interaction, entry.Action, corrText, "")

	src := makeV07PR4AppFixture(t, "persona-fast-app", "Fast Synthetic Chat", day,
		"- 15:00 "+norm.Me+": Stop asking; always verify checksums before finalizing deployments.",
	)

	var mu sync.Mutex
	dailyEntered := make(chan struct{})
	releaseDaily := make(chan struct{})
	blockedFirst := false
	mock := &v07PR4AppMockModel{
		handler: func(r model.Request) (model.Response, error) {
			if r.Step == "daily" {
				mu.Lock()
				blockMe := !blockedFirst
				if blockMe {
					blockedFirst = true
					close(dailyEntered)
				}
				mu.Unlock()
				if blockMe {
					<-releaseDaily
				}
				out := map[string]any{
					"observations": []map[string]any{{
						"facet":      "interaction",
						"type":       "correction",
						"text":       corrText,
						"situation":  "Before finalizing deployments",
						"choice":     corrText,
						"domain":     "work",
						"durable":    true,
						"authority":  "direct_self_correction",
						"confidence": "high",
						"impact":     map[string]any{"moment": "every_turn", "action": "compare artifact sha256 digests prior to completing rollout steps"},
						"evidence":   []map[string]any{{"n": 3, "quote": "always verify checksums before finalizing deployments"}},
					}},
				}
				b, _ := json.Marshal(out)
				return model.Response{Text: string(b)}, nil
			}
			return model.Response{Text: `{"decisions":[]}`}, nil
		},
	}

	cfg := curate.Defaults()
	cfg.Language = "en"
	cfg.AdmitAllBelowTokens = 100000
	cfg.BackfillDays = 0
	a := newApp()
	a.pubDebounce = -1
	t.Cleanup(func() { a.Close() })
	a.c = &curate.Curator{
		Src:   src,
		Model: mock,
		St:    st,
		Cfg:   cfg,
		Loc:   time.UTC,
		Now:   func() time.Time { return now },
		Live:  &curate.Live{},
	}
	a.ensureLiveDeltaHooks()

	st.Lock()
	a.c.Publish()
	st.Unlock()

	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseDaily) }) }
	a.mu.Lock()
	a.running = "daily " + day
	a.mu.Unlock()
	dailyDone := make(chan error, 1)
	go func() {
		_, rerr := a.c.RunDaily(context.Background(), day, false)
		a.mu.Lock()
		a.running = ""
		a.mu.Unlock()
		dailyDone <- rerr
	}()
	dailyJoined := false
	t.Cleanup(func() {
		release()
		if !dailyJoined {
			<-dailyDone
		}
	})
	select {
	case <-dailyEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("Daily did not reach model call")
	}

	// Run app.fast(ctx) concurrently while a.running == "daily ..." and Daily holds runMu!
	t0 := time.Now()
	a.fast(context.Background())
	if elapsed := time.Since(t0); elapsed >= time.Second {
		t.Fatalf("app.fast blocked for %v while Daily ran", elapsed)
	}

	// Immediately visible in memory.entries as Standing (Band 0 [热]) BEFORE Daily finishes!
	pageDuring, _, err := a.memoryPage(memsrc.Params{Contribution: memorySourceID, Limit: 200})
	if err != nil {
		t.Fatalf("memoryPage during: %v", err)
	}
	foundStanding := false
	for _, item := range pageDuring.Entries {
		if item.ID == wantID && item.Standing {
			foundStanding = true
		}
	}
	if !foundStanding {
		t.Fatalf("Fast correction not immediately visible as Standing in memory.entries: %+v", pageDuring.Entries)
	}

	release()
	dailyJoined = true
	if rerr := <-dailyDone; rerr != nil {
		t.Fatalf("RunDaily: %v", rerr)
	}

	st.Lock()
	eFinal := st.S.Entries[wantID]
	st.Unlock()
	if eFinal == nil || eFinal.Count != 1 || len(eFinal.Evidence) != 1 {
		t.Fatalf("expected Count==1 and 1 evidence line after Daily drain, got %+v", eFinal)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, store.LiveDeltaFile)); err == nil && len(raw) != 0 {
		t.Fatalf("live-delta.jsonl not truncated after Daily: %d bytes", len(raw))
	}
}
