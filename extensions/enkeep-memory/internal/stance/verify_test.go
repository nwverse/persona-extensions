package stance

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
)

func TestValidateAndClassify_RejectsAIOperationRules(t *testing.T) {
	ctx := SpeakerContext{
		Source:          "S1",
		Ref:             "chats/session-1",
		Day:             "2026-12-10",
		SpeakerStatus:   SpeakerVerifiedSelf,
		SpeakerVerified: true,
	}

	aiCases := []Candidate{
		{
			Layer:              LayerDomainPrinciple,
			Domain:             DomainWork,
			Topic:              "plugin onboarding",
			StanceSummary:      "The assistant must always check the plugin marketplace before creating custom connectors",
			ReasoningPrinciple: "Standardizing tool calls keeps extension maintenance small",
			Counterexample:     "Except when the protocol lacks the required method",
			Quote:              "always check the plugin marketplace first",
			Confidence:         ConfidenceHigh,
		},
		{
			Layer:              LayerStance,
			Domain:             DomainWork,
			Topic:              "reply formatting",
			TopicAliases:       []string{"response format"},
			StanceSummary:      "Assistant replies should start with a two-line summary and omit boilerplate",
			Quote:              "start every reply with a two-line summary",
			Confidence:         ConfidenceHigh,
		},
		{
			Layer:              LayerDomainPrinciple,
			Domain:             DomainWork,
			Topic:              "工具整合策略",
			StanceSummary:      "助手必须优先整合已有工具调用，不得随意新增重复插件",
			ReasoningPrinciple: "减少工具碎片化与提示词负担",
			Counterexample:     "独立隔离通道除外",
			Quote:              "优先整合已有工具，不要重复造插件",
			Confidence:         ConfidenceHigh,
		},
		{
			Layer:              LayerStance,
			Domain:             DomainWork,
			Topic:              "model routing",
			Entities:           []string{"router"},
			StanceSummary:      "Fallback model routing should avoid exceeding the token budget on small steps",
			Quote:              "keep fallback model routing within the token budget",
			Confidence:         ConfidenceMedium,
		},
	}

	for i, cand := range aiCases {
		_, reason := ValidateAndClassify(cand, ctx)
		if reason != RejectAIRule {
			t.Errorf("case %d (%q): got reject=%q, want %q", i, cand.Topic, reason, RejectAIRule)
		}
	}
}

func TestValidateAndClassify_AcceptsDomainPrincipleAndStance(t *testing.T) {
	ctx := SpeakerContext{
		Source:          "docs",
		Ref:             "docs/design-note-01",
		Day:             "2026-12-11",
		SpeakerStatus:   SpeakerVerifiedSelf,
		SpeakerVerified: true,
		Projects:        []string{"atlas-core"},
	}

	dpCand := Candidate{
		Layer:              LayerDomainPrinciple,
		Domain:             DomainWork,
		Topic:              "storage isolation",
		StanceSummary:      "Keep independent lifecycles in physically separate state files rather than sharing one mutable store",
		ReasoningPrinciple: "Independent rollback and blast-radius isolation outweigh minor schema duplication",
		Counterexample:     "Tightly coupled transactional invariants that require single-file atomic updates",
		Quote:              "separate lifecycles belong in separate files so one experiment cannot corrupt the core state",
		Confidence:         ConfidenceHigh,
	}
	rec, reason := ValidateAndClassify(dpCand, ctx)
	if reason != RejectNone {
		t.Fatalf("domain_principle rejected unexpectedly: %s", reason)
	}
	if !strings.HasPrefix(rec.ID, "dp-") {
		t.Errorf("domain_principle ID = %q, want dp-* prefix", rec.ID)
	}
	if rec.Status != StatusActive || rec.Confidence != ConfidenceHigh || !rec.HasVerifiedSelfSource() {
		t.Errorf("unexpected status/confidence/verified: %+v", rec)
	}

	stCand := Candidate{
		Layer:              LayerStance,
		Domain:             DomainWork,
		Topic:              "release cadence",
		TopicAliases:       []string{"shipping rhythm"},
		Projects:           []string{"atlas-core"},
		StanceSummary:      "Prefer weekly small batched releases over quarterly monolith drops for atlas-core",
		ReasoningPrinciple: "Smaller batches shorten feedback loops and simplify bisecting regressions",
		Counterexample:     "Breaking wire-protocol migrations that require coordinated client upgrades",
		Quote:              "weekly small releases beat quarterly big-bang drops on atlas-core",
		Confidence:         ConfidenceMedium,
	}
	stRec, reason := ValidateAndClassify(stCand, ctx)
	if reason != RejectNone {
		t.Fatalf("stance rejected unexpectedly: %s", reason)
	}
	if !strings.HasPrefix(stRec.ID, "st-") {
		t.Errorf("stance ID = %q, want st-* prefix", stRec.ID)
	}
	if stRec.Status != StatusActive || stRec.Confidence != ConfidenceMedium {
		t.Errorf("unexpected stance status/confidence: %+v", stRec)
	}
}

func TestValidateAndClassify_AnchoringAndCompletenessGates(t *testing.T) {
	ctx := SpeakerContext{
		Source:          "S1",
		Ref:             "chats/room-1",
		Day:             "2026-12-12",
		SpeakerStatus:   SpeakerVerifiedSelf,
		SpeakerVerified: true,
	}

	t.Run("stance without project/entity/alias anchor", func(t *testing.T) {
		_, reason := ValidateAndClassify(Candidate{
			Layer:         LayerStance,
			Domain:        DomainWork,
			Topic:         "remote work",
			StanceSummary: "Async written updates scale better than daily standup meetings",
			Quote:         "written updates scale better than daily meetings",
		}, ctx)
		if reason != RejectMissingAnchor {
			t.Fatalf("got %q, want %q", reason, RejectMissingAnchor)
		}
	})

	t.Run("domain_principle without counterexample", func(t *testing.T) {
		_, reason := ValidateAndClassify(Candidate{
			Layer:              LayerDomainPrinciple,
			Domain:             DomainWork,
			Topic:              "hiring bar",
			StanceSummary:      "Optimize engineering hiring for ownership and clear communication",
			ReasoningPrinciple: "High-ownership teammates reduce coordination overhead",
			Quote:              "hire for ownership and clarity over raw puzzle speed",
		}, ctx)
		if reason != RejectMissingCounterexample {
			t.Fatalf("got %q, want %q", reason, RejectMissingCounterexample)
		}
	})

	t.Run("vague personality trait", func(t *testing.T) {
		_, reason := ValidateAndClassify(Candidate{
			Layer:         LayerStance,
			Domain:        DomainGeneral,
			Topic:         "style",
			TopicAliases:  []string{"personality"},
			StanceSummary: "User is pragmatic",
			Quote:         "I try to be pragmatic",
		}, ctx)
		if reason != RejectVaguePersonality {
			t.Fatalf("got %q, want %q", reason, RejectVaguePersonality)
		}
	})

	t.Run("verbatim paraphrase of single quote", func(t *testing.T) {
		quote := "Always benchmark tail latency before changing the storage engine layout"
		_, reason := ValidateAndClassify(Candidate{
			Layer:              LayerDomainPrinciple,
			Domain:             DomainWork,
			Topic:              "performance benchmarking",
			StanceSummary:      quote,
			ReasoningPrinciple: "Tail latency regressions hide behind mean numbers",
			Counterexample:     "Throwaway prototypes",
			Quote:              quote,
		}, ctx)
		if reason != RejectParaphrase {
			t.Fatalf("got %q, want %q", reason, RejectParaphrase)
		}
	})
}

func TestValidateAndClassify_SpeakerVerifiabilityDowngrade(t *testing.T) {
	cases := []struct {
		name      string
		spkStatus string
	}{
		{"unverified_recap", SpeakerUnverifiedRecap},
		{"reported", SpeakerReported},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := SpeakerContext{
				Source:          "S11",
				Ref:             "recordings/rec-200",
				Day:             "2026-12-12",
				SpeakerStatus:   tc.spkStatus,
				SpeakerVerified: false,
				Projects:        []string{"horizon-web"},
			}
			// Even if the model tries to claim high confidence and verified_self,
			// Gate 3 must strictly downgrade it.
			cand := Candidate{
				Layer:         LayerStance,
				Domain:        DomainWork,
				Topic:         "pricing model",
				Projects:      []string{"horizon-web"},
				StanceSummary: "Prefer usage-based tiers over flat enterprise seats for horizon-web",
				Confidence:    ConfidenceHigh,
				SourceRefs: []SourceRef{{
					Source:          "S11",
					Ref:             "recordings/rec-200",
					Day:             "2026-12-12",
					Quote:           "usage-based tiers fit horizon-web better than flat seats",
					SpeakerStatus:   SpeakerVerifiedSelf,
					SpeakerVerified: true,
				}},
			}
			rec, reason := ValidateAndClassify(cand, ctx)
			if reason != RejectNone {
				t.Fatalf("unexpected reject: %s", reason)
			}
			if rec.Status != StatusTentativeUnverified {
				t.Errorf("status = %q, want %q", rec.Status, StatusTentativeUnverified)
			}
			if rec.Confidence != ConfidenceTentative {
				t.Errorf("confidence = %q, want %q", rec.Confidence, ConfidenceTentative)
			}
			if rec.HasVerifiedSelfSource() {
				t.Errorf("HasVerifiedSelfSource() = true, want false")
			}
			for _, ref := range rec.SourceRefs {
				if ref.SpeakerVerified {
					t.Errorf("source ref still marked speaker_verified=true: %+v", ref)
				}
				if ref.SpeakerStatus != tc.spkStatus {
					t.Errorf("source ref speaker_status = %q, want %q", ref.SpeakerStatus, tc.spkStatus)
				}
			}
			view := ExportViewFromRecord(rec)
			if view.SpeakerVerified {
				t.Errorf("exported view SpeakerVerified = true, want false")
			}
			if view.Rank != RankUnverifiedMin {
				t.Errorf("exported view rank = %d, want %d", view.Rank, RankUnverifiedMin)
			}
			if !strings.HasPrefix(view.Text, "[未核实说话人·参考]") {
				t.Errorf("exported text missing unverified prefix: %q", view.Text)
			}
		})
	}
}

func TestSanitizeNoGPTRoute(t *testing.T) {
	orig := &model.Route{
		Primary:   []string{"gpt-5.4", "gemini-2.5-flash", "openai/o3-mini"},
		Long:      "gpt-5-pro",
		Short:     "claude-haiku-5-5",
		Fallback:  []string{"o1-preview", "claude-sonnet-5-5", "codex-mini", "o4-mini"},
		LongAbove: 16000,
		Timeout:   180,
	}
	origPrimary := slices.Clone(orig.Primary)
	clean, err := SanitizeNoGPTRoute(orig)
	if err != nil {
		t.Fatalf("SanitizeNoGPTRoute failed: %v", err)
	}
	// Must not mutate input route.
	if !slices.Equal(orig.Primary, origPrimary) {
		t.Fatalf("input route Primary was mutated: %v", orig.Primary)
	}
	if !slices.Equal(clean.Primary, []string{"gemini-2.5-flash"}) {
		t.Errorf("clean.Primary = %v, want [gemini-2.5-flash]", clean.Primary)
	}
	if clean.Long != "" {
		t.Errorf("clean.Long = %q, want empty", clean.Long)
	}
	if clean.Short != "claude-haiku-5-5" {
		t.Errorf("clean.Short = %q, want claude-haiku-5-5", clean.Short)
	}
	if !slices.Equal(clean.Fallback, []string{"claude-sonnet-5-5"}) {
		t.Errorf("clean.Fallback = %v, want [claude-sonnet-5-5]", clean.Fallback)
	}

	chain, err := RouteChainForEstimate(orig, 20000)
	if err != nil {
		t.Fatalf("RouteChainForEstimate failed: %v", err)
	}
	for _, m := range chain {
		if IsForbiddenGPTModel(m) {
			t.Errorf("forbidden model leaked into chain: %q", m)
		}
	}
	if !slices.Equal(chain, []string{"gemini-2.5-flash", "claude-haiku-5-5", "claude-sonnet-5-5"}) {
		t.Errorf("chain = %v", chain)
	}

	// Route with ONLY forbidden models must fail closed.
	gptOnly := &model.Route{
		Primary:  []string{"gpt-5.4", "openai/gpt-4o"},
		Long:     "o3",
		Short:    "o4-mini",
		Fallback: []string{"codex-latest"},
	}
	if _, err := SanitizeNoGPTRoute(gptOnly); !errors.Is(err, ErrNoAllowedModel) {
		t.Errorf("GPT-only route err = %v, want ErrNoAllowedModel", err)
	}
}

func TestStoreAtomicPersistenceAndSupersedes(t *testing.T) {
	dir := t.TempDir()
	st := NewState()

	r1 := Record{
		Layer:         LayerStance,
		Domain:        DomainWork,
		Topic:         "deployment topology",
		Projects:      []string{"nova-api"},
		StanceSummary: "Run nova-api as a single regional cluster during early rollout",
		SourceRefs: []SourceRef{{
			Source:          "docs",
			Ref:             "docs/rfc-01",
			Day:             "2026-12-01",
			Quote:           "start nova-api as a single regional cluster",
			SpeakerStatus:   SpeakerVerifiedSelf,
			SpeakerVerified: true,
		}},
		UpdatedAt:  "2026-12-01T10:00:00Z",
		Confidence: ConfidenceMedium,
		Status:     StatusActive,
	}
	r1.ID = DeterministicID(r1.Layer, r1.Domain, r1.Topic, r1.StanceSummary)

	act, err := st.Upsert(r1)
	if err != nil || act != "inserted" {
		t.Fatalf("first upsert = (%q, %v), want (inserted, nil)", act, err)
	}
	// Re-upserting identical record is idempotent.
	act, err = st.Upsert(r1)
	if err != nil || act != "unchanged" {
		t.Fatalf("second upsert = (%q, %v), want (unchanged, nil)", act, err)
	}

	// Unverified recap attempting to supersede verified active r1 must NOT supersede r1.
	rUnv := Record{
		Layer:         LayerStance,
		Domain:        DomainWork,
		Topic:         "deployment topology",
		Projects:      []string{"nova-api"},
		StanceSummary: "Move nova-api to multi-region active-active immediately",
		Supersedes:    r1.ID,
		SourceRefs: []SourceRef{{
			Source:          "S11",
			Ref:             "recordings/rec-09",
			Day:             "2026-12-05",
			Quote:           "maybe go multi-region active-active now",
			SpeakerStatus:   SpeakerUnverifiedRecap,
			SpeakerVerified: false,
		}},
		UpdatedAt:  "2026-12-05T10:00:00Z",
		Confidence: ConfidenceTentative,
		Status:     StatusTentativeUnverified,
	}
	if _, err := st.Upsert(rUnv); err != nil {
		t.Fatalf("unverified upsert err: %v", err)
	}
	if st.Records[r1.ID].Status != StatusActive {
		t.Fatalf("unverified recap wrongly superseded verified active r1: status=%q", st.Records[r1.ID].Status)
	}

	// Verified self newer stance supersedes r1 cleanly.
	r2 := Record{
		Layer:         LayerStance,
		Domain:        DomainWork,
		Topic:         "deployment topology",
		Projects:      []string{"nova-api"},
		StanceSummary: "Expand nova-api to two active regions once traffic crosses the SLA threshold",
		Supersedes:    r1.ID,
		SourceRefs: []SourceRef{{
			Source:          "docs",
			Ref:             "docs/rfc-02",
			Day:             "2026-12-10",
			Quote:           "expand nova-api to two active regions after crossing the SLA threshold",
			SpeakerStatus:   SpeakerVerifiedSelf,
			SpeakerVerified: true,
		}},
		UpdatedAt:  "2026-12-10T10:00:00Z",
		Confidence: ConfidenceHigh,
		Status:     StatusActive,
	}
	r2.ID = DeterministicID(r2.Layer, r2.Domain, r2.Topic, r2.StanceSummary)
	act, err = st.Upsert(r2)
	if err != nil || act != "superseded" {
		t.Fatalf("superseding upsert = (%q, %v), want (superseded, nil)", act, err)
	}
	if st.Records[r1.ID].Status != StatusSuperseded {
		t.Fatalf("r1 status = %q, want superseded", st.Records[r1.ID].Status)
	}

	// Atomic save with 0600 permissions + reload round-trip.
	if err := SaveAtomic(dir, st); err != nil {
		t.Fatalf("SaveAtomic failed: %v", err)
	}
	fi, err := os.Stat(filepath.Join(dir, StateFile))
	if err != nil {
		t.Fatalf("stat saved file: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Errorf("file perm = %o, want 0600", perm)
	}
	loaded, err := Load(dir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(loaded.Records) != len(st.Records) {
		t.Fatalf("loaded records = %d, want %d", len(loaded.Records), len(st.Records))
	}
	active := loaded.ActiveRecords()
	for _, a := range active {
		if a.ID == r1.ID {
			t.Errorf("superseded record %s appeared in ActiveRecords", r1.ID)
		}
	}
	if audit := Audit(loaded); !audit.OK {
		t.Errorf("Audit not OK: %+v", audit.Findings)
	}
}
