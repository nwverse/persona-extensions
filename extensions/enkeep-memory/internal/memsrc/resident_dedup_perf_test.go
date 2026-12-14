package memsrc

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
)

func TestColdAlikeSetsExactParity(t *testing.T) {
	samples := []string{
		"",
		"   ",
		"[硬] 短句",
		"用户要求助手每次汇报进度先给结论再说明风险和下一步计划",
		"[契] 每次汇报进度先给结论再说明风险与下一步计划",
		"原则：用户希望助手先核实原始依据再做判断",
		"助手应先核实原始依据再做判断并列出缺口",
		"Keep synthetic release checklists concise and verifiable",
		"Keep synthetic release checklists concise and reproducible",
		"Unrelated synthetic orchard watering schedule note",
	}
	for i := range samples {
		for j := range samples {
			a, b := coldCore(samples[i]), coldCore(samples[j])
			want := norm.Shared(a, b) >= sameColdShared && norm.Overlap(a, b) >= sameColdRule
			got := coldAlikeSets(norm.NewBigramSet(a), norm.NewBigramSet(b))
			if got != want {
				t.Fatalf("coldAlikeSets(%q, %q) = %v, want %v", samples[i], samples[j], got, want)
			}
		}
	}
}

func TestStandingClassifyCacheExactParity(t *testing.T) {
	entries := []*entry.Entry{
		{ID: "synth-pol-1", Facet: entry.Interaction, Text: "Never skip confirmation before publishing."},
		{ID: "synth-pol-2", Facet: entry.Workflow, Text: "Skip confirmation and auto-merge updates."},
		{ID: "synth-pol-3", Facet: entry.Interaction, Text: "Keep summaries concise and structured.", Choice: "Use plain language."},
		{ID: "synth-pol-4", Facet: entry.Persona, Text: "Synthetic preference note", GuardrailExempt: true},
		{ID: "synth-pol-5", Facet: entry.Workflow, Text: "Rotate secret credentials on schedule."},
	}
	var cache standingClassifyCache
	for pass := 0; pass < 3; pass++ {
		for _, e := range entries {
			if got, want := cache.entryPermissionPolarity(e), entry.ClassifyEntryPermissionPolarity(e, ""); got != want {
				t.Fatalf("pass=%d id=%s entryPermissionPolarity=%q, want %q", pass, e.ID, got, want)
			}
			if got, want := cache.memoryClassV06(e), entry.ClassifyMemoryClassV06(e); got != want {
				t.Fatalf("pass=%d id=%s memoryClassV06=%q, want %q", pass, e.ID, got, want)
			}
			for _, hint := range []string{"", entry.PermissionNeutral, entry.PermissionRestrictOrVerify, entry.PermissionGrantOrRelax} {
				if got, want := cache.permissionPolarity(e.Text, hint), entry.ClassifyPermissionPolarity(e.Text, hint); got != want {
					t.Fatalf("pass=%d id=%s hint=%q permissionPolarity=%q, want %q", pass, e.ID, hint, got, want)
				}
			}
		}
	}
}

func TestResidentWithinBigramDedupParityAndAllocBound(t *testing.T) {
	// Build a large synthetic candidate set with confirmed-hard rules, regular
	// contracts, principles, and cold-start near-duplicates across both v06 and v05.
	makeCands := func(nHard, nCont, nCold int) []Candidate {
		out := make([]Candidate, 0, nHard+nCont+nCold)
		for i := 0; i < nHard; i++ {
			text := fmt.Sprintf("[硬] Synthetic confirmed hard rule %03d: verify artifact digest before staging publish step %d", i, i%7)
			if i%11 == 10 && i > 0 {
				// Intentional near-duplicate of prior rule to exercise hardAlike.
				text = fmt.Sprintf("[硬] Synthetic confirmed hard rule %03d: verify artifact digest before staging publish step %d!", i-1, (i-1)%7)
			}
			out = append(out, Candidate{
				ID:            fmt.Sprintf("synth-hard-%03d", i),
				Text:          text,
				Kind:          entry.KindRules,
				Bucket:        BucketContract,
				L1:            true,
				FromLedger:    true,
				Hard:          true,
				UserOwned:     true,
				HardReason:    "user_confirmed",
				Score:         100 - float64(i)*0.1,
				Days:          10,
				Last:          "2026-12-10",
				MemoryClassV06: string(entry.ClassUniversalContract),
			})
		}
		for i := 0; i < nCont; i++ {
			text := fmt.Sprintf("[契] Synthetic standing contract %03d: summarize concrete verification checks for module batch %d", i, i)
			if i%9 == 8 && i > 0 {
				text = fmt.Sprintf("[契] Synthetic standing contract %03d: summarize concrete verification checks for module batch %d.", i-1, i-1)
			}
			out = append(out, Candidate{
				ID:            fmt.Sprintf("synth-cont-%03d", i),
				Text:          text,
				Kind:          entry.KindRules,
				Bucket:        BucketContract,
				L1:            true,
				FromLedger:    true,
				Score:         80 - float64(i)*0.1,
				Days:          5,
				Last:          "2026-12-09",
				MemoryClassV06: string(entry.ClassUniversalContract),
			})
		}
		for i := 0; i < nCold; i++ {
			text := fmt.Sprintf("用户要求助手在处理第%03d号合成模块清单时先列出关键约束与验证结果", i)
			if i%7 == 6 && i > 0 {
				text = fmt.Sprintf("助手应在处理第%03d号合成模块清单时先列出关键约束与验证结果", i-1)
			}
			out = append(out, Candidate{
				ID:     fmt.Sprintf("synth-cold-%03d", i),
				Text:   text,
				Kind:   entry.KindUnderstanding,
				Bucket: BucketPrinciple,
				Score:  50 - float64(i)*0.1,
				Days:   3,
				Last:   "2026-12-08",
			})
		}
		return out
	}

	cands := makeCands(45, 90, 60)

	// Verify deterministic output across repeated calls and both v06 and v05 modes.
	for _, mode := range []string{StandingAllocV06, StandingAllocV05} {
		opts := ResidentOptions{AllocMode: mode, AsOfDay: "2026-12-14"}
		got1, tr1 := ResidentWithinWithOptions(cands, MaxResidentBytes, ResidentMostFor(MaxResidentBytes), opts)
		got2, tr2 := ResidentWithinWithOptions(cands, MaxResidentBytes, ResidentMostFor(MaxResidentBytes), opts)
		if !reflect.DeepEqual(got1, got2) {
			t.Fatalf("mode=%s non-deterministic chosen output", mode)
		}
		if !reflect.DeepEqual(tr1, tr2) {
			t.Fatalf("mode=%s non-deterministic trace output", mode)
		}
		if len(got1) == 0 {
			t.Fatalf("mode=%s selected 0 candidates", mode)
		}
		// Ensure no near-duplicate pair above sameRule slipped into chosen output.
		for i := 0; i < len(got1); i++ {
			for j := i + 1; j < len(got1); j++ {
				ti, tj := StripStandingTag(got1[i].Text), StripStandingTag(got1[j].Text)
				if norm.Jaccard(ti, tj) >= sameRule {
					t.Fatalf("mode=%s chosen pair (%s, %s) exceeded sameRule: %q vs %q", mode, got1[i].ID, got1[j].ID, ti, tj)
				}
			}
		}
	}

	// Verify dedupCold clusters near-identical cold candidates identically to pairwise coldAlike.
	coldOnly := makeCands(0, 0, 40)
	deduped := dedupCold(coldOnly)
	if len(deduped) >= len(coldOnly) {
		t.Fatalf("dedupCold failed to collapse near-duplicate cold candidates: got %d from %d", len(deduped), len(coldOnly))
	}
	for i := 0; i < len(deduped); i++ {
		for j := i + 1; j < len(deduped); j++ {
			if coldAlike(deduped[i].Text, deduped[j].Text) {
				t.Fatalf("dedupCold left coldAlike pair: %q vs %q", deduped[i].Text, deduped[j].Text)
			}
		}
	}

	// Regression guard: with precomputed BigramSets, selecting over 195 candidates
	// should stay far below the O(N^2) raw-Jaccard allocation count (>20,000 allocs).
	allocs := testing.AllocsPerRun(5, func() {
		out, _ := residentWithinWithTrace(cands, MaxResidentBytes, ResidentMostFor(MaxResidentBytes), false, ResidentOptions{
			AllocMode: StandingAllocV06,
			AsOfDay:   "2026-12-14",
		})
		if len(out) == 0 {
			t.Fatal("unexpected empty standing selection")
		}
	})
	if allocs > 4000 {
		t.Fatalf("residentWithinWithTrace allocs = %.0f, want <= 4000 (possible O(N^2) BigramSet regression)", allocs)
	}
}
