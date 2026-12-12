package main

import (
	"bytes"
	"log"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Synthetic engineering-domain fixtures only: tests overview one-tap mark-hard/unhard
// (scoped UpdateExplicitUser, overview:<id> ledger rule create/reuse, bystander hard isolation,
// text-free audit logs) and ledger page step-down buttons across all StatusHard origins.
func TestOverviewOneTapHardToggleAndLedgerSync(t *testing.T) {
	a, _, _ := v05UIApp(t)
	a.c.St.Lock()
	for _, spec := range []struct {
		id, proj, src, day, text string
	}{
		{"ev-10a", "repo-alpha", entry.SrcAssistant, "2026-11-10", "run lint check on alpha"},
		{"ev-10b", "repo-beta", entry.SrcAsk, "2026-11-18", "run lint check on beta"},
		{"ev-10c", "repo-beta", entry.SrcChat, "2026-11-26", "verify lint before tag"},
		{"ev-11a", "repo-alpha", entry.SrcAssistant, "2026-11-10", "preserve standby contract alpha"},
		{"ev-11b", "repo-beta", entry.SrcAsk, "2026-11-18", "preserve standby contract beta"},
		{"ev-11c", "repo-beta", entry.SrcChat, "2026-11-26", "preserve standby contract gamma"},
	} {
		a.c.St.S.Entries[spec.id] = &entry.Entry{
			ID:       spec.id,
			Facet:    entry.Interaction,
			Grain:    entry.Action,
			Text:     spec.text,
			Status:   entry.Stable,
			Origin:   entry.Behavior,
			Tagged:   true,
			First:    spec.day,
			Last:     spec.day,
			Count:    1,
			Scopes:   []entry.Scope{{Kind: entry.ScopeProject, Name: spec.proj}},
			Evidence: []entry.Evidence{{Source: spec.src, Ref: "unit/" + spec.id, Day: spec.day, Quote: "quote " + spec.text}},
			Updated:  "2026-11-28T00:00:00Z",
		}
	}
	a.c.St.Unlock()

	if err := a.ov.UpdateExplicitUser("test_seed", []string{"ov:0000000010", "ov:0000000011", "ov:0000000012"}, func(os *overview.State) (bool, error) {
		os.Patterns["ov:0000000010"] = &overview.Pattern{
			ID:           "ov:0000000010",
			Facet:        string(entry.Interaction),
			Kind:         overview.KindContract,
			Lifecycle:    overview.Core,
			Text:         "Run deterministic lint checks before tagging release artifacts",
			Polarity:     overview.PolarityCheck,
			ScenesCount:  2,
			SourcesCount: 3,
			ActiveWeeks:  []string{"2026-W46", "2026-W47", "2026-W48"},
			EvidenceIDs:  []string{"ev-10a", "ev-10b", "ev-10c"},
			Created:      "2026-11-20T00:00:00Z",
			LastEvidence: "2026-11-26",
		}
		os.Patterns["ov:0000000011"] = &overview.Pattern{
			ID:           "ov:0000000011",
			Facet:        string(entry.Interaction),
			Kind:         overview.KindContract,
			Lifecycle:    overview.Core,
			Text:         "Preserve standby hard contract untouched during sibling updates",
			Hard:         true,
			Rooted:       true,
			HardSource:   overview.HardSourceLegacyGrandfathered,
			ScenesCount:  2,
			SourcesCount: 3,
			ActiveWeeks:  []string{"2026-W46", "2026-W47", "2026-W48"},
			EvidenceIDs:  []string{"ev-11a", "ev-11b", "ev-11c"},
			Created:      "2026-11-18T00:00:00Z",
			LastEvidence: "2026-11-26",
		}
		os.Patterns["ov:0000000012"] = &overview.Pattern{
			ID:           "ov:0000000012",
			Facet:        string(entry.Judgement),
			Kind:         overview.KindPrinciple,
			Lifecycle:    overview.Core,
			Text:         "Prefer incremental canary rollouts over single-step cutovers",
			ScenesCount:  2,
			SourcesCount: 3,
			ActiveWeeks:  []string{"2026-W47", "2026-W48"},
			Created:      "2026-11-18T00:00:00Z",
		}
		return true, nil
	}); err != nil {
		t.Fatalf("seed overview: %v", err)
	}

	for _, loc := range []string{"zh-Hans", "en"} {
		_, viewJSON := render(t, a, page{Tab: tabStart, Open: "overview"}, loc)
		if !strings.Contains(viewJSON, "overview:hard:ov:0000000010") {
			t.Fatalf("%s overview page missing mark-hard button for active contract: %s", loc, viewJSON)
		}
		if strings.Contains(viewJSON, "overview:unhard:ov:0000000010") {
			t.Fatalf("%s overview page unexpectedly showed unhard button on non-hard contract", loc)
		}
		if !strings.Contains(viewJSON, "overview:unhard:ov:0000000011") {
			t.Fatalf("%s overview page missing unhard button for hard contract", loc)
		}
		if strings.Contains(viewJSON, "overview:hard:ov:0000000012") || strings.Contains(viewJSON, "overview:unhard:ov:0000000012") {
			t.Fatalf("%s overview page must not show hard buttons for non-contract principle", loc)
		}
	}

	var logBuf syncLogBuffer
	origLog := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origLog)

	// 1. Mark ov:0000000010 hard.
	res, _ := act(t, a, page{Tab: tabStart, Open: "overview"}, "overview:hard:ov:0000000010", nil, "zh-Hans")
	if !strings.Contains(res.Toast, "已标为硬规矩") {
		t.Fatalf("mark-hard toast = %q", res.Toast)
	}
	ovSnap := a.ov.Snapshot()
	p10 := ovSnap.Patterns["ov:0000000010"]
	if !p10.Hard || !p10.Rooted || p10.HardSource != overview.HardSourceUserConfirmed || p10.Lifecycle != overview.Core {
		t.Fatalf("unexpected overview pattern after mark-hard: %+v", p10)
	}
	p11 := ovSnap.Patterns["ov:0000000011"]
	if !p11.Hard || !p11.Rooted || p11.HardSource != overview.HardSourceLegacyGrandfathered {
		t.Fatalf("bystander hard pattern was mutated: %+v", p11)
	}

	ledRule := findOverviewLedgerRule(a.ledgerSnapshot(), "ov:0000000010")
	if ledRule == nil {
		t.Fatal("expected overview:ov:0000000010 ledger rule to be created")
	}
	if ledRule.Status != ledger.StatusHard || ledRule.HardReason != ledger.HardUserConfirmed || ledRule.Provenance != "overview:ov:0000000010" {
		t.Fatalf("unexpected synced ledger rule after mark-hard: %+v", ledRule)
	}
	createdRuleID := ledRule.ID

	// After marking hard, the page offers unhard instead of mark-hard for ov:0000000010.
	_, afterHardView := render(t, a, page{Tab: tabStart, Open: "overview"}, "zh-Hans")
	if !strings.Contains(afterHardView, "overview:unhard:ov:0000000010") || strings.Contains(afterHardView, "overview:hard:ov:0000000010") {
		t.Fatalf("unexpected buttons after mark-hard: %s", afterHardView)
	}

	// 2. Unhard ov:0000000010: keeps active lifecycle, clears HardSource, steps down synced ledger rule.
	res, _ = act(t, a, page{Tab: tabStart, Open: "overview"}, "overview:unhard:ov:0000000010", nil, "zh-Hans")
	if !strings.Contains(res.Toast, "已撤出硬规矩") {
		t.Fatalf("unhard toast = %q", res.Toast)
	}
	ovSnap = a.ov.Snapshot()
	p10 = ovSnap.Patterns["ov:0000000010"]
	if p10.Hard || p10.HardSource != overview.HardSourceNone || p10.Lifecycle != overview.Core {
		t.Fatalf("unexpected overview pattern after unhard: %+v", p10)
	}
	p11 = ovSnap.Patterns["ov:0000000011"]
	if !p11.Hard || p11.HardSource != overview.HardSourceLegacyGrandfathered {
		t.Fatalf("bystander hard pattern must stay intact after unhard: %+v", p11)
	}
	ledRule = findOverviewLedgerRule(a.ledgerSnapshot(), "ov:0000000010")
	if ledRule == nil || ledRule.ID != createdRuleID || ledRule.Status != ledger.StatusActive || ledRule.HardReason != "" {
		t.Fatalf("unexpected synced ledger rule after unhard: %+v", ledRule)
	}

	// 3. Re-mark hard: must reuse existing overview:ov:0000000010 ledger rule instead of duplicating.
	_, _ = act(t, a, page{Tab: tabStart, Open: "overview"}, "overview:hard:ov:0000000010", nil, "en")
	ledRule = findOverviewLedgerRule(a.ledgerSnapshot(), "ov:0000000010")
	if ledRule == nil || ledRule.ID != createdRuleID || ledRule.Status != ledger.StatusHard || ledRule.HardReason != ledger.HardUserConfirmed {
		t.Fatalf("re-marking hard did not reuse ledger rule %s: %+v", createdRuleID, ledRule)
	}

	// Audit logs must be strictly text-free.
	logs := logBuf.String()
	if !strings.Contains(logs, `"op":"user_mark_hard"`) || !strings.Contains(logs, `"op":"user_unhard"`) {
		t.Fatalf("expected user_mark_hard and user_unhard audit logs, got:\n%s", logs)
	}
	if strings.Contains(logs, "deterministic lint checks") || strings.Contains(logs, "standby hard contract") {
		t.Fatalf("overview audit log leaked rule text:\n%s", logs)
	}
}

func TestLedgerPageUnhardButtonAllHardOrigins(t *testing.T) {
	a, _, _ := v05UIApp(t)
	if err := a.led.Update(func(ls *ledger.State) (bool, error) {
		ls.Rules["lr-user-h1"] = &ledger.LedgerRule{
			ID: "lr-user-h1", Kind: ledger.KindRule, Scope: "global",
			Text: "Always pin dependency digests in build manifests", Status: ledger.StatusHard,
			Origin: ledger.OriginUserAuthored, ConfirmedBy: "user", ConfirmedAt: "2026-11-10",
			HardReason: ledger.HardUserConfirmed, FirstSeen: "2026-11-10", LastEvidenceAt: "2026-11-28",
		}
		ls.Rules["lr-seed-h1"] = &ledger.LedgerRule{
			ID: "lr-seed-h1", Kind: ledger.KindRule, Scope: "global",
			Text: "Verify backup checksums before rotating archive snapshots", Status: ledger.StatusHard,
			Origin: ledger.OriginSeedConfirmed, ConfirmedBy: "seed", ConfirmedAt: "2026-11-10",
			HardReason: ledger.HardSeedHard, FirstSeen: "2026-11-10", LastEvidenceAt: "2026-11-28",
		}
		return true, nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"lr-user-h1", "lr-seed-h1"} {
		for _, loc := range []string{"zh-Hans", "en"} {
			_, detail := render(t, a, page{Tab: tabStart, Open: "lr:" + id}, loc)
			if !strings.Contains(detail, "ledger:unhard:"+id) {
				t.Fatalf("%s (%s) missing ledger:unhard button: %s", id, loc, detail)
			}
			if !strings.Contains(detail, "ledger:demote:"+id) || !strings.Contains(detail, "ledger:retire:"+id) {
				t.Fatalf("%s (%s) missing demote or retire button", id, loc)
			}
		}
		_, _ = act(t, a, page{Tab: tabStart, Open: "lr:" + id}, "ledger:unhard:"+id, nil, "zh-Hans")
		r := a.ledgerSnapshot().Rules[id]
		if r.Status != ledger.StatusActive || r.HardReason != "" {
			t.Fatalf("%s not stepped down to active: %+v", id, r)
		}
	}
}
