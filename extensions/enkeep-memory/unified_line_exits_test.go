package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/curate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/overview"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ovmigrate"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthOverviewStateFixture(t *testing.T) (*store.State, *overview.Holder, *overview.State) {
	t.Helper()
	st := &store.State{Entries: map[string]*entry.Entry{}}
	st.Entries["e-guard-gh"] = &entry.Entry{
		ID:              "e-guard-gh",
		Facet:           entry.Persona,
		Type:            entry.LedgerKindGuardrail,
		Status:          entry.Stable,
		Origin:          entry.SelfReport,
		Choice:          "不要把花房冬季休眠枝条误当成枯枝丢弃",
		GuardrailExempt: true,
		Count:           2,
		First:           "2026-11-01",
		Last:            "2026-11-15",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/greenhouse-guard",
			Day:    "2026-11-15",
			Space:  "greenhouse-restricted",
			N:      1,
		}},
	}
	st.Entries["e-untrusted-lib"] = &entry.Entry{
		ID:     "e-untrusted-lib",
		Facet:  entry.Persona,
		Status: entry.Stable,
		Origin: entry.Behavior,
		Choice: "图书室北侧书架偏向按颜色摆放",
		Count:  2,
		First:  "2026-11-02",
		Last:   "2026-11-16",
		Evidence: []entry.Evidence{{
			Source:       entry.SrcAgent,
			Ref:          "agents/lib-shelf",
			Day:          "2026-11-16",
			SessionClass: entry.SessionCodingAgent,
			N:            1,
		}},
	}
	st.Entries["e-kitchen-core"] = &entry.Entry{
		ID:     "e-kitchen-core",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Origin: entry.SelfReport,
		Choice: "面团发酵前先核对室温温度计",
		Count:  2,
		First:  "2026-11-03",
		Last:   "2026-11-17",
		Evidence: []entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/bakery-notes",
			Day:    "2026-11-17",
			N:      1,
		}},
	}

	ovH, err := overview.Open(t.TempDir())
	if err != nil {
		t.Fatalf("overview.Open: %v", err)
	}
	if err := ovH.Update(func(s *overview.State) (bool, error) {
		s.Patterns["ov:guardgh"] = &overview.Pattern{
			ID:           "ov:guardgh",
			Facet:        string(entry.Persona),
			Kind:         overview.KindProfileCore,
			RuleType:     "guardrail",
			Lifecycle:    overview.Core,
			Text:         "不要把花房冬季休眠枝条误当成枯枝丢弃",
			OriginSpace:  "greenhouse-restricted",
			EvidenceIDs:  []string{"e-guard-gh"},
			ScenesCount:  2,
			SourcesCount: 2,
			LastEvidence: "2026-11-15",
		}
		s.Patterns["ov:untrusted"] = &overview.Pattern{
			ID:           "ov:untrusted",
			Facet:        string(entry.Persona),
			Kind:         overview.KindProfileCore,
			Lifecycle:    overview.Core,
			Text:         "图书室北侧书架偏向按颜色摆放",
			EvidenceIDs:  []string{"e-untrusted-lib"},
			ScenesCount:  2,
			SourcesCount: 2,
			LastEvidence: "2026-11-16",
		}
		s.Patterns["ov:kitchen"] = &overview.Pattern{
			ID:           "ov:kitchen",
			Facet:        string(entry.Workflow),
			Kind:         overview.KindPrinciple,
			Lifecycle:    overview.Core,
			Text:         "面团发酵前先核对室温温度计",
			EvidenceIDs:  []string{"e-kitchen-core"},
			ScenesCount:  2,
			SourcesCount: 2,
			LastEvidence: "2026-11-17",
		}
		return true, nil
	}); err != nil {
		t.Fatalf("ovH.Update: %v", err)
	}
	return st, ovH, ovH.Snapshot()
}

func TestOverviewExitStateOffByteIdenticalAcrossLiveAndEvalEntries(t *testing.T) {
	t.Setenv(curate.OverviewStandingEnv, "")
	t.Setenv(overview.ApplicabilityMergeEnv, "")
	overview.SetExitApplicabilityMerge(overview.ApplicabilityMergeOff)
	t.Cleanup(func() { overview.SetExitApplicabilityMerge(overview.ApplicabilityMergeOff) })
	memsrc.ClearPagePoolCache()

	st, ovH, ov := synthOverviewStateFixture(t)
	legacyExtras := overview.Exits(ov)
	legacyRecallOnly := overview.ExitsRecallOnly(nil, ov)

	// 1. Live online entry (memory_source.go: buildExtras) in default mode.
	a := &app{ov: ovH}
	liveExtras := a.buildExtras(st, false, "2026-12-01")
	gotLive, _ := json.Marshal(liveExtras)
	wantLive, _ := json.Marshal(legacyExtras)
	if string(gotLive) != string(wantLive) {
		t.Fatalf("live buildExtras (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotLive, wantLive)
	}

	// 2. Live online entry in single-source recall-only mode.
	aSingle := &app{
		ov: ovH,
		c:  &curate.Curator{Cfg: curate.Config{OverviewStanding: curate.OverviewStandingSingle}},
	}
	liveSingleExtras := aSingle.buildExtras(st, false, "2026-12-01")
	gotSingle, _ := json.Marshal(liveSingleExtras)
	wantSingle, _ := json.Marshal(legacyRecallOnly)
	if string(gotSingle) != string(wantSingle) {
		t.Fatalf("live buildExtras single-source (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotSingle, wantSingle)
	}

	// 3. Offline exits_cli.go entry (collectStandingEntries).
	cliStanding, err := collectStandingEntries(st, ov, nil, memsrc.ResidentBytes)
	if err != nil {
		t.Fatalf("collectStandingEntries: %v", err)
	}
	wantCLIStanding, err := collectStandingEntriesWithExtras(st, nil, legacyExtras, memsrc.ResidentBytes)
	if err != nil {
		t.Fatalf("collectStandingEntriesWithExtras: %v", err)
	}
	gotCLI, _ := json.Marshal(cliStanding)
	wantCLI, _ := json.Marshal(wantCLIStanding)
	if string(gotCLI) != string(wantCLI) {
		t.Fatalf("exits_cli collectStandingEntries (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotCLI, wantCLI)
	}

	// 4. Hardeval entry (hardeval.go: buildHeV05DayBundle).
	heBundle := buildHeV05DayBundle(st, ov, heFilter{}, "", "2026-12-01", heV05Options{})
	gotHE, _ := json.Marshal(heBundle.extras)
	wantHE, _ := json.Marshal(legacyExtras)
	if string(gotHE) != string(wantHE) {
		t.Fatalf("hardeval buildHeV05DayBundle (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotHE, wantHE)
	}

	// 5. Hardeval collab entry (hardeval_collab.go: collabHubPage1).
	collabGot := collabHubPage1(st, ov, heFilter{}, "2026-12-01", memsrc.ResidentBytes)
	cleanOv := &overview.State{Patterns: map[string]*overview.Pattern{}}
	for id, p := range ov.Patterns {
		if p != nil && p.Used() && len(p.Categories) == 0 && p.OriginSpace == "" {
			cleanOv.Patterns[id] = p
		}
	}
	daySt := &store.State{Entries: map[string]*entry.Entry{}}
	for id, e := range st.Entries {
		if len(e.Cats()) == 0 && e.OriginSpace == "" {
			daySt.Entries[id] = e
		}
	}
	wantCollabPage, _, err := memsrc.PageWith(daySt, nil, overview.Exits(cleanOv), memsrc.Params{
		Limit:         memsrc.MaxLimit,
		ResidentBytes: memsrc.ResidentBytes,
	})
	if err != nil {
		t.Fatalf("baseline collab PageWith: %v", err)
	}
	gotCollab, _ := json.Marshal(collabGot)
	wantCollab, _ := json.Marshal(wantCollabPage.Entries)
	if string(gotCollab) != string(wantCollab) {
		t.Fatalf("hardeval_collab collabHubPage1 (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotCollab, wantCollab)
	}

	// 6. ovmigrate/shadow.go entry (both standing and SingleSource).
	migExtras := ovmigrate.Extras(ovmigrate.CompileInput{St: st, Overview: ov, SingleSource: false})
	gotMig, _ := json.Marshal(migExtras)
	if string(gotMig) != string(wantLive) {
		t.Fatalf("ovmigrate.Extras (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotMig, wantLive)
	}
	migSingle := ovmigrate.Extras(ovmigrate.CompileInput{St: st, Overview: ov, SingleSource: true})
	gotMigSingle, _ := json.Marshal(migSingle)
	if string(gotMigSingle) != string(wantSingle) {
		t.Fatalf("ovmigrate.Extras single-source (off) differs from stateless legacy:\ngot=%s\nwant=%s", gotMigSingle, wantSingle)
	}
}

func TestGuardrailInRestrictedSpaceExportsUnderApplicabilityMergeOn(t *testing.T) {
	t.Setenv(curate.OverviewStandingEnv, "")
	t.Setenv(overview.ApplicabilityMergeEnv, "")
	overview.SetExitApplicabilityMerge(overview.ApplicabilityMergeOn)
	t.Cleanup(func() { overview.SetExitApplicabilityMerge(overview.ApplicabilityMergeOff) })
	memsrc.ClearPagePoolCache()

	st, ovH, ov := synthOverviewStateFixture(t)

	// Confirm the counterexample: without state, RuleType is ignored under merge=on so the guardrail
	// in a restricted space loses its exemption and falls back to ov:cat:space:.
	stateless := overview.Exits(ov)
	for _, x := range stateless {
		if strings.HasPrefix(x.Entry.ID, "ov:guardrail:") {
			t.Fatalf("stateless overview.Exits should not grant guardrail exemption under merge=on: %+v", x)
		}
	}

	hasGuardrail := func(extras []memsrc.Extra) bool {
		for _, x := range extras {
			if strings.HasPrefix(x.Entry.ID, "ov:guardrail:") && x.GuardrailExempt {
				return true
			}
		}
		return false
	}

	// Live online entry (memory_source.go: standing and single-source recall-only).
	a := &app{ov: ovH}
	if ex := a.buildExtras(st, false, "2026-12-01"); !hasGuardrail(ex) {
		t.Fatalf("live buildExtras under merge=on failed to export restricted-space guardrail: %+v", ex)
	}
	aSingle := &app{
		ov: ovH,
		c:  &curate.Curator{Cfg: curate.Config{OverviewStanding: curate.OverviewStandingSingle}},
	}
	if ex := aSingle.buildExtras(st, false, "2026-12-01"); !hasGuardrail(ex) {
		t.Fatalf("live buildExtras single-source under merge=on failed to export restricted-space guardrail: %+v", ex)
	}

	// Offline exits_cli.go entry.
	cliStanding, err := collectStandingEntries(st, ov, nil, memsrc.ResidentBytes)
	if err != nil {
		t.Fatalf("collectStandingEntries under merge=on: %v", err)
	}
	foundCLI := false
	for _, e := range cliStanding {
		if strings.HasPrefix(e.ID, "ov:guardrail:") {
			foundCLI = true
			break
		}
	}
	if !foundCLI {
		t.Fatalf("exits_cli collectStandingEntries under merge=on failed to export restricted-space guardrail: %+v", cliStanding)
	}

	// Hardeval entry (hardeval.go: buildHeV05DayBundle).
	heBundle := buildHeV05DayBundle(st, ov, heFilter{}, "", "2026-12-01", heV05Options{})
	if !hasGuardrail(heBundle.extras) {
		t.Fatalf("hardeval buildHeV05DayBundle under merge=on failed to export restricted-space guardrail: %+v", heBundle.extras)
	}

	// ovmigrate/shadow.go entry (both standing and SingleSource).
	if ex := ovmigrate.Extras(ovmigrate.CompileInput{St: st, Overview: ov, SingleSource: false}); !hasGuardrail(ex) {
		t.Fatalf("ovmigrate.Extras under merge=on failed to export restricted-space guardrail: %+v", ex)
	}
	if ex := ovmigrate.Extras(ovmigrate.CompileInput{St: st, Overview: ov, SingleSource: true}); !hasGuardrail(ex) {
		t.Fatalf("ovmigrate.Extras single-source under merge=on failed to export restricted-space guardrail: %+v", ex)
	}
}
