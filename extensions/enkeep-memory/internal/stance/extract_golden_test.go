package stance

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
)

type fakeStanceModel struct {
	mu       sync.Mutex
	calls    []model.Request
	answers  map[string]string
	fallback string
}

func (f *fakeStanceModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, r)
	f.mu.Unlock()

	var in struct {
		Unit struct {
			Ref string `json:"ref"`
		} `json:"unit"`
	}
	_ = json.Unmarshal([]byte(r.User), &in)
	ans := f.answers[in.Unit.Ref]
	if ans == "" {
		ans = f.fallback
	}
	if ans == "" {
		ans = `{"candidates":[]}`
	}
	usedModel := "gemini-2.5-flash"
	if len(r.Models) > 0 {
		usedModel = r.Models[0]
	}
	return model.Response{
		Text:      ans,
		Model:     usedModel,
		InTokens:  250,
		OutTokens: 120,
	}, nil
}

func TestExtractGolden_MultiSourceAndContract1(t *testing.T) {
	fm := &fakeStanceModel{
		answers: map[string]string{
			// 1) Verified self design note: emits 1 domain_principle, 1 topic stance, and 1 leaked AI rule (must be rejected).
			"docs/arch-01": `{
				"candidates": [
					{
						"layer": "domain_principle",
						"domain": "work",
						"topic": "data isolation",
						"stance_summary": "Separate experimental memory layers into independent storage files before enabling production reads",
						"reasoning_principle": "Physical file isolation guarantees zero blast radius on core state during rollouts",
						"counterexample": "Shared transactional invariants requiring single-file atomicity",
						"quote": "put new experimental layers in their own file before serving live traffic",
						"confidence": "high"
					},
					{
						"layer": "stance",
						"domain": "work",
						"topic": "cache invalidation",
						"projects": ["atlas-core"],
						"entities": ["snapshot-cache"],
						"stance_summary": "Refresh serving snapshots on write-side publish rather than polling files per request",
						"reasoning_principle": "Eliminates hot-path disk I/O and lock contention under concurrent reads",
						"counterexample": "Offline one-shot CLI diagnostics",
						"quote": "build immutable snapshots in publish instead of reading files on every request",
						"confidence": "high"
					},
					{
						"layer": "domain_principle",
						"domain": "work",
						"topic": "assistant formatting",
						"stance_summary": "The assistant must always wrap shell snippets in fenced markdown blocks",
						"reasoning_principle": "Improves terminal readability",
						"counterexample": "Plain text logs",
						"quote": "always wrap shell snippets in markdown fences",
						"confidence": "high"
					}
				]
			}`,
			// 2) Unattributed recording recap: must be forced into tentative_unverified + speaker_verified=false.
			"recordings/rec-recap-01": `{
				"candidates": [
					{
						"layer": "stance",
						"domain": "work",
						"topic": "pricing tiers",
						"projects": ["beacon-cloud"],
						"stance_summary": "Keep starter tier usage-based while reserving flat contracts for enterprise teams",
						"quote": "starter tier stays usage-based and enterprise uses flat contracts",
						"confidence": "high"
					}
				]
			}`,
			// 3) Stale KB doc: must preserve stale_fetched_at on source citation.
			"docs/stale-01": `{
				"candidates": [
					{
						"layer": "stance",
						"domain": "health",
						"topic": "marathon training",
						"entities": ["zone2-running"],
						"stance_summary": "Prioritize low-heart-rate aerobic base miles over weekly speed intervals",
						"quote": "focus on zone-2 aerobic miles before adding speed intervals",
						"confidence": "medium"
					}
				]
			}`,
		},
	}

	units := []Unit{
		// Metadata-only pending_sync recording (Contract 1) -> MUST skip without calling model!
		{
			Source: "S11",
			Ref:    "recordings/rec-pending-01",
			Day:    "2026-12-10",
			Body:   "",
			Meta: &kbsrc.Meta{
				BodyState: kbsrc.BodyStatePendingSync,
				BodyBytes: 0,
			},
			SpeakerStatus:   SpeakerUnverifiedRecap,
			SpeakerVerified: false,
		},
		// Metadata-only denied_permission doc (Contract 1) -> MUST skip without calling model!
		{
			Source: "docs",
			Ref:    "docs/denied-01",
			Day:    "2026-12-10",
			Body:   "",
			Meta: &kbsrc.Meta{
				BodyState: kbsrc.BodyStateDeniedPermission,
				BodyBytes: 0,
			},
			SpeakerStatus:   SpeakerVerifiedSelf,
			SpeakerVerified: true,
		},
		// Valid verified-self doc.
		{
			Source:           "docs",
			Ref:              "docs/arch-01",
			Day:              "2026-12-11",
			Title:            "Storage Architecture Note",
			Body:             "We should put new experimental layers in their own file before serving live traffic, and build immutable snapshots in publish instead of reading files on every request.",
			HasSummaryOrBody: true,
			Meta: &kbsrc.Meta{
				BodyState: kbsrc.BodyStateComplete,
				BodyBytes: 512,
			},
			SpeakerStatus:   SpeakerVerifiedSelf,
			SpeakerVerified: true,
			Projects:        []string{"atlas-core"},
		},
		// Unattributed recording recap.
		{
			Source:           "S11",
			Ref:              "recordings/rec-recap-01",
			Day:              "2026-12-12",
			Title:            "Quarterly Planning Recap",
			Body:             "Summary: starter tier stays usage-based and enterprise uses flat contracts.",
			HasSummaryOrBody: true,
			Meta: &kbsrc.Meta{
				BodyState: kbsrc.BodyStateComplete,
				BodyBytes: 256,
			},
			SpeakerStatus:   SpeakerUnverifiedRecap,
			SpeakerVerified: false,
			Projects:        []string{"beacon-cloud"},
		},
		// Stale KB body doc (Contract 1 IsStale() == true).
		{
			Source:           "docs",
			Ref:              "docs/stale-01",
			Day:              "2026-12-13",
			Title:            "Training Log",
			Body:             "Focus on zone-2 aerobic miles before adding speed intervals.",
			HasSummaryOrBody: true,
			Meta: &kbsrc.Meta{
				BodyState:           kbsrc.BodyStateComplete,
				BodyBytes:           128,
				BodyFetchedAt:       "2026-12-12T08:00:00Z",
				BodySourceUpdatedAt: "2026-12-13T09:00:00Z",
			},
			SpeakerStatus:   SpeakerVerifiedSelf,
			SpeakerVerified: true,
		},
	}

	// Pass a route contaminated with GPT models to prove SanitizeNoGPTRoute strips them before wire calls.
	dirtyRoute := &model.Route{
		Primary:   []string{"gpt-5.4", "gemini-2.5-flash"},
		Long:      "openai/o3",
		Short:     "claude-haiku-5-5",
		Fallback:  []string{"gpt-4o", "claude-sonnet-5-5"},
		LongAbove: 16000,
		Timeout:   180,
	}

	dir := t.TempDir()
	now := func() time.Time { return time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC) }
	rep, err := RunBackfill(context.Background(), dir, units, fm, BackfillOptions{
		Days:           30,
		MaxConcurrency: 2,
		MaxRPM:         60,
		MemoryYieldMiB: 240,
		MemorySampler:  func() int64 { return 120 },
		Now:            now,
		Route:          dirtyRoute,
	})
	if err != nil {
		t.Fatalf("RunBackfill failed: %v", err)
	}

	// 2 metadata-only units skipped, 3 attempted.
	if rep.SkippedMetadataOnly != 2 {
		t.Errorf("SkippedMetadataOnly = %d, want 2", rep.SkippedMetadataOnly)
	}
	if rep.Attempted != 3 {
		t.Errorf("Attempted = %d, want 3", rep.Attempted)
	}
	// 4 valid records inserted (2 from arch-01, 1 from recap, 1 from stale-01), 1 AI rule rejected.
	if rep.Inserted != 4 {
		t.Errorf("Inserted = %d, want 4", rep.Inserted)
	}
	if rep.Rejected != 1 || rep.RejectBreakdown[RejectAIRule] != 1 {
		t.Errorf("Rejected = %d breakdown=%+v, want 1 ai_operation_rule", rep.Rejected, rep.RejectBreakdown)
	}

	// Verify ZERO GPT/OpenAI models were ever sent in model requests.
	for i, req := range fm.calls {
		if len(req.Models) == 0 {
			t.Errorf("call %d had empty Models chain", i)
		}
		for _, m := range req.Models {
			if IsForbiddenGPTModel(m) {
				t.Errorf("call %d sent forbidden model %q", i, m)
			}
		}
	}

	st, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	// Metadata-only refs must NOT be recorded in ProcessedRefs so they are retried once bodies sync.
	if _, ok := st.ProcessedRefs["recordings/rec-pending-01"]; ok {
		t.Errorf("pending_sync ref wrongly marked processed")
	}
	if _, ok := st.ProcessedRefs["docs/denied-01"]; ok {
		t.Errorf("denied_permission ref wrongly marked processed")
	}
	if len(st.ProcessedRefs) != 3 {
		t.Errorf("ProcessedRefs len = %d, want 3", len(st.ProcessedRefs))
	}

	// Inspect exported views for speaker verification and stale marker.
	views := ExportViews(st)
	if len(views) != 4 {
		t.Fatalf("ExportViews len = %d, want 4", len(views))
	}
	var sawVerifiedPrinciple, sawUnverifiedRecap, sawStale bool
	for _, v := range views {
		if v.Rank < RankUnverifiedMin || v.Rank > RankHighMax {
			t.Errorf("view %s rank=%d out of [%d,%d]", v.ID, v.Rank, RankUnverifiedMin, RankHighMax)
		}
		if v.Layer == LayerDomainPrinciple && v.Topic == "data isolation" {
			sawVerifiedPrinciple = true
			if !v.SpeakerVerified {
				t.Errorf("expected data isolation principle to be speaker_verified=true")
			}
		}
		if v.Topic == "pricing tiers" {
			sawUnverifiedRecap = true
			if v.SpeakerVerified {
				t.Errorf("unverified recap view must have speaker_verified=false")
			}
			if v.RecordStatus != StatusTentativeUnverified {
				t.Errorf("unverified recap view record_status=%q, want tentative_unverified", v.RecordStatus)
			}
			if !strings.HasPrefix(v.Text, "[未核实说话人·参考]") {
				t.Errorf("unverified recap view missing caveat prefix: %q", v.Text)
			}
		}
		if v.Topic == "marathon training" {
			sawStale = true
			if !strings.Contains(v.Text, "[快照过期]") {
				t.Errorf("stale KB stance missing stale tag: %q", v.Text)
			}
		}
	}
	if !sawVerifiedPrinciple || !sawUnverifiedRecap || !sawStale {
		t.Errorf("missing expected exported views: principle=%v recap=%v stale=%v",
			sawVerifiedPrinciple, sawUnverifiedRecap, sawStale)
	}

	// Second RunBackfill over the exact same units must skip all 3 processed refs (0 new model calls).
	prevCalls := len(fm.calls)
	rep2, err := RunBackfill(context.Background(), dir, units, fm, BackfillOptions{
		Days:          30,
		MemorySampler: func() int64 { return 120 },
		Now:           now,
		Route:         dirtyRoute,
	})
	if err != nil {
		t.Fatalf("second RunBackfill failed: %v", err)
	}
	if rep2.SkippedProcessed != 3 || rep2.Attempted != 0 || len(fm.calls) != prevCalls {
		t.Errorf("idempotent second run unexpected: skipped=%d attempted=%d calls=%d->%d",
			rep2.SkippedProcessed, rep2.Attempted, prevCalls, len(fm.calls))
	}
}

func TestRunBackfill_MemoryYieldAndDryRunAndGPTRefusal(t *testing.T) {
	dir := t.TempDir()
	fm := &fakeStanceModel{
		fallback: `{"candidates":[{"layer":"stance","domain":"work","topic":"queueing","projects":["atlas-core"],"stance_summary":"Use bounded worker queues","quote":"always bound worker queues","confidence":"medium"}]}`,
	}
	units := []Unit{
		{
			Source: "docs", Ref: "docs/u1", Day: "2026-12-15",
			Body: "Always bound worker queues to protect memory.", HasSummaryOrBody: true,
			SpeakerStatus: SpeakerVerifiedSelf, SpeakerVerified: true, Projects: []string{"atlas-core"},
		},
		{
			Source: "docs", Ref: "docs/u2", Day: "2026-12-15",
			Body: "Always bound worker queues in batch jobs.", HasSummaryOrBody: true,
			SpeakerStatus: SpeakerVerifiedSelf, SpeakerVerified: true, Projects: []string{"atlas-core"},
		},
	}

	// 1) GPT-only route fails closed before any call.
	_, err := RunBackfill(context.Background(), dir, units, fm, BackfillOptions{
		Route: &model.Route{Primary: []string{"gpt-5.4"}},
	})
	if !errors.Is(err, ErrNoAllowedModel) {
		t.Fatalf("GPT-only backfill err = %v, want ErrNoAllowedModel", err)
	}

	// 2) DryRun extracts without writing stances-state.json.
	repDry, err := RunBackfill(context.Background(), dir, units, fm, BackfillOptions{
		DryRun:        true,
		Days:          30,
		MemorySampler: func() int64 { return 100 },
		Now:           func() time.Time { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("dry-run backfill err: %v", err)
	}
	if repDry.Extracted == 0 {
		t.Errorf("dry-run extracted 0 records")
	}
	if _, _, exists := Stat(dir); exists {
		t.Errorf("dry-run must not write stances-state.json")
	}

	// 3) Memory pressure > threshold yields immediately without attempting any unit.
	repYield, err := RunBackfill(context.Background(), dir, units, fm, BackfillOptions{
		Days:           30,
		MemoryYieldMiB: 240,
		MemorySampler:  func() int64 { return 280 },
		Now:            func() time.Time { return time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("yield backfill err: %v", err)
	}
	if !repYield.Yielded || repYield.Attempted != 0 {
		t.Errorf("expected immediate memory yield: yielded=%v attempted=%d reason=%q",
			repYield.Yielded, repYield.Attempted, repYield.YieldReason)
	}
}
