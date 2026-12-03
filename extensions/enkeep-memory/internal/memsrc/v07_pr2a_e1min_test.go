package memsrc

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/profile"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/recall"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestE1MinDefaultOffAndWireCompatibility(t *testing.T) {
	var p Params
	if p.E1Min {
		t.Fatal("Params.E1Min must default to false")
	}
	var opts ResidentOptions
	if opts.E1MinLayout {
		t.Fatal("ResidentOptions.E1MinLayout must default to false")
	}
	if opts.ResidentHardFirst {
		t.Fatal("ResidentOptions.ResidentHardFirst must default to false")
	}
	b, err := json.Marshal(Params{Contribution: "memory", Limit: 50, ResidentBytes: 4096, E1Min: true})
	if err != nil {
		t.Fatal(err)
	}
	raw := string(b)
	if strings.Contains(raw, "e1") || strings.Contains(raw, "E1Min") || strings.Contains(raw, "resident") {
		t.Fatalf("Params JSON leaked wire-invisible field: %s", raw)
	}
}

func TestE1MinHubPoolExcludesWeakRelations(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()
	defer ClearPagePoolCache()

	st := &store.State{
		Entries: map[string]*entry.Entry{
			"w-strong-owns": {
				ID: "w-strong-owns", Facet: entry.World, Text: "Alpha owns gateway-svc",
				Status: entry.Stable, Count: 3, Last: "2026-11-30", Tagged: true,
				Origin: entry.Behavior, Subject: "Alpha", Predicate: "owns", Object: "gateway-svc",
			},
			"w-weak-about": {
				ID: "w-weak-about", Facet: entry.World, Text: "Alpha is about sync",
				Status: entry.Stable, Count: 2, Last: "2026-12-01", Tagged: true,
				Origin: entry.Behavior, Subject: "Alpha", Predicate: "about", Object: "sync",
			},
			"w-weak-circle": {
				ID: "w-weak-circle", Facet: entry.World, Text: "Alex same_circle Sam",
				Status: entry.Stable, Count: 2, Last: "2026-12-01", Tagged: true,
				Origin: entry.Behavior, Subject: "Alex", Predicate: "same_circle", Object: "Sam",
			},
			"w-weak-stale-wait": {
				ID: "w-weak-stale-wait", Facet: entry.World, Text: "Alpha waiting_on vendor",
				Status: entry.Stable, Count: 2, Last: "2026-10-01", Tagged: true,
				Origin: entry.Behavior, Subject: "Alpha", Predicate: "waiting_on", Object: "vendor",
			},
			"w-fresh-wait": {
				ID: "w-fresh-wait", Facet: entry.World, Text: "Alpha waiting_on review",
				Status: entry.Stable, Count: 2, Last: "2026-11-30", Tagged: true,
				Origin: entry.Behavior, Subject: "Alpha", Predicate: "waiting_on", Object: "review",
			},
			"w-pinned-about": {
				ID: "w-pinned-about", Facet: entry.World, Text: "Alpha is about core architecture",
				Status: entry.Stable, Count: 2, Last: "2026-11-30", Tagged: true, Pinned: true,
				Origin: entry.SelfReport, Subject: "Alpha", Predicate: "about", Object: "architecture",
			},
		},
	}

	resOff, _, err := HubPageWith(st, nil, nil, Params{Contribution: "memory", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	offIDs := ids(resOff)
	for _, want := range []string{"w-strong-owns", "w-weak-about", "w-weak-circle", "w-weak-stale-wait", "w-fresh-wait", "w-pinned-about"} {
		if !slices.Contains(offIDs, want) {
			t.Fatalf("E1Min=false must keep %s for 0.6.2 compatibility; got %v", want, offIDs)
		}
	}

	resOn, _, err := HubPageWith(st, nil, nil, Params{Contribution: "memory", Limit: 100, E1Min: true})
	if err != nil {
		t.Fatal(err)
	}
	onIDs := ids(resOn)
	for _, kept := range []string{"w-strong-owns", "w-fresh-wait", "w-pinned-about"} {
		if !slices.Contains(onIDs, kept) {
			t.Fatalf("E1Min=true unexpectedly dropped %s; got %v", kept, onIDs)
		}
	}
	for _, dropped := range []string{"w-weak-about", "w-weak-circle", "w-weak-stale-wait"} {
		if slices.Contains(onIDs, dropped) {
			t.Fatalf("E1Min=true must drop weak relation %s matching Pool(); got %v", dropped, onIDs)
		}
	}

	// Verify recall.Line(e) body is untouched (no wrappers, no synthetic headers, no type tags).
	for _, got := range resOn.Entries {
		if got.Standing {
			continue
		}
		orig := st.Entries[got.ID]
		if orig == nil {
			continue
		}
		wantLine := strings.TrimSpace(recall.Line(orig))
		if got.Text != wantLine {
			t.Fatalf("entry %s recall text mutated under E1Min: got %q want %q", got.ID, got.Text, wantLine)
		}
	}
}

func TestE1MinSummaryCapsAndFixedSubjects(t *testing.T) {
	defer ClearPagePoolCache()

	longSentence := strings.Repeat("这是用于测试汇总块字节硬帽与泛词收窄的纯合成示例语句。", 20) // > 1,500 UTF-8 bytes
	st := &store.State{Entries: map[string]*entry.Entry{}}
	pv := &entry.PortraitExportView{
		DataThrough: "2026-12-01",
		BioOverview: longSentence,
		Claims: []entry.PortraitExportClaim{
			{
				ID:        "pc-guard-1",
				Dimension: entry.PortraitDimGuardrails,
				Status:    entry.PortraitStatusConfirmed,
				Text:      longSentence,
				Subjects:  []string{"AlphaProj", "OverbroadTag"},
				UpdatedAt: "2026-12-01",
			},
			{
				ID:        "pc-think-1",
				Dimension: entry.PortraitDimThinkingDecision,
				Status:    entry.PortraitStatusConfirmed,
				Text:      longSentence,
				Subjects:  []string{"BetaProj", "NoiseSubj"},
				UpdatedAt: "2026-12-01",
			},
			{
				ID:         "pc-sens-1",
				Dimension:  entry.PortraitDimHealthLifestyle,
				Status:     entry.PortraitStatusConfirmed,
				Text:       longSentence,
				Categories: []string{"health"},
				Subjects:   []string{"HealthOverflowTag"},
				UpdatedAt:  "2026-12-01",
			},
		},
	}
	sum := &profile.Summary{
		Version:     profile.CurrentVersion,
		Day:         "2026-12-01",
		SourceCount: 3,
		Overview:    longSentence,
		Recent:      []string{longSentence},
		Sections: []profile.Section{
			{
				Facet:    entry.Workflow,
				Group:    "smooth",
				Summary:  longSentence,
				Points:   []profile.Point{{ID: "pt-1", Text: "verify canary logs before rollout", Last: "2026-12-01"}},
				Subjects: []string{"AlphaProj", "DeployNoise"},
			},
		},
		Sensitive: []profile.SensitiveSection{
			{
				Category: "finance",
				Summary:  longSentence,
				Points:   []profile.Point{{ID: "pt-s1", Text: "monthly budget review", Last: "2026-12-01"}},
			},
		},
	}
	extras := []Extra{{Portrait: pv}}

	resOff, _, err := HubPageWith(st, sum, extras, Params{Contribution: "memory", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	resOn, _, err := HubPageWith(st, sum, extras, Params{Contribution: "memory", Limit: 100, E1Min: true})
	if err != nil {
		t.Fatal(err)
	}

	offByID := map[string]Entry{}
	for _, e := range resOff.Entries {
		offByID[e.ID] = e
	}
	onByID := map[string]Entry{}
	for _, e := range resOn.Entries {
		onByID[e.ID] = e
	}

	// Sanity check: E1Min=false retains >600 B text and extraSubj overflow.
	if len(offByID["portrait:guardrails"].Text) <= maxSummaryEntryBytes {
		t.Fatalf("expected legacy portrait:guardrails > %d B, got %d B", maxSummaryEntryBytes, len(offByID["portrait:guardrails"].Text))
	}
	if !slices.Contains(offByID["portrait:guardrails"].Subjects, "AlphaProj") {
		t.Fatalf("expected legacy portrait:guardrails to carry extraSubj AlphaProj, got %v", offByID["portrait:guardrails"].Subjects)
	}
	if !slices.Contains(offByID["profile:workflow"].Subjects, "AlphaProj") {
		t.Fatalf("expected legacy profile:workflow to carry sec.Subjects AlphaProj, got %v", offByID["profile:workflow"].Subjects)
	}

	// Under E1Min=true: all summary blocks <= 600 B valid UTF-8, static Rank unchanged, zero extraSubj overflow.
	summaryIDs := []string{
		"portrait:overview",
		"portrait:guardrails",
		"portrait:thinking_decision",
		"portrait:cat:health:pc-sens-1",
		"profile:overview",
		"profile:workflow",
		"profile:cat:finance",
	}
	overflowTags := []string{"AlphaProj", "BetaProj", "OverbroadTag", "NoiseSubj", "HealthOverflowTag", "DeployNoise"}
	for _, id := range summaryIDs {
		got, ok := onByID[id]
		if !ok {
			t.Fatalf("missing summary entry %s under E1Min=true", id)
		}
		orig, ok := offByID[id]
		if !ok {
			t.Fatalf("missing summary entry %s under E1Min=false", id)
		}
		if len(got.Text) > maxSummaryEntryBytes {
			t.Errorf("%s text exceeded %d B under E1Min=true: got %d B", id, maxSummaryEntryBytes, len(got.Text))
		}
		if !utf8.ValidString(got.Text) {
			t.Errorf("%s text is not valid UTF-8 after clipping", id)
		}
		if got.Rank != orig.Rank {
			t.Errorf("%s static Rank changed under E1Min: got %d want %d", id, got.Rank, orig.Rank)
		}
		for _, bad := range overflowTags {
			if slices.Contains(got.Subjects, bad) {
				t.Errorf("%s leaked overflow subject %q under E1Min=true: %v", id, bad, got.Subjects)
			}
		}
		if len(got.Subjects) == 0 {
			t.Errorf("%s lost all fixed subjects under E1Min=true", id)
		}
	}
}

func TestE1MinSameProjectInfraNeighbors(t *testing.T) {
	defer ClearPagePoolCache()

	st := &store.State{
		Entries: map[string]*entry.Entry{
			"w-alpha": {
				ID:     "w-alpha",
				Facet:  entry.Workflow,
				Text:   "Alpha gateway checks canary health before switching traffic",
				Status: entry.Stable,
				Count:  3,
				Last:   "2026-12-01",
				Tagged: true,
				Origin: entry.Behavior,
				Object: "Alpha",
				Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "Alpha"}},
			},
		},
		Graph: &store.Graph{
			Nodes: map[string]*store.Node{
				"n-proj-alpha": {ID: "n-proj-alpha", Type: "project", Name: "Alpha", Status: "active"},
				"n-proj-beta":  {ID: "n-proj-beta", Type: "project", Name: "Beta", Status: "active"},
				"n-repo-alpha": {ID: "n-repo-alpha", Type: "repo", Name: "alpha-api", Status: "active"},
				"n-sys-alpha":  {ID: "n-sys-alpha", Type: "system", Name: "alpha-gw", Status: "active"},
				"n-res-box":    {ID: "n-res-box", Type: "machine", Name: "build-box-01", Status: "active"},
				"n-tool-cli":   {ID: "n-tool-cli", Type: "tool", Name: "alpha-cli", Status: "active"},
				"n-repo-beta":  {ID: "n-repo-beta", Type: "repo", Name: "beta-ui", Status: "active"},
				"n-person-a":   {ID: "n-person-a", Type: "person", Name: "Alex Park", Status: "active"},
				"n-org-acme":   {ID: "n-org-acme", Type: "org", Name: "Acme Corp", Status: "active"},
			},
			Assertions: map[string]*store.Assertion{
				"a1": {ID: "a1", S: "n-repo-alpha", P: "repo_of", O: "n-proj-alpha", Status: "active"},
				"a2": {ID: "a2", S: "n-proj-alpha", P: "runs_on", O: "n-sys-alpha", Status: "active"},
				"a3": {ID: "a3", S: "n-proj-alpha", P: "deployed_on", O: "n-res-box", Status: "active"},
				"a4": {ID: "a4", S: "n-proj-alpha", P: "uses_tool", O: "n-tool-cli", Status: "active"},
				// Non-whitelisted skeleton edges that legacy SkeletonNeighbors returns but E1-min must exclude:
				"a5": {ID: "a5", S: "n-person-a", P: "assigned", O: "n-proj-alpha", Status: "active"},
				"a6": {ID: "a6", S: "n-proj-alpha", P: "depends_on", O: "n-proj-beta", Status: "active"},
				"a7": {ID: "a7", S: "n-proj-alpha", P: "member_of", O: "n-org-acme", Status: "active"},
				// Cross-project edges pointing at a repo owned strictly by foreign project Beta must be blocked:
				"a8":  {ID: "a8", S: "n-repo-beta", P: "repo_of", O: "n-proj-beta", Status: "active"},
				"a9":  {ID: "a9", S: "n-proj-alpha", P: "uses_tool", O: "n-repo-beta", Status: "active"},
				"a10": {ID: "a10", S: "n-sys-alpha", P: "part_of", O: "n-repo-beta", Status: "active"},
			},
		},
	}

	e := st.Entries["w-alpha"]
	legacySubjs := Subjects(st, e)
	if !slices.Contains(legacySubjs, "Alex Park") && !slices.Contains(legacySubjs, "Beta") {
		t.Fatalf("expected legacy Subjects to include untyped skeleton neighbor (Alex Park or Beta), got %v", legacySubjs)
	}

	e1Subjs := SubjectsE1Min(st, e)
	for _, want := range []string{"Alpha", "alpha-api", "alpha-gw", "build-box-01", "alpha-cli"} {
		if !slices.Contains(e1Subjs, want) {
			t.Errorf("SubjectsE1Min missing whitelisted same-project infra neighbor %q; got %v", want, e1Subjs)
		}
	}
	for _, forbid := range []string{"Alex Park", "Beta", "Acme Corp", "beta-ui"} {
		if slices.Contains(e1Subjs, forbid) {
			t.Errorf("SubjectsE1Min leaked non-infra or foreign-project neighbor %q; got %v", forbid, e1Subjs)
		}
	}

	// Verify HubPageWith wires SubjectsE1Min when E1Min=true and ClearPagePoolCache releases infraIdxCache.
	resOn, _, err := HubPageWith(st, nil, nil, Params{Contribution: "memory", Limit: 50, E1Min: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(resOn.Entries) != 1 || !slices.Equal(resOn.Entries[0].Subjects, e1Subjs) {
		t.Fatalf("HubPageWith E1Min=true subjects mismatch: got %v want %v", resOn.Entries, e1Subjs)
	}
	ClearPagePoolCache()
	poolRet, standRet, skelRet := CacheRetained()
	if poolRet || standRet || skelRet {
		t.Fatalf("ClearPagePoolCache left retained caches: pool=%v standing=%v skeleton=%v", poolRet, standRet, skelRet)
	}
}

func TestE1MinStandingLayout4KByteExactAnd16KReorder(t *testing.T) {
	defer ClearPagePoolCache()

	cands := []Candidate{
		{ID: "hot-1", Text: "[热] Confirm dry-run output before touching production", Kind: entry.KindRules, Bucket: BucketHot, UserOwned: true, Pinned: true, Hard: true, Score: 990, Last: "2026-12-01"},
		{ID: "g-1", Text: "Never guess user preference when requirements conflict", Kind: entry.KindRules, Bucket: BucketGuardrail, GuardrailExempt: true, FromLedger: true, Score: 960, Last: "2026-12-01"},
		{ID: "g-2", Text: "Always distinguish verified facts from assumptions", Kind: entry.KindRules, Bucket: BucketGuardrail, GuardrailExempt: true, FromLedger: true, Score: 950, Last: "2026-12-01"},
		{ID: "g-3", Text: "Do not silently skip failing smoke checks", Kind: entry.KindRules, Bucket: BucketGuardrail, GuardrailExempt: true, FromLedger: true, Score: 940, Last: "2026-12-01"},
		{ID: "g-4", Text: "Quote exact command output before claiming green CI", Kind: entry.KindRules, Bucket: BucketGuardrail, GuardrailExempt: true, FromLedger: true, Score: 930, Last: "2026-12-01"},
		{ID: "g-5", Text: "Keep external issue titles in plain English", Kind: entry.KindRules, Bucket: BucketGuardrail, GuardrailExempt: true, FromLedger: true, Score: 920, Last: "2026-12-01"},
		{ID: "g-6", Text: "Preserve read-only snapshots untouched during verification", Kind: entry.KindRules, Bucket: BucketGuardrail, GuardrailExempt: true, FromLedger: true, Score: 910, Last: "2026-12-01"},
		{ID: "p-1", Text: "Engineering lead focused on deterministic verification workflows", Kind: entry.KindUnderstanding, Bucket: BucketProfile, L1: true, TraceKind: TraceKindPortraitClaim, Score: 880, Last: "2026-12-01"},
		{ID: "p-2", Text: "Prefers concise status tables over narrative prose", Kind: entry.KindUnderstanding, Bucket: BucketProfile, L1: true, TraceKind: TraceKindPortraitClaim, Score: 870, Last: "2026-12-01"},
		{ID: "h-1", Text: "Never run compiler builds on the low-RAM Mac host", Kind: entry.KindRules, Bucket: BucketContract, FromLedger: true, Hard: true, Polarity: "check", Score: 955, Last: "2026-12-01"},
		{ID: "h-2", Text: "Always verify pre and post hashes on read-only datasets", Kind: entry.KindRules, Bucket: BucketContract, FromLedger: true, Hard: true, Polarity: "act", Score: 945, Last: "2026-12-01"},
		{ID: "h-3", Text: "Never read or list frozen holdout evaluation directories", Kind: entry.KindRules, Bucket: BucketContract, FromLedger: true, Hard: true, Polarity: "route", Score: 935, Last: "2026-12-01"},
		{ID: "c-1", Text: "Report numbered progress after every major milestone", Kind: entry.KindRules, Bucket: BucketContract, FromLedger: true, Hard: false, Polarity: "communicate", Score: 860, Last: "2026-12-01"},
		{ID: "c-2", Text: "Rebase onto latest main before squash merging pull requests", Kind: entry.KindRules, Bucket: BucketContract, FromLedger: true, Hard: false, Polarity: "act", Score: 850, Last: "2026-12-01"},
		{ID: "r-1", Text: "When trade-offs arise between speed and verifiability, prefer reproducible evidence（两端：快迭代 vs 可验证）", Kind: entry.KindUnderstanding, Bucket: BucketPrinciple, L1: true, Dimension: "decision", Score: 840, Last: "2026-12-01"},
		{ID: "r-2", Text: "Prefer surgical minimal diffs over broad speculative refactors（例外：显式重构任务）", Kind: entry.KindUnderstanding, Bucket: BucketPrinciple, L1: true, Dimension: "thinking", Score: 830, Last: "2026-12-01"},
	}

	// 1. Budgets <= 4K must be strictly byte-for-byte identical between E1MinLayout=false and E1MinLayout=true.
	for _, budget := range []int{BudgetTier2K, BudgetTier4K} {
		a0, _ := ResidentWithinWithOptions(cands, budget, ResidentMostFor(budget), ResidentOptions{E1MinLayout: false})
		r2, _ := ResidentWithinWithOptions(cands, budget, ResidentMostFor(budget), ResidentOptions{E1MinLayout: true})
		if len(a0) != len(r2) {
			t.Fatalf("budget=%d length changed: a0=%d r2=%d", budget, len(a0), len(r2))
		}
		for i := range a0 {
			if a0[i].ID != r2[i].ID || a0[i].Text != r2[i].Text {
				t.Fatalf("budget=%d mismatch at row %d: a0=(%s,%q) r2=(%s,%q)", budget, i, a0[i].ID, a0[i].Text, r2[i].ID, r2[i].Text)
			}
		}
	}

	// 2. At 16K (> BudgetTier4K): exact permutation, equal bytes, top [热] + first 4 [界] char-equal,
	//    followed immediately by Band 2 [硬] (so first [硬] is row 6 <= 6), then [界] ext, [画], [契], [原].
	a016, _ := ResidentWithinWithOptions(cands, BudgetTierMax, ResidentMostFor(BudgetTierMax), ResidentOptions{E1MinLayout: false})
	r216, _ := ResidentWithinWithOptions(cands, BudgetTierMax, ResidentMostFor(BudgetTierMax), ResidentOptions{E1MinLayout: true})

	a0Lines := make([]string, len(a016))
	r2Lines := make([]string, len(r216))
	a0Bytes, r2Bytes := 0, 0
	for i, c := range a016 {
		a0Lines[i] = c.ID + "|" + c.Text
		a0Bytes += len(c.Text)
	}
	for i, c := range r216 {
		r2Lines[i] = c.ID + "|" + c.Text
		r2Bytes += len(c.Text)
	}
	if a0Bytes != r2Bytes {
		t.Fatalf("16K byte sum changed: a0=%d r2=%d", a0Bytes, r2Bytes)
	}
	sa0 := slices.Clone(a0Lines)
	sr2 := slices.Clone(r2Lines)
	slices.Sort(sa0)
	slices.Sort(sr2)
	if !slices.Equal(sa0, sr2) {
		t.Fatalf("16K R2 is not an exact permutation of 0.6.2:\na0=%v\nr2=%v", a0Lines, r2Lines)
	}

	// Verify exact top 5 items: 1 hot + 4 core guardrails identical to a016.
	if len(r216) < 10 {
		t.Fatalf("expected >= 10 standing items at 16K, got %d", len(r216))
	}
	for i := 0; i < 5; i++ {
		if a016[i].ID != r216[i].ID || a016[i].Text != r216[i].Text {
			t.Fatalf("16K top hot+core-guardrail mismatch at index %d: a0=%s r2=%s", i, a016[i].ID, r216[i].ID)
		}
	}

	// Verify exact E1-min section sequence: hot -> core guardrails (4) -> hard (3) -> ext guardrails (2) -> profile (2) -> contracts (2) -> principles (2).
	wantOrder := []string{
		"hot-1",
		"g-1", "g-2", "g-3", "g-4",
		"h-1", "h-2", "h-3",
		"g-5", "g-6",
		"p-1", "p-2",
		"c-1", "c-2",
		"r-1", "r-2",
	}
	gotOrder := make([]string, len(r216))
	for i, c := range r216 {
		gotOrder[i] = c.ID
	}
	if !slices.Equal(gotOrder, wantOrder) {
		t.Fatalf("16K E1-min slot order mismatch:\ngot:  %v\nwant: %v", gotOrder, wantOrder)
	}
	// First [硬] must be at 1-based row 6 (<= 6), moved ahead of 0.6.2's row 10.
	firstHardA0, firstHardR2 := 0, 0
	for i, c := range a016 {
		if strings.HasPrefix(c.Text, HardTag) {
			firstHardA0 = i + 1
			break
		}
	}
	for i, c := range r216 {
		if strings.HasPrefix(c.Text, HardTag) {
			firstHardR2 = i + 1
			break
		}
	}
	if firstHardR2 != 6 || firstHardA0 <= firstHardR2 {
		t.Fatalf("unexpected first [硬] row: a0=%d r2=%d (want r2=6 < a0)", firstHardA0, firstHardR2)
	}

	// Verify E1MinExtra carrier propagates cleanly through CompileResident & HubPageWith.
	st := &store.State{Entries: map[string]*entry.Entry{}}
	ledgerItems := []entry.ResidentLedgerItem{
		{ID: "lg-1", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive, Text: "Never guess conflicting user preferences without explicit confirmation", GuardrailExempt: true, LastEvidenceAt: "2026-12-01"},
		{ID: "lg-2", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive, Text: "Always separate verified measurements from tentative assumptions", GuardrailExempt: true, LastEvidenceAt: "2026-12-01"},
		{ID: "lg-3", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive, Text: "Do not silently omit failing verification checks in reports", GuardrailExempt: true, LastEvidenceAt: "2026-12-01"},
		{ID: "lg-4", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive, Text: "Keep external commit messages strictly in plain English", GuardrailExempt: true, LastEvidenceAt: "2026-12-01"},
		{ID: "lg-5", Kind: entry.LedgerKindGuardrail, Status: entry.LedgerStatusActive, Text: "Preserve frozen evaluation snapshots untouched during offline runs", GuardrailExempt: true, LastEvidenceAt: "2026-12-01"},
		{ID: "lr-1", Kind: entry.LedgerKindRule, Status: entry.LedgerStatusHard, Text: "Verify SHA-256 digests before publishing release binaries", Polarity: "check", LastEvidenceAt: "2026-12-01"},
	}
	baseExtras := []Extra{{LedgerItems: ledgerItems}}
	e1Extras := []Extra{{LedgerItems: ledgerItems}, E1MinExtra(true)}
	compiledOff, _ := CompileResident(st, baseExtras, BudgetTierMax)
	compiledOn, _ := CompileResident(st, e1Extras, BudgetTierMax)
	if len(compiledOff) != 6 || len(compiledOn) != 6 {
		t.Fatalf("unexpected compiled standing counts: off=%d on=%d", len(compiledOff), len(compiledOn))
	}
	if compiledOff[4].ID != "lg-5" || compiledOff[5].ID != "lr-1" {
		t.Fatalf("expected off order lg-5 then lr-1, got %s then %s", compiledOff[4].ID, compiledOff[5].ID)
	}
	if compiledOn[4].ID != "lr-1" || compiledOn[5].ID != "lg-5" {
		t.Fatalf("expected E1MinExtra order lr-1 (row 5) then lg-5 (row 6), got %s then %s", compiledOn[4].ID, compiledOn[5].ID)
	}
}
