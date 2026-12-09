package memsrc

import (
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
)

// follow-up check check: a very long slot value is truncated in the middle while
// the full qual and source labels survive in the rendered Text, and Check 4
// passes on the compiled surface.
func TestSelfCardLongValuePreservesSuffixAndGatePasses(t *testing.T) {
	long := strings.Repeat("Z", 400)
	in := w2TestSlotInput("career.employer",
		w2TestCurrent("career.employer", long, "synthetic long caliber qualifier", "2026-11", entry.ChannelTyped, true))
	card := BuildSelfCard([]SelfCardSlotInput{in}, "en")
	if len(card.Lines) != 1 {
		t.Fatalf("lines = %d, want 1", len(card.Lines))
	}
	l := card.Lines[0]
	if len(l.Text) > SelfCardLineMaxBytes {
		t.Fatalf("rendered line %d bytes exceeds per-line cap %d", len(l.Text), SelfCardLineMaxBytes)
	}
	if !strings.Contains(l.Text, "synthetic long caliber qualifier") {
		t.Fatalf("qualifier was truncated out of Text: %q", l.Text)
	}
	if !strings.Contains(l.Text, l.SourceLabel) {
		t.Fatalf("source label %q missing from Text %q", l.SourceLabel, l.Text)
	}
	if !strings.Contains(l.Text, "…") {
		t.Fatalf("the over-long value should be ellipsized: %q", l.Text)
	}
	surf := CompileW2Surface(W2CompileInput{
		AsOfDay:    "2026-12-05",
		Lang:       "en",
		SlotInputs: []SelfCardSlotInput{in},
		Atlas:      AtlasInput{Lang: "en"},
	})
	rep := RunExitGate(surf)
	c := gateCheck(rep, "selfcard_labels")
	if c == nil || !c.Pass {
		t.Fatalf("Check 4 should pass when the suffix is preserved: %+v", c)
	}
}

// follow-up check check: an empty Qual on a confirmed current gets the
// deterministic semantic fallback in both languages.
func TestSelfCardEmptyQualFallback(t *testing.T) {
	in := w2TestSlotInput("loc.city",
		w2TestCurrent("loc.city", "Synthville", "", "2026-11", entry.ChannelTyped, true))
	en := BuildSelfCard([]SelfCardSlotInput{in}, "en")
	if en.Lines[0].Qual != "current" {
		t.Fatalf("en fallback qual = %q, want \"current\"; text=%q", en.Lines[0].Qual, en.Lines[0].Text)
	}
	zh := BuildSelfCard([]SelfCardSlotInput{in}, "zh-Hans")
	if zh.Lines[0].Qual != "现行口径" {
		t.Fatalf("zh fallback qual = %q, want \"现行口径\"", zh.Lines[0].Qual)
	}
}

// follow-up check check backstop: structured label fields present but absent
// from the rendered Text (the old whole-line truncation defect) must fail
// Check 4 with a source_label_in_text detail.
func TestExitGateCheck4CatchesMissingLabelInText(t *testing.T) {
	surf := &W2Surface{
		AsOf: "2026-12-05",
		SelfCard: &SelfCard{Lines: []SelfCardLine{{
			Slot:        "career.level",
			Qual:        "caliber",
			SourceLabel: "typed · 2026-11",
			Text:        "Career level: synth-level-e", // parenthesized suffix was clipped away
		}}},
		Atlas: &AtlasMap{Lines: []AtlasLine{}},
	}
	rep := RunExitGate(surf)
	c := gateCheck(rep, "selfcard_labels")
	if c == nil || c.Pass || c.Actual != 1 || len(c.Failures) == 0 {
		t.Fatalf("Check 4 must catch a source label missing from Text: %+v", c)
	}
	if !strings.Contains(strings.Join(c.Failures, " "), "source_label_in_text") {
		t.Fatalf("failure detail should name source_label_in_text: %v", c.Failures)
	}
}

// follow-up check check: CompileW2Surface enforces the 8192 B outer cap by
// trimming low-priority core tails when oversized candidates are supplied
// directly; the self card and the two atlas tool guides survive.
func TestCompileSelfCardSurfaceOuterByteCap(t *testing.T) {
	cands := make([]Candidate, 15)
	for i := range cands {
		cands[i] = Candidate{
			ID:     "lr-big-" + string(rune('a'+i)),
			Text:   "[界] " + strings.Repeat("rule body text ", 40),
			Bucket: BucketGuardrail,
		}
	}
	slotIn := w2TestSlotInput("identity.name",
		w2TestCurrent("identity.name", "Theta", "cal", "2026-11", entry.ChannelTyped, true))
	surf := CompileW2Surface(W2CompileInput{
		AsOfDay:        "2026-12-05",
		Lang:           "en",
		SlotInputs:     []SelfCardSlotInput{slotIn},
		Atlas:          AtlasInput{Lang: "en"},
		CoreCandidates: cands,
	})
	if surf.ResidentBytes > GateResidentBytesLimit {
		t.Fatalf("ResidentBytes %d exceeds outer cap %d", surf.ResidentBytes, GateResidentBytesLimit)
	}
	ids := map[string]bool{}
	toolCount := 0
	for _, e := range surf.Entries {
		ids[e.ID] = true
		if w2AtlasEntrySection(e.ID) == "tools" {
			toolCount++
		}
	}
	if !ids["w2:selfcard:identity.name"] {
		t.Fatal("self-card line must survive the outer cap")
	}
	if toolCount != 2 {
		t.Fatalf("atlas tool guide lines preserved = %d, want 2", toolCount)
	}
	rep := RunExitGate(surf)
	if !rep.Pass {
		for _, c := range rep.Checks {
			if !c.Pass {
				t.Errorf("check %s failed: %s %v", c.ID, c.Message, c.Failures)
			}
		}
	}
}
