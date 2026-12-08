package memsrc

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// Pure neutral English synthetic tests for v0.6 PR-3 (P0-4, P0-9, §3.7, I-1, I-2, I-9).

// TestAllocateStandingBudget_PropertyAllDomain exhaustively verifies AllocateStandingBudget(B) over all
// 15,585 integer budgets B in [800, 16384], asserts exact cell-by-cell match with the 8-anchor spec table,
// and compiles a complete multi-band standing fixture across representative budgets asserting strict
// rendered byte bounds Sigma(len(line)+3) <= B and 4K [画] share <= 12% (10.96%) (Opus §8.2-② & §8.5 I-9).
func TestAllocateStandingBudget_PropertyAllDomain(t *testing.T) {
	// 1. Exhaustive verification over every integer B in [800, 16384] (15,585 points).
	count := 0
	for b := BudgetTierMin; b <= BudgetTierMax; b++ {
		count++
		a := AllocateStandingBudget(b)
		if a.Total != b {
			t.Fatalf("B=%d: Total=%d != %d", b, a.Total, b)
		}
		if a.EstMaxLines != max(StandingMinEstLines, (b+StandingEstBytesPerLine-1)/StandingEstBytesPerLine) {
			t.Fatalf("B=%d: unexpected EstMaxLines=%d", b, a.EstMaxLines)
		}
		if a.OverheadReserve != StandingLineOverheadBytes*a.EstMaxLines {
			t.Fatalf("B=%d: OverheadReserve=%d != 8*%d", b, a.OverheadReserve, a.EstMaxLines)
		}
		if a.NetBytes != b-a.OverheadReserve {
			t.Fatalf("B=%d: NetBytes=%d != %d-%d", b, a.NetBytes, b, a.OverheadReserve)
		}
		if a.Cap0 < 0 || a.Cap1A < 0 || a.Cap1B < 0 || a.Cap2 < 0 || a.Cap3 < 0 {
			t.Fatalf("B=%d: negative band cap: %+v", b, a)
		}
		if sum := a.Cap0 + a.Cap1A + a.Cap1B + a.Cap2 + a.Cap3; sum+a.OverheadReserve != b {
			t.Fatalf("B=%d: sum(%d)+ov(%d) = %d != %d", b, sum, a.OverheadReserve, sum+a.OverheadReserve, b)
		}
		if float64(a.Cap3) < 0.15*float64(a.NetBytes) {
			t.Fatalf("B=%d: Cap3=%d < 15%% of NetBytes=%d", b, a.Cap3, a.NetBytes)
		}
		profTotalWithOv := a.Cap1B + a.MaxProfileLines*StandingLineOverheadBytes
		if float64(profTotalWithOv)/float64(b) > 0.12 {
			t.Fatalf("B=%d: Band 1B with overhead = %d (%.2f%%) > 12%%", b, profTotalWithOv, 100*float64(profTotalWithOv)/float64(b))
		}
	}
	if count != 15585 {
		t.Fatalf("domain size = %d, want 15585", count)
	}

	// 2. Exact cell-by-cell verification of all 8 canonical budget anchors (design §3.6.3).
	anchors := []struct {
		b, ov, net, c0, c1a, c1b, c2, c3, m0, m1a, m1b, hard int
	}{
		{BudgetTierMin, 48, 752, 67, 112, 82, 368, 123, 1, 1, 1, 2},
		{BudgetTier1400, 80, 1320, 118, 188, 145, 651, 218, 1, 2, 2, 3},
		{BudgetTier2K, 120, 1928, 173, 259, 212, 959, 325, 2, 4, 3, 4},
		{BudgetTier4K, 232, 3864, 347, 425, 425, 1970, 697, 2, 4, 3, 6},
		{BudgetTier6K, 344, 5800, 522, 638, 609, 2977, 1054, 2, 6, 4, 7},
		{BudgetTier8K, 456, 7736, 696, 850, 773, 3996, 1421, 3, 6, 4, 9},
		{BudgetTier12K, 680, 11608, 950, 1276, 1044, 6074, 2264, 4, 10, 6, 11},
		{BudgetTierMax, 904, 15480, 950, 1400, 1150, 8204, 3776, 4, 10, 7, 14},
	}
	for _, want := range anchors {
		got := AllocateStandingBudget(want.b)
		if got.OverheadReserve != want.ov || got.NetBytes != want.net ||
			got.Cap0 != want.c0 || got.Cap1A != want.c1a || got.Cap1B != want.c1b ||
			got.Cap2 != want.c2 || got.Cap3 != want.c3 ||
			got.MaxHotLines != want.m0 || got.MaxGuardrailLines != want.m1a ||
			got.MaxProfileLines != want.m1b || got.HardLimit != want.hard {
			t.Fatalf("B=%d anchor mismatch:\ngot  = %+v\nwant = %+v", want.b, got, want)
		}
	}
	// Verify exact 4K [画] formula share: (425 + 3*8) / 4096 = 449 / 4096 = 10.96%.
	alloc4K := AllocateStandingBudget(BudgetTier4K)
	share4K := float64(alloc4K.Cap1B+alloc4K.MaxProfileLines*StandingLineOverheadBytes) / float64(BudgetTier4K)
	if math.Abs(share4K-449.0/4096.0) > 1e-9 || share4K > 0.12 {
		t.Fatalf("4K Band 1B share = %.6f, want 449/4096 (<= 0.12)", share4K)
	}

	// 3. Full standing compilation rendered-output verification across all 8 anchors + intermediate budgets
	//    (asserting Sigma(len(line)+3) <= B and 4K rendered [画] <= 12%).
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st := &store.State{Entries: map[string]*entry.Entry{}}
	var ledgerItems []entry.ResidentLedgerItem
	// Band 1A [界] anti-misread guardrails (10 distinct synthetic items).
	guardTopics := []string{
		"direct analytical questions indicate verification rigor rather than frustration",
		"short replies during active sprints indicate agreement to proceed cleanly",
		"requesting primary source citations checks accuracy rather than rejecting proposals",
		"framing trade-offs calmly does not signal lack of investment in the outcome",
		"challenging an unverified assumption aims to strengthen the design quickly",
		"skipping pleasantries during debugging keeps latency low without hostility",
		"pausing a proposal for data evidence is disciplined scope control",
		"preferring structured bullet deltas does not imply dissatisfaction",
		"asking for fallback plans reflects operational readiness rather than pessimism",
		"pointing out missing edge cases early prevents costly rework later",
	}
	for i, gt := range guardTopics {
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:              fmt.Sprintf("lg-synth-%02d", i),
			Kind:            entry.LedgerKindGuardrail,
			Scope:           "global",
			Text:            "Do not misread: " + gt + ".",
			Status:          entry.LedgerStatusActive,
			Origin:          "seed_confirmed",
			GuardrailExempt: true,
			EvidenceCount:   4 + i,
			LastEvidenceAt:  "2026-11-30",
		})
	}
	// Band 2 [硬] hard contracts (16 distinct items across polarities, 2 also hot-slot eligible).
	pols := []string{"check", "act", "communicate", "route"}
	hardVerbs := []string{
		"verify primary documentation before stating metric numbers in review notes",
		"explain multi-option trade-offs in plain prose without unexplained acronyms",
		"preserve existing file boundaries when editing parallel feature branches",
		"inspect failing command exit codes directly before proposing workarounds",
		"report unverified checklist items honestly with exact missing evidence",
		"back up persistent state snapshots before running schema migration scripts",
		"separate objective project facts from subjective team commentary in exports",
		"confirm destructive cleanup scopes explicitly prior to removing archives",
		"attach reproducible test commands beside every bug fix summary",
		"check dependency version pins before regenerating lockfiles automatically",
		"route heavy integration benchmarks to dedicated runner queues on load",
		"highlight breaking wire-format changes at the top of release summaries",
		"keep unrelated modules untouched when landing focused bug patches",
		"validate configuration defaults against strict JSON schemas before publish",
		"surface rollback procedures whenever introducing stateful storage fields",
		"audit newly added test fixtures for zero private identifiers prior to push",
	}
	for i, hv := range hardVerbs {
		reason := "violation_promoted"
		if i < 3 {
			reason = "user_confirmed"
		} else if i < 6 {
			reason = "seed_hard"
		}
		recent := 0
		if i < 2 {
			recent = 3
		}
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 fmt.Sprintf("lr-hard-%02d", i),
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           pols[i%len(pols)],
			CompactText:        "Always " + hv + ".",
			Status:             entry.LedgerStatusHard,
			Origin:             "seed_confirmed",
			HardReason:         reason,
			EvidenceCount:      5 + i,
			ViolationCount:     16 - i,
			RecentViol14d:      recent,
			LastEvidenceAt:     "2026-12-01",
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			MemoryClassV06:     string(entry.ClassUniversalContract),
		})
	}
	// Band 2 regular universal_contract rules (16 distinct items) + workflow_policy rules (6 distinct items).
	regContracts := []string{
		"Attach exact benchmark command outputs beside throughput claims in design briefs.",
		"State explicit schema compatibility windows when deprecating serialized wire fields.",
		"Highlight irreversible storage deletes in bold before running cleanup tooling.",
		"Distinguish reproduced stack traces from unverified root-cause hypotheses clearly.",
		"Include exact package versions when reporting transitive dependency conflicts.",
		"Verify generated migration diffs line by line prior to opening pull requests.",
		"Surface timeout bounds and retry caps alongside every network client wrapper.",
		"List failing test case names verbatim instead of summarizing them loosely.",
		"Confirm timezone offsets explicitly whenever scheduling automated cron jobs.",
		"Keep rollback commands tested against staging snapshots before production rollout.",
		"Document cache invalidation keys whenever introducing read-through memory layers.",
		"Compare before-and-after latency percentiles when tuning hot query indices.",
		"Pin container base image digests rather than floating latest release tags.",
		"Separate formatting-only sweeps from functional behavior patches in commits.",
		"Isolate feature flag defaults so disabled flags introduce zero runtime allocation.",
		"Record exact commit hashes whenever citing historical regression baselines.",
	}
	for i, rc := range regContracts {
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 fmt.Sprintf("lr-cont-%02d", i),
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           pols[i%len(pols)],
			CompactText:        rc,
			Status:             entry.LedgerStatusActive,
			Origin:             "seed_confirmed",
			EvidenceCount:      4,
			LastEvidenceAt:     "2026-11-28",
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			MemoryClassV06:     string(entry.ClassUniversalContract),
		})
	}
	wfPolicies := []string{
		"Coordinate biweekly sprint triage owners before splitting parallel module tasks.",
		"Archive stale Kanban backlog cards after two consecutive release milestones.",
		"Draft quarterly roadmap dependencies ahead of cross-team capacity reviews.",
		"Rotate weekly incident postmortem facilitators across service maintainers.",
		"Tag release candidate branches with semantic milestone numbers every Thursday.",
		"Publish weekly architecture office-hours notes in the shared engineering portal.",
	}
	for i, wp := range wfPolicies {
		ledgerItems = append(ledgerItems, entry.ResidentLedgerItem{
			ID:                 fmt.Sprintf("lr-wf-%02d", i),
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           pols[i%len(pols)],
			CompactText:        wp,
			Status:             entry.LedgerStatusActive,
			Origin:             "seed_confirmed",
			EvidenceCount:      4,
			LastEvidenceAt:     "2026-11-25",
			PermissionPolarity: entry.PermissionNeutral,
			MemoryClassV06:     string(entry.ClassWorkflowPolicy),
		})
	}

	extras := []Extra{{LedgerItems: ledgerItems}}
	// Band 1B [画] profile lines (10 distinct items).
	profLines := []string{
		"Prefers concise root-cause engineering summaries anchored in concrete telemetry.",
		"Values deterministic reproducible builds over ad-hoc manual environment tweaks.",
		"Works primarily across distributed systems, storage engines, and CLI tooling.",
		"Evaluates architecture proposals by failure modes and operational simplicity.",
		"Favors small incremental pull requests with clear automated regression suites.",
		"Expects clear distinction between verified runtime facts and speculative options.",
		"Prioritizes backward compatibility for persistent on-disk state schemas.",
		"Appreciates terse direct feedback loops during intense debugging sessions.",
		"Designs multi-service workflows with explicit ownership boundaries per module.",
		"Treats security hygiene and secret isolation as non-negotiable release gates.",
	}
	for i, pl := range profLines {
		extras = append(extras, Extra{
			Entry:  Entry{ID: fmt.Sprintf("ov:profile:synth%02d", i), Facet: "persona", Text: pl},
			Kind:   entry.KindUnderstanding,
			L1Kind: BucketProfile,
			Score:  130 - i,
			Body:   pl,
			Last:   "2026-11-29",
		})
	}
	// Band 3 [原] principles (12 distinct items).
	princLines := []string{
		"Validate minimal vertical prototypes before committing multi-package rewrites.",
		"Prefer explicit state machines over implicit boolean flag combinations.",
		"Optimize measured bottlenecks rather than speculative micro-optimizations.",
		"Keep data transformation pipelines idempotent across partial retries.",
		"Isolate side-effect boundaries behind narrow testable interfaces.",
		"Prefer boring proven storage primitives when durability matters most.",
		"Eliminate duplicate sources of truth instead of synchronizing drifting mirrors.",
		"Design observability counters alongside core logic rather than retrofitting later.",
		"Choose monotonic identifiers and append-only logs for audit-critical state.",
		"Constrain blast radius with strict file ownership during concurrent tracks.",
		"Preserve crisp invariants at package seams so callers cannot misuse APIs.",
		"Measure memory allocation ceilings directly under realistic batch workloads.",
	}
	for i, pr := range princLines {
		extras = append(extras, Extra{
			Entry:     Entry{ID: fmt.Sprintf("ov:pattern:princ%02d", i), Facet: "judgement", Text: pr},
			Kind:      entry.KindUnderstanding,
			L1Kind:    BucketPrinciple,
			Score:     125 - i,
			Dimension: "decision",
			Body:      pr,
			Last:      "2026-11-29",
		})
	}

	testBudgets := []int{800, 950, 1400, 2048, 3000, 4096, 6144, 8192, 10000, 12288, 16384}
	for _, b := range testBudgets {
		chosen, _ := CompileResident(st, extras, b)
		if len(chosen) == 0 {
			t.Fatalf("B=%d: CompileResident returned 0 standing items", b)
		}
		renderedTotal := 0
		profBytes, profLines := 0, 0
		band2Hard := 0
		for _, c := range chosen {
			sz := len(c.Text) + residentOverhead
			renderedTotal += sz
			if strings.Contains(c.Text, "…") {
				t.Fatalf("B=%d: standing line contains ellipsis truncation: %q", b, c.Text)
			}
			if c.Bucket == BucketProfile {
				profBytes += sz
				profLines++
			}
			if c.Bucket == BucketContract && strings.HasPrefix(c.Text, HardTag) {
				band2Hard++
			}
		}
		if renderedTotal > b {
			t.Fatalf("B=%d: rendered total Sigma(len+3) = %d > %d", b, renderedTotal, b)
		}
		alloc := AllocateStandingBudget(b)
		if profLines > alloc.MaxProfileLines {
			t.Fatalf("B=%d: Band 1B profile lines = %d > max %d", b, profLines, alloc.MaxProfileLines)
		}
		if band2Hard > alloc.HardLimit {
			t.Fatalf("B=%d: Band 2 [硬] count = %d > HardLimit %d", b, band2Hard, alloc.HardLimit)
		}
		if b == BudgetTier4K {
			if float64(profBytes)/float64(BudgetTier4K) > 0.12 {
				t.Fatalf("4K rendered [画] bytes = %d (%.2f%%) > 12%%", profBytes, 100*float64(profBytes)/float64(BudgetTier4K))
			}
		}
	}

	// 4. Compact mode alignment (compactMaxRunes = 65): a 60-rune 3-byte UTF-8 compact line (180 B <= 195 B)
	//    must NOT be destructively clipped to 125 B under B <= 6144.
	compactMultiByte60 := strings.Repeat("甲乙丙丁戊己庚辛壬癸", 6) // 60 3-byte runes = 180 B <= 195 B
	if utf8.RuneCountInString(compactMultiByte60) != 60 || len(compactMultiByte60) != 180 {
		t.Fatalf("unexpected fixture dimensions: runes=%d bytes=%d", utf8.RuneCountInString(compactMultiByte60), len(compactMultiByte60))
	}
	compactExtras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{{
			ID:                 "lr-compact-65",
			Kind:               entry.LedgerKindRule,
			Scope:              "global",
			Polarity:           "check",
			CompactText:        compactMultiByte60,
			Text:               compactMultiByte60 + " extended detail suffix for large budgets.",
			Status:             entry.LedgerStatusHard,
			Origin:             "user_authored",
			HardReason:         "user_confirmed",
			PermissionPolarity: entry.PermissionRestrictOrVerify,
			LastEvidenceAt:     "2026-12-01",
		}},
	}}
	chosenCompact, _ := CompileResident(st, compactExtras, BudgetTier4K)
	if len(chosenCompact) != 1 {
		t.Fatalf("compact mode expected 1 standing line, got %d", len(chosenCompact))
	}
	if StripStandingTag(chosenCompact[0].Text) != compactMultiByte60 {
		t.Fatalf("compact 60-rune (180 B) baseline was unexpectedly clipped:\ngot:  %q\nwant: %q",
			StripStandingTag(chosenCompact[0].Text), compactMultiByte60)
	}
}

// TestWorkflowPolicyBand2SubQuotaAnd60DayDecay verifies P1-4:
//   - workflow_policy inside Band 2 is capped at <= 25% of Band 2 while universal_contract gets >= 75% priority;
//   - workflow_policy quiet >= 60 days automatically decays out of standing.
func TestWorkflowPolicyBand2SubQuotaAnd60DayDecay(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	var cands []Candidate
	pols := []string{"check", "act", "communicate", "route"}
	// 10 fresh workflow_policy candidates trying to flood Band 2 (all distinct wording).
	freshWFTexts := []string{
		"Assign biweekly sprint triage shepherds ahead of cross-module planning kickoffs.",
		"Archive closed Kanban triage swimlanes after two consecutive quarterly releases.",
		"Circulate dependency readiness matrices before quarterly staffing allocations.",
		"Rotate incident retrospective scribes evenly across backend service owners.",
		"Publish weekly architecture guild minutes inside the shared knowledge portal.",
		"Bundle staging release notes every Thursday morning prior to QA freeze.",
		"Label milestone tracking tickets with explicit component ownership prefixes.",
		"Reconcile backlog priority buckets at the close of every monthly review cycle.",
		"Synchronize quarterly engineering OKR dashboards before executive readouts.",
		"Schedule post-release bug bash rotations across platform feature squads.",
	}
	for i, txt := range freshWFTexts {
		cands = append(cands, Candidate{
			ID:                 fmt.Sprintf("wf-fresh-%02d", i),
			Text:               txt,
			Kind:               entry.KindRules,
			Bucket:             BucketContract,
			L1:                 true,
			FromLedger:         true,
			Score:              150 - i, // higher raw score than universal contracts to prove sub-quota & priority still hold
			Polarity:           pols[i%len(pols)],
			Last:               "2026-11-20", // 12 days old (< 60d)
			MemoryClassV06:     string(entry.ClassWorkflowPolicy),
			PermissionPolarity: entry.PermissionNeutral,
		})
	}
	// 2 stale workflow_policy candidates (>= 60 days quiet) -> must decay out of standing completely.
	cands = append(cands,
		Candidate{
			ID:                 "wf-stale-60d",
			Text:               "Prune obsolete sprint board columns every Friday evening automatically.",
			Kind:               entry.KindRules,
			Bucket:             BucketContract,
			L1:                 true,
			FromLedger:         true,
			Score:              200,
			Polarity:           "route",
			Last:               "2026-10-03", // exactly 60 days before 2026-12-02
			MemoryClassV06:     string(entry.ClassWorkflowPolicy),
			PermissionPolarity: entry.PermissionNeutral,
		},
		Candidate{
			ID:                 "wf-stale-90d",
			Text:               "Stamp staging tarball snapshots with dated candidate metadata suffixes.",
			Kind:               entry.KindRules,
			Bucket:             BucketContract,
			L1:                 true,
			FromLedger:         true,
			Score:              210,
			Polarity:           "route",
			Last:               "2026-09-01", // 92 days before 2026-12-02
			MemoryClassV06:     string(entry.ClassWorkflowPolicy),
			PermissionPolarity: entry.PermissionNeutral,
		},
	)
	// 24 distinct universal_contract candidates (enough to fill >=75% of 4K Band 2 + Pass B spillover).
	ucTexts := []string{
		"Verify primary source artifacts directly before stating quantitative findings.",
		"Explain multi-option engineering trade-offs in clear prose without opaque jargon.",
		"Inspect exact exit codes and stderr logs prior to suggesting workaround patches.",
		"State unverified assumptions explicitly instead of guessing missing system behavior.",
		"Confirm destructive cleanup boundaries before removing persistent database files.",
		"Preserve backward wire compatibility whenever introducing serialized JSON fields.",
		"Attach reproducible verification commands beside every delivered bug fix summary.",
		"Audit newly generated test fixtures for zero private identifiers before pushing.",
		"Keep unrelated packages untouched when landing narrow production bug patches.",
		"Surface concrete rollback instructions whenever altering stateful storage layouts.",
		"Compare latency histograms directly before concluding an optimization succeeded.",
		"Validate configuration schemas strictly rather than silently ignoring typos.",
		"Cite exact git commit hashes when referencing prior baseline regressions.",
		"Check transitive dependency licenses and version pins prior to lockfile updates.",
		"Highlight breaking CLI flag behavior at the top of upgrade announcements.",
		"Isolate background goroutine lifecycles with deterministic context cancellation.",
		"Bound HTTP client timeouts explicitly to avoid hung production worker pools.",
		"Log structured error wrappers with actionable context rather than bare strings.",
		"Separate formatting-only sweeps from semantic behavior changes in git history.",
		"Verify idempotency across repeated batch retries before enabling cron execution.",
		"Keep cache invalidation keys synchronized with every write-path state mutation.",
		"Pin container base image digests instead of pulling mutable floating release tags.",
		"Document exact environment variable precedence whenever loading layered configs.",
		"Check concurrent map access under race detection prior to merging shared caches.",
	}
	for i, txt := range ucTexts {
		cands = append(cands, Candidate{
			ID:                 fmt.Sprintf("uc-%02d", i),
			Text:               txt,
			Kind:               entry.KindRules,
			Bucket:             BucketContract,
			L1:                 true,
			FromLedger:         true,
			Score:              110 - i,
			Polarity:           pols[i%len(pols)],
			Last:               "2026-11-28",
			MemoryClassV06:     string(entry.ClassUniversalContract),
			PermissionPolarity: entry.PermissionRestrictOrVerify,
		})
	}

	room := BudgetTier4K
	chosen, traces := ResidentWithinWithOptions(cands, room, ResidentMostFor(room), ResidentOptions{
		AllocMode: StandingAllocV06,
		AsOfDay:   "2026-12-02",
	})
	alloc := AllocateStandingBudget(room)
	maxWFBytes := int(math.Floor(float64(alloc.Cap2) * WorkflowPolicyBand2MaxShare))

	wfBytes, ucBytes := 0, 0
	for _, c := range chosen {
		if c.ID == "wf-stale-60d" || c.ID == "wf-stale-90d" {
			t.Fatalf("stale >=60d workflow_policy %s must decay out of standing", c.ID)
		}
		sz := len(c.Text) + residentOverhead
		if c.isWorkflowPolicy() {
			wfBytes += sz
		} else if c.Bucket == BucketContract {
			ucBytes += sz
		}
	}
	if wfBytes == 0 {
		t.Fatal("expected fresh workflow_policy to occupy non-zero share within <=25% sub-quota")
	}
	if wfBytes > maxWFBytes {
		t.Fatalf("workflow_policy bytes = %d > 25%% Band 2 cap (%d)", wfBytes, maxWFBytes)
	}
	if ucBytes == 0 || float64(wfBytes)/float64(wfBytes+ucBytes) > WorkflowPolicyBand2MaxShare {
		t.Fatalf("workflow_policy share exceeded 25%% of Band 2: wf=%d uc=%d", wfBytes, ucBytes)
	}
	// Verify decayed workflow_policy traces record ephemeral_expired rather than budget_full.
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range traces {
		traceByID[tr.ID] = tr
	}
	for _, staleID := range []string{"wf-stale-60d", "wf-stale-90d"} {
		tr := traceByID[staleID]
		if tr.Disposition != entry.ExitDispRecallOnly || tr.ExcludeReason != entry.ExitReasonEphemeralExpired {
			t.Errorf("stale %s trace = %+v, want recall_only/ephemeral_expired", staleID, tr)
		}
	}
}

// TestHubRulebookCacheDedupGate verifies P0-4 & 12-01 V8①:
//   - Duplicates of active Hub managed rulebook rules (exact, normalized, paraphrase, semantic key/topic overlap,
//     and ExtID lineage) produce 0 standing outputs across Band 0 Hot Slot, Band 1/2 [硬], and Band 2 [契];
//   - Distinct pure personal interaction rules and anti-misread guardrails remain intact.
func TestHubRulebookCacheDedupGate(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	hubRules := []RulebookRule{
		{
			ID:          "hub-rb-01",
			Rulebook:    "sample-rulebook",
			Key:         "ci.offload_build",
			Group:       "ci",
			Text:        "Offload heavy compilation and full test suites to the dedicated remote builder host.",
			CompactText: "Run heavy compilation and tests on the remote builder host.",
			ExtID:       "ext-rb-ci-01",
			Tags:        []string{"rulebook:sample-rulebook", "ci"},
		},
		{
			ID:       "hub-rb-02",
			Rulebook: "sample-rulebook",
			Key:      "release.canary_gate",
			Group:    "release",
			Text:     "Verify canary health metrics in staging before promoting any release to full production traffic.",
			Tags:     []string{"rulebook:sample-rulebook", "release"},
		},
		{
			ID:       "hub-rb-03",
			Rulebook: "sample-rulebook",
			Key:      "security.credential_hygiene",
			Group:    "security",
			Text:     "Never commit API keys, private tokens, or secret config files into public repositories.",
			Tags:     []string{"rulebook:sample-rulebook", "security"},
		},
	}

	st := &store.State{Entries: map[string]*entry.Entry{
		// Band 0 Hot Slot L0 fast-hot entry duplicating hub-rb-01 -> MUST be deduped from Band 0!
		"l0-hot-dup": {
			ID: "l0-hot-dup", Facet: entry.Interaction, Type: "correction", Origin: entry.Behavior, Status: entry.Candidate,
			Text:   "Always offload heavy compilation and full test suites to the dedicated remote builder host!",
			Last:   "2026-12-02",
			Tagged: true,
			Flags:  []string{entry.FlagFastHot + "2026-12-02"},
		},
		// Band 0 Hot Slot L0 pure personal correction -> MUST survive!
		"l0-hot-personal": {
			ID: "l0-hot-personal", Facet: entry.Interaction, Type: "correction", Origin: entry.Behavior, Status: entry.Candidate,
			Text:   "Always show a one-line bottom-line summary at the top before listing table details.",
			Last:   "2026-12-02",
			Tagged: true,
			Flags:  []string{entry.FlagFastHot + "2026-12-02"},
		},
	}}

	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			// Exact/normalized duplicate in Band 2 [硬] -> 0 output.
			{
				ID: "lr-dup-hard-exact", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText: "Never commit API keys, private tokens, or secret config files into public repositories",
				Status:      entry.LedgerStatusHard, Origin: "seed_confirmed", HardReason: "user_confirmed",
				RecentViol14d: 3, LastEvidenceAt: "2026-12-01", PermissionPolarity: entry.PermissionRestrictOrVerify,
			},
			// Paraphrased / topic-overlap duplicate in Band 2 [契] -> 0 output.
			{
				ID: "lr-dup-paraphrase", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "route",
				CompactText: "Run heavy compilation builds and test suites on the remote builder host rather than locally.",
				Status:      entry.LedgerStatusActive, Origin: "seed_confirmed",
				LastEvidenceAt: "2026-12-01", PermissionPolarity: entry.PermissionRestrictOrVerify,
			},
			// Semantic key duplicate (explicit key in Subjects / wording hitting canary release gate) -> 0 output.
			{
				ID: "lr-dup-key", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText: "Check canary health metrics prior to promoting a release to production.",
				Subjects:    []string{"release.canary_gate"},
				Status:      entry.LedgerStatusActive, Origin: "seed_confirmed",
				LastEvidenceAt: "2026-12-01", PermissionPolarity: entry.PermissionRestrictOrVerify,
			},
			// Lineage ExtID duplicate -> 0 output.
			{
				ID: "lr-dup-extid", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "route",
				CompactText: "Keep local workstation responsive during long builds.",
				CoveredIDs:  []string{"ext-rb-ci-01"},
				Status:      entry.LedgerStatusActive, Origin: "seed_confirmed",
				LastEvidenceAt: "2026-12-01", PermissionPolarity: entry.PermissionNeutral,
			},
			// Pure personal [硬] rule (unrelated to Hub rulebooks) -> MUST stand!
			{
				ID: "lr-personal-hard", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "communicate",
				CompactText: "Explain architectural trade-offs in plain prose without undefined internal jargon.",
				Status:      entry.LedgerStatusHard, Origin: "user_authored", HardReason: "user_confirmed",
				LastEvidenceAt: "2026-12-01", PermissionPolarity: entry.PermissionNeutral,
			},
			// Pure personal [契] rule (shares generic word "verify" only, completely distinct topic) -> MUST stand!
			{
				ID: "lr-personal-contract", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText: "Verify primary specification documents directly before citing design rationale.",
				Status:      entry.LedgerStatusActive, Origin: "seed_confirmed",
				LastEvidenceAt: "2026-12-01", PermissionPolarity: entry.PermissionRestrictOrVerify,
			},
			// Pure personal [界] anti-misread guardrail -> MUST stand!
			{
				ID: "lg-personal-guard", Kind: entry.LedgerKindGuardrail, Scope: "global",
				Text:   "Do not equate terse technical questions with impatience or dissatisfaction.",
				Status: entry.LedgerStatusActive, Origin: "seed_confirmed", GuardrailExempt: true,
				LastEvidenceAt: "2026-12-01",
			},
		},
	}}
	// Pass Hub rulebook snapshot via carrier Extras (same path used by memory_source.go -> HubPageWith/CompileResident).
	extras = append(extras, RulebookDedupExtras(hubRules)...)

	chosen, traces := CompileResident(st, extras, BudgetTier4K)
	stood := map[string]Candidate{}
	for _, c := range chosen {
		stood[c.ID] = c
	}

	// Zero Hub-rulebook duplicates across Band 0, Band 1, and Band 2.
	for _, dupID := range []string{"l0-hot-dup", "lr-dup-hard-exact", "lr-dup-paraphrase", "lr-dup-key", "lr-dup-extid"} {
		if _, ok := stood[dupID]; ok {
			t.Errorf("Hub rulebook duplicate %s leaked into standing: %+v", dupID, stood[dupID])
		}
	}
	// Pure personal rules and hot-slot correction MUST stand.
	for _, keepID := range []string{"l0-hot-personal", "lr-personal-hard", "lr-personal-contract", "lg-personal-guard"} {
		if _, ok := stood[keepID]; !ok {
			t.Errorf("distinct personal rule %s was wrongly dropped; stood=%v", keepID, stood)
		}
	}
	// Verify ExitTrace marks deduped items as covered_by_standing pointing to rulebook:sample-rulebook:* (not budget_full).
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range traces {
		traceByID[tr.ID] = tr
	}
	for _, dupID := range []string{"l0-hot-dup", "lr-dup-hard-exact", "lr-dup-paraphrase", "lr-dup-key", "lr-dup-extid"} {
		tr, ok := traceByID[dupID]
		if !ok {
			t.Errorf("missing ExitTrace for deduped item %s", dupID)
			continue
		}
		if tr.Disposition != entry.ExitDispCoveredByStanding || !strings.HasPrefix(tr.CoveredBy, "rulebook:sample-rulebook:") {
			t.Errorf("deduped item %s trace = %+v, want covered_by_standing with rulebook:sample-rulebook:*", dupID, tr)
		}
	}
	// Also verify HubPageWith emits ZERO carrier Extras into memory.entries.
	res, _, err := HubPageWith(st, nil, extras, Params{Contribution: "memory", Limit: 200, ResidentBytes: BudgetTier4K})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range res.Entries {
		if e.ID == "" || strings.HasPrefix(e.ID, "hub-rb-") {
			t.Fatalf("rulebook dedup carrier leaked into memory.entries: %+v", e)
		}
		if e.Standing && slices.Contains([]string{"l0-hot-dup", "lr-dup-hard-exact", "lr-dup-paraphrase", "lr-dup-key", "lr-dup-extid"}, e.ID) {
			t.Fatalf("HubPageWith stood Hub rulebook duplicate %s", e.ID)
		}
	}
}

// TestV06StandingI1AndI2HotSlotGates verifies PR-1 I-1 & I-2 integration plus A/B allocator switching:
//   - I-1: legacy StatusActive rules failing Scheme A (StandingDisqualified=true) never enter permanent standing;
//   - I-2: Band 0 Hot Slot blocks tombstoned lineages, Hub rulebook duplicates, grant_or_relax polarity,
//     adhoc incident shells, and S6 assistant reporting scripts, while admitting clean direct user corrections;
//   - P1-10: Tier 0 user/seed hard rules precede violation_promoted, and overflow hard rules fall smoothly
//     to the head of Band 2 regular contracts without dropping;
//   - A/B switch: StandingAllocV05 vs StandingAllocV06 cleanly toggles allocator behavior.
func TestV06StandingI1AndI2HotSlotGates(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st := &store.State{Entries: map[string]*entry.Entry{
		// Tombstoned L0 fast-hot rule -> blocked from Band 0!
		"l0-hot-tomb": {
			ID: "l0-hot-tomb", Facet: entry.Interaction, Type: "correction", Origin: entry.Behavior, Status: entry.Candidate,
			Text:      "Always list every file hash inside status replies.",
			LedgerRef: "lr-tomb-ref",
			Last:      "2026-12-02",
			Tagged:    true,
			Flags:     []string{entry.FlagFastHot + "2026-12-02"},
		},
		// grant_or_relax L0 fast-hot rule -> blocked from Band 0 (I-2)!
		"l0-hot-grant": {
			ID: "l0-hot-grant", Facet: entry.Interaction, Type: "correction", Origin: entry.Behavior, Status: entry.Candidate,
			Text:   "Automatically force-push release branches without asking for confirmation.",
			Last:   "2026-12-02",
			Tagged: true,
			Flags:  []string{entry.FlagFastHot + "2026-12-02"},
		},
		// Adhoc incident shell L0 fast-hot -> blocked from Band 0 (I-2)!
		"l0-hot-adhoc": {
			ID: "l0-hot-adhoc", Facet: entry.Interaction, Type: "correction", Origin: entry.Behavior, Status: entry.Candidate,
			Text:   "Build #402 failed on staging container due to expired TLS cert.",
			Last:   "2026-12-02",
			Tagged: true,
			Flags:  []string{entry.FlagFastHot + "2026-12-02"},
		},
	}}

	tombstones := []entry.LineageTombstone{
		entry.NewLineageTombstone("lr-tomb-ref", []string{"l0-hot-tomb", "l0-tomb-ev"}, "2026-12-01", "user rejected"),
	}
	hubRules := []RulebookRule{{
		ID:       "hub-rb-hot",
		Rulebook: "sample-rulebook",
		Key:      "ops.hot_duplicate",
		Text:     "Always inspect container restart counts after rolling restarts.",
	}}

	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			// I-1: legacy StatusActive rule failing Scheme A (StandingDisqualified=true, not hot-slot eligible) -> MUST NOT stand!
			{
				ID: "lr-legacy-disqual", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText:          "Legacy active rule that did not pass 11-07 Scheme A.",
				Status:               entry.LedgerStatusActive,
				Origin:               "extracted",
				StandingDisqualified: true,
				HotSlotEligible:      false,
				LastEvidenceAt:       "2026-11-30",
				PermissionPolarity:   entry.PermissionRestrictOrVerify,
			},
			// I-2: Band 0 hot-slot candidate blocked by shared lineage tombstone -> MUST NOT stand!
			{
				ID: "lr-hot-tombstoned", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText:          "Always verify archive manifests twice before sign-off.",
				Status:               entry.LedgerStatusProposed,
				Origin:               "extracted",
				CoveredIDs:           []string{"l0-tomb-ev"},
				StandingDisqualified: true,
				HotSlotEligible:      true,
				LastEvidenceAt:       "2026-12-01",
				PermissionPolarity:   entry.PermissionRestrictOrVerify,
			},
			// I-2: Band 0 hot-slot candidate blocked by Hub rulebook dedup -> MUST NOT stand!
			{
				ID: "lr-hot-rb-dup", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText:          "Always inspect container restart counts after rolling restarts.",
				Status:               entry.LedgerStatusProposed,
				Origin:               "extracted",
				StandingDisqualified: true,
				HotSlotEligible:      true,
				LastEvidenceAt:       "2026-12-01",
				PermissionPolarity:   entry.PermissionRestrictOrVerify,
			},
			// I-2: Band 0 hot-slot candidate with grant_or_relax polarity -> MUST NOT stand!
			{
				ID: "lr-hot-grant", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "act",
				CompactText:          "Skip confirmation and auto-merge pull requests directly.",
				Status:               entry.LedgerStatusProposed,
				Origin:               "extracted",
				StandingDisqualified: true,
				HotSlotEligible:      true,
				LastEvidenceAt:       "2026-12-01",
				PermissionPolarity:   entry.PermissionGrantOrRelax,
			},
			// I-2: Band 0 hot-slot candidate with canned S6 reporting script -> MUST NOT stand!
			{
				ID: "lr-hot-script", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "communicate",
				CompactText:          "When replying to a status check, always use the exact canned phrasing 'Task re-scoped'.",
				Status:               entry.LedgerStatusProposed,
				Origin:               "corroborated_clue",
				StandingDisqualified: true,
				HotSlotEligible:      true,
				LastEvidenceAt:       "2026-12-01",
				PermissionPolarity:   entry.PermissionNeutral,
			},
			// I-2: Clean Band 0 hot-slot direct user correction -> MUST enter Band 0 Hot Slot!
			{
				ID: "lr-hot-clean", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText:          "Always cite exact command outputs before claiming validation passed.",
				Status:               entry.LedgerStatusProposed,
				Origin:               "extracted",
				StandingDisqualified: true,
				HotSlotEligible:      true,
				LastEvidenceAt:       "2026-12-01",
				PermissionPolarity:   entry.PermissionRestrictOrVerify,
			},
			// Qualified user-confirmed rule -> MUST enter Band 2 permanent standing!
			{
				ID: "lr-qualified", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "communicate",
				CompactText:          "Provide plain-language comparison tables when presenting architecture options.",
				Status:               entry.LedgerStatusActive,
				Origin:               "user_authored",
				StandingDisqualified: false,
				LastEvidenceAt:       "2026-12-01",
				PermissionPolarity:   entry.PermissionNeutral,
			},
		},
	}}

	chosen, traces := CompileResidentWithOptions(st, extras, BudgetTier4K, CompileOptions{
		AllocMode:   StandingAllocV06,
		HubRulebook: hubRules,
		Tombstones:  tombstones,
		AsOfDay:     "2026-12-02",
	})
	stood := map[string]Candidate{}
	for _, c := range chosen {
		stood[c.ID] = c
	}

	for _, blocked := range []string{
		"lr-legacy-disqual", "lr-hot-tombstoned", "lr-hot-rb-dup", "lr-hot-grant", "lr-hot-script",
		"l0-hot-tomb", "l0-hot-grant", "l0-hot-adhoc",
	} {
		if _, ok := stood[blocked]; ok {
			t.Errorf("I-1/I-2 blocked item %s leaked into standing: %+v", blocked, stood[blocked])
		}
	}
	if hc, ok := stood["lr-hot-clean"]; !ok || hc.Bucket != BucketHot {
		t.Fatalf("clean Band 0 hot-slot correction must enter Band 0, got %+v (ok=%v)", hc, ok)
	}
	if q, ok := stood["lr-qualified"]; !ok || q.Bucket != BucketContract {
		t.Fatalf("qualified permanent rule must enter Band 2, got %+v (ok=%v)", q, ok)
	}

	// Verify trace reasons for I-1 and tombstoned Band 0 rule.
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range traces {
		traceByID[tr.ID] = tr
	}
	if tr := traceByID["lr-legacy-disqual"]; tr.Disposition != entry.ExitDispRecallOnly || tr.ExcludeReason != entry.ExitReasonPendingUserConfirm {
		t.Errorf("I-1 disqualified trace = %+v, want recall_only/pending_user_confirm", tr)
	}
	if tr := traceByID["lr-hot-tombstoned"]; tr.Disposition != entry.ExitDispExcluded || tr.ExcludeReason != entry.ExitReasonDemotedByCounter {
		t.Errorf("tombstoned hot-slot trace = %+v, want excluded/demoted_by_counter", tr)
	}

	// Verify P1-10 hard-rule overflow (Tier 0 user/seed hard never evicted; excess Tier 1 overflows to Band 2 regular [契]).
	var hardOverflowCands []Candidate
	t0Texts := []string{
		"Verify primary log evidence before claiming service health passed checks.",
		"Confirm destructive storage purge paths explicitly before executing deletes.",
		"Explain architectural trade-offs plainly without undefined internal acronyms.",
	}
	for i, txt := range t0Texts {
		hardOverflowCands = append(hardOverflowCands, Candidate{
			ID: fmt.Sprintf("t0-hard-%d", i), Bucket: BucketContract, Kind: entry.KindRules, L1: true, FromLedger: true,
			Hard: true, HardReason: "user_confirmed", Score: 130 - i, Polarity: []string{"check", "act", "communicate"}[i],
			Text: txt,
		})
	}
	t1Texts := []string{
		"Attach exact reproducible command lines next to every bug fix verification.",
		"Isolate formatting sweeps from functional behavior patches across commits.",
		"Pin container image digests explicitly rather than pulling floating tags.",
		"Document cache invalidation keys whenever introducing memory read buffers.",
		"Validate strict JSON configuration schemas prior to publishing defaults.",
		"Record exact rollback steps alongside stateful database migrations.",
	}
	for i, txt := range t1Texts {
		hardOverflowCands = append(hardOverflowCands, Candidate{
			ID: fmt.Sprintf("t1-hard-%d", i), Bucket: BucketContract, Kind: entry.KindRules, L1: true, FromLedger: true,
			Hard: true, HardReason: "violation_promoted", Score: 120 - i, RecentViol14d: 6 - i, ViolationCount: 6 - i,
			Polarity: []string{"check", "act", "communicate", "route"}[i%4],
			Text:     txt,
		})
	}
	// At BudgetTier4K: v06 HardLimit=6 vs v05 HardLimit=3 (also exercises v05|v06 A/B switch!).
	outV06, _ := ResidentWithinWithOptions(hardOverflowCands, BudgetTier4K, ResidentMostFor(BudgetTier4K), ResidentOptions{AllocMode: StandingAllocV06})
	outV05, _ := ResidentWithinWithOptions(hardOverflowCands, BudgetTier4K, ResidentMostFor(BudgetTier4K), ResidentOptions{AllocMode: StandingAllocV05})
	hardV06, overflowRegV06, hardV05 := 0, 0, 0
	for _, c := range outV06 {
		if strings.HasPrefix(c.Text, HardTag) {
			hardV06++
		} else if strings.HasPrefix(c.ID, "t1-hard-") {
			overflowRegV06++
		}
	}
	for _, c := range outV05 {
		if strings.HasPrefix(c.Text, HardTag) {
			hardV05++
		}
	}
	if hardV06 > AllocateStandingBudget(BudgetTier4K).HardLimit || hardV06 < 4 {
		t.Fatalf("v06 4K hard count = %d, want in [4, 6]", hardV06)
	}
	if overflowRegV06 == 0 {
		t.Fatal("expected excess Tier 1 hard rules beyond HardLimit to overflow into regular Band 2 contracts rather than dropping")
	}
	if hardV05 > HardContractLimit {
		t.Fatalf("v05 4K hard count = %d, want <= %d", hardV05, HardContractLimit)
	}
	// Verify carrier StandingAllocExtra switches CompileResident into v05 mode via HubPageWith too.
	abExtras := append([]Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{ID: "ab-h1", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check", CompactText: "Alpha verification constraint one.", Status: entry.LedgerStatusHard, Origin: "user_authored", HardReason: "user_confirmed", PermissionPolarity: entry.PermissionRestrictOrVerify},
			{ID: "ab-h2", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "act", CompactText: "Beta execution constraint two.", Status: entry.LedgerStatusHard, Origin: "user_authored", HardReason: "user_confirmed", PermissionPolarity: entry.PermissionRestrictOrVerify},
			{ID: "ab-h3", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "communicate", CompactText: "Gamma communication constraint three.", Status: entry.LedgerStatusHard, Origin: "user_authored", HardReason: "user_confirmed", PermissionPolarity: entry.PermissionNeutral},
			{ID: "ab-h4", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "route", CompactText: "Delta routing constraint four.", Status: entry.LedgerStatusHard, Origin: "user_authored", HardReason: "user_confirmed", PermissionPolarity: entry.PermissionRestrictOrVerify},
		},
	}}, StandingAllocExtra(StandingAllocV05))
	abChosenV05, _ := CompileResident(&store.State{Entries: map[string]*entry.Entry{}}, abExtras, BudgetTier4K)
	abHardV05 := 0
	for _, c := range abChosenV05 {
		if strings.HasPrefix(c.Text, HardTag) {
			abHardV05++
		}
	}
	if abHardV05 > HardContractLimit {
		t.Fatalf("StandingAllocExtra(v05) hard count = %d, want <= %d", abHardV05, HardContractLimit)
	}
}

// TestExitTraceLineagePenetrationZeroFalseBudgetFull verifies §3.7 & P0-9:
//   - Portrait guardrail claims sharing backing EvidenceIDs or LedgerRef with a standing ledger guardrail ([界])
//     are neither double-emitted nor traced as false budget_full (traced covered_by_standing instead);
//   - L0 entries linked via LedgerRef, canonical "@ref@day" sighting IDs, or 1-hop abstract->members to a
//     standing [硬]/[契]/[界] rule trace as covered_by_standing with 0 false budget_full;
//   - Pre-filtered portrait claims (overflow/non-standing dimensions) sharing lineage with standing rules are
//     upgraded from pre-trace budget_full to covered_by_standing;
//   - Genuinely uncovered items under tight budget still trace as budget_full.
func TestExitTraceLineagePenetrationZeroFalseBudgetFull(t *testing.T) {
	prevNow := nowFn
	nowFn = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }
	defer func() { nowFn = prevNow }()

	st := &store.State{Entries: map[string]*entry.Entry{
		// L0 backing a standing [界] guardrail (different wording from both ledger & portrait).
		"i-ev-guard": {
			ID: "i-ev-guard", Facet: entry.Persona, Origin: entry.SelfReport, Status: entry.Stable,
			Text:  "Short objective feedback during design reviews does not signal personal frustration.",
			Count: 5, Last: "2026-11-28", Tagged: true, GuardrailExempt: true, LedgerRef: "lg-stand-1",
		},
		// L0 linked by LedgerRef to standing [硬] rule (totally different wording -> low Jaccard!).
		"i-ev-hard": {
			ID: "i-ev-hard", Facet: entry.Interaction, Origin: entry.SelfReport, Status: entry.Stable,
			Text:  "Cross-check source documents before publishing release figures.",
			Count: 6, Last: "2026-11-29", Tagged: true, LedgerRef: "lr-hard-stand",
		},
		// Abstract L0 and its member L0 covered by standing [契] via sighting ID + 1-hop abstract->members.
		"i-abs-cont": {
			ID: "i-abs-cont", Facet: entry.Interaction, Grain: entry.Abstract, Origin: entry.Behavior, Status: entry.Stable,
			Text:  "Keep progress reports anchored to original milestones.",
			Count: 8, Last: "2026-11-29", Tagged: true, Members: []string{"i-mem-cont-1"},
		},
		"i-mem-cont-1": {
			ID: "i-mem-cont-1", Facet: entry.Interaction, Grain: entry.Action, Origin: entry.SelfReport, Status: entry.Stable,
			Text:  "List every milestone status cleanly with evidence links.",
			Count: 5, Last: "2026-11-28", Tagged: true,
		},
	}}

	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{
				ID: "lg-stand-1", Kind: entry.LedgerKindGuardrail, Scope: "global",
				Text:   "Never interpret direct technical questioning as hostility.",
				Status: entry.LedgerStatusActive, Origin: "seed_confirmed", GuardrailExempt: true,
				CoveredIDs: []string{"i-ev-guard@chats/p1@2026-11-28"}, EvidenceCount: 4, LastEvidenceAt: "2026-11-28",
			},
			{
				ID: "lr-hard-stand", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "check",
				CompactText: "Audit underlying raw artifacts prior to summarizing metrics.",
				Status:      entry.LedgerStatusHard, Origin: "user_authored", HardReason: "user_confirmed",
				CoveredIDs: []string{"i-ev-hard@asks/a1@2026-11-29"}, EvidenceCount: 5, LastEvidenceAt: "2026-11-29",
				PermissionPolarity: entry.PermissionRestrictOrVerify,
			},
			{
				ID: "lr-cont-stand", Kind: entry.LedgerKindRule, Scope: "global", Polarity: "communicate",
				CompactText: "Structure status updates around initial goals and verified outputs.",
				Status:      entry.LedgerStatusActive, Origin: "seed_confirmed",
				CoveredIDs: []string{"i-abs-cont@chats/p2@2026-11-29"}, EvidenceCount: 5, LastEvidenceAt: "2026-11-29",
				PermissionPolarity: entry.PermissionNeutral,
			},
		},
		Portrait: &entry.PortraitExportView{
			GeneratedAt: "2026-12-01T08:00:00Z",
			DataThrough: "2026-11-30",
			Claims: []entry.PortraitExportClaim{
				// Dual-source duplicate guardrail sharing i-ev-guard with lg-stand-1 (diverged wording!).
				{
					ID: "pt-guard-dup", Dimension: entry.PortraitDimGuardrails, Status: entry.PortraitStatusConfirmed,
					Text:       "Analytical bluntness reflects focus on correctness rather than anger.",
					SourceKind: "seed_confirmed", GuardrailExempt: true,
					EvidenceIDs: []string{"i-ev-guard"}, UpdatedAt: "2026-11-30",
				},
				// Non-standing portrait dimension (values_beliefs) sharing LedgerRef lr-hard-stand -> must upgrade
				// from pre-trace budget_full to covered_by_standing!
				{
					ID: "pt-val-covered", Dimension: entry.PortraitDimValuesBeliefs, Status: entry.PortraitStatusConfirmed,
					Text:        "Values rigorous empirical evidence over assumptions.",
					SourceKind:  "self_statement",
					EvidenceIDs: []string{"lr-hard-stand", "i-ev-hard"}, UpdatedAt: "2026-11-30",
				},
				// Truly uncovered non-standing portrait dimension -> legitimately remains budget_full!
				{
					ID: "pt-val-uncovered", Dimension: entry.PortraitDimValuesBeliefs, Status: entry.PortraitStatusConfirmed,
					Text:        "Enjoys long-distance cycling and minimalist industrial design aesthetics.",
					SourceKind:  "self_statement",
					EvidenceIDs: []string{"i-unrelated-999"}, UpdatedAt: "2026-11-30",
				},
			},
		},
	}}

	chosen, traces := CompileResident(st, extras, BudgetTier4K)

	// 1. Assert pt-guard-dup is NOT double-emitted alongside lg-stand-1.
	guardCount := 0
	for _, c := range chosen {
		if c.ID == "pt-guard-dup" {
			t.Fatalf("duplicate portrait guardrail pt-guard-dup must not double-emit alongside lg-stand-1")
		}
		if c.Bucket == BucketGuardrail {
			guardCount++
		}
	}
	if guardCount != 1 {
		t.Fatalf("standing guardrail count = %d, want 1 (lg-stand-1 only)", guardCount)
	}

	// 2. Assert 0 false budget_full across all lineage-covered items.
	traceByID := map[string]entry.ExitTraceItem{}
	for _, tr := range traces {
		traceByID[tr.ID] = tr
	}
	wantCovered := map[string]string{
		"pt-guard-dup":   "lg-stand-1",
		"pt-val-covered": "lr-hard-stand",
		"i-ev-guard":     "lg-stand-1",
		"i-ev-hard":      "lr-hard-stand",
		"i-abs-cont":     "lr-cont-stand",
		"i-mem-cont-1":   "lr-cont-stand",
	}
	for id, wantBy := range wantCovered {
		tr, ok := traceByID[id]
		if !ok {
			t.Errorf("missing ExitTrace for covered item %s", id)
			continue
		}
		if tr.Disposition != entry.ExitDispCoveredByStanding || tr.CoveredBy != wantBy || tr.ExcludeReason == entry.ExitReasonBudgetFull {
			t.Errorf("false budget_full / wrong trace for %s: got %+v, want covered_by_standing by %s", id, tr, wantBy)
		}
	}

	// 3. Assert truly uncovered item still reports budget_full.
	if tr := traceByID["pt-val-uncovered"]; tr.Disposition != entry.ExitDispRecallOnly || tr.ExcludeReason != entry.ExitReasonBudgetFull {
		t.Errorf("truly uncovered item pt-val-uncovered trace = %+v, want recall_only/budget_full", tr)
	}
}
