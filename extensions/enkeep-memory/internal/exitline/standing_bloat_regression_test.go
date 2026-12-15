package exitline

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func synthUnlimitedReading(id string, sits []string, excludedProject string) *settle.ClaimsReading {
	groups := make([]settle.ClaimGroupReading, 0, len(sits))
	place := settle.PlaceApplicability{Value: settle.TriUnlimited}
	if excludedProject != "" {
		place.NotApplicableAt = []settle.Place{{System: settle.SystemPersona, Project: excludedProject}}
	}
	for _, s := range sits {
		groups = append(groups, settle.ClaimGroupReading{
			Group: entry.ClaimGroup{Sit: s},
			App: settle.Applicability{
				Place: place,
				Actor: settle.ActorApplicability{Value: settle.TriUnlimited},
				Time:  settle.TimeApplicability{Value: settle.TriUnlimited},
			},
		})
	}
	return &settle.ClaimsReading{ID: id, Groups: groups}
}

func TestProhibitiveAndProtectedCarrierSituationsBoundedAndNoDoubleSuffix(t *testing.T) {
	cases := []struct {
		name       string
		lang       string
		prefix     string
		body       string
		exception  string
		excluded   string
		makeSit    func(i int) string
		wantSuffix string
		wantAbsent string
	}{
		{
			name:       "en_prohibitive_multi_leaf",
			lang:       "en",
			prefix:     "[Hard] ",
			body:       "Never vent kiln chamber valves before cooling completes",
			exception:  "unless emergency thermal relay trips",
			excluded:   "sandbox-kiln",
			makeSit:    func(i int) string { return synthEnSit(i) },
			wantSuffix: "(45 situations total)",
			wantAbsent: "batch-slot-44",
		},
		{
			name:       "zh_prohibitive_multi_leaf",
			lang:       "zh",
			prefix:     "[\u786c] ",
			body:       "\u4e25\u7981\u5728\u7a91\u7089\u51b7\u5374\u5b8c\u6210\u524d\u6253\u5f00\u6392\u6c14\u9600",
			exception:  "\u7d27\u6025\u8fc7\u6e29\u4fdd\u62a4\u89e6\u53d1\u65f6\u9664\u5916",
			excluded:   "sandbox-kiln",
			makeSit:    func(i int) string { return synthZhSit(i) },
			wantSuffix: "\u7b49 45 \u79cd\u60c5\u5f62",
			wantAbsent: "slot-44",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sits := make([]string, 0, 45)
			for i := 0; i < 45; i++ {
				sits = append(sits, tc.makeSit(i))
			}
			r := synthUnlimitedReading("synth-kiln-"+tc.lang, sits, tc.excluded)
			res := FormatLine(Item{
				ID:                   "synth-kiln-" + tc.lang,
				Lane:                 "contract",
				Identity:             Identity{Tier: IdentityHard, Status: StatusActive},
				Prefix:               tc.prefix,
				Body:                 tc.body,
				Situation:            "",
				Exception:            tc.exception,
				IsSynthesizedCarrier: true,
				ProtectedCore:        true,
				IsConfirmedHard:      true,
				Reading:              r,
			}, Options{Now: "2026-12-14", Lang: tc.lang, MaxBytes: 4096})

			if res.Dropped {
				t.Fatalf("carrier dropped unexpectedly: %+v", res)
			}
			if !res.MissingCarrierSituation {
				t.Fatalf("expected MissingCarrierSituation=true")
			}
			if !utf8.ValidString(res.Text) || len(res.Text) >= 900 {
				t.Fatalf("expected bounded valid UTF-8 line (< 900 B), got len=%d valid=%v text=%q", len(res.Text), utf8.ValidString(res.Text), res.Text)
			}
			for _, want := range []string{tc.body, tc.exception, tc.excluded, tc.wantSuffix} {
				if !strings.Contains(res.Text, want) {
					t.Fatalf("missing %q in bounded line: %q", want, res.Text)
				}
			}
			if strings.Contains(res.Text, tc.wantAbsent) {
				t.Fatalf("trailing enumerated situation %q leaked into bounded line: %q", tc.wantAbsent, res.Text)
			}
		})
	}

	// Merging two identical-body prohibitive carriers must re-aggregate counts
	// without stacking duplicate summary suffixes.
	sitsA := make([]string, 0, 20)
	sitsB := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		sitsA = append(sitsA, fmt.Sprintf("ceramic tray glaze pass alpha-%02d", i))
		sitsB = append(sitsB, fmt.Sprintf("ceramic tray glaze pass beta-%02d", i))
	}
	rA := synthUnlimitedReading("synth-merge-a", sitsA, "")
	rB := synthUnlimitedReading("synth-merge-b", sitsB, "")
	merged, _ := FormatLines([]Item{
		{
			ID:                   "synth-merge-a",
			Lane:                 "contract",
			Identity:             Identity{Tier: IdentityHard, Status: StatusActive},
			Prefix:               "[Hard] ",
			Body:                 "Never stack damp stoneware mugs onto hot kiln shelves",
			IsSynthesizedCarrier: true,
			ProtectedCore:        true,
			IsConfirmedHard:      true,
			Reading:              rA,
		},
		{
			ID:                   "synth-merge-b",
			Lane:                 "contract",
			Identity:             Identity{Tier: IdentityHard, Status: StatusActive},
			Prefix:               "[Hard] ",
			Body:                 "Never stack damp stoneware mugs onto hot kiln shelves",
			IsSynthesizedCarrier: true,
			ProtectedCore:        true,
			IsConfirmedHard:      true,
			Reading:              rB,
		},
	}, Options{Now: "2026-12-14", Lang: "en", MaxBytes: 4096})
	var emitted LineResult
	emittedCount := 0
	for _, r := range merged {
		if !r.Dropped {
			emitted = r
			emittedCount++
		}
	}
	if emittedCount != 1 {
		t.Fatalf("expected exactly 1 emitted merged line, got %d: %+v", emittedCount, merged)
	}
	if got := strings.Count(emitted.Text, "situations total"); got != 1 {
		t.Fatalf("expected exactly one summary suffix after merge, got %d in %q", got, emitted.Text)
	}
	if !strings.Contains(emitted.Text, "(40 situations total)") {
		t.Fatalf("expected combined total 40 in merged line, got %q", emitted.Text)
	}
	if len(emitted.Text) >= 800 {
		t.Fatalf("merged line exceeded expected bound: len=%d text=%q", len(emitted.Text), emitted.Text)
	}
}

func synthEnSit(i int) string {
	if i < 12 {
		return fmt.Sprintf("only while firing stoneware batch-slot-%02d at peak heat", i)
	}
	return fmt.Sprintf("routine stoneware inspection batch-slot-%02d on upper rack", i)
}

func synthZhSit(i int) string {
	if i < 12 {
		return fmt.Sprintf("\u4ec5\u5728\u70e7\u5236\u6279\u6b21 slot-%02d \u9ad8\u6e29\u9636\u6bb5", i)
	}
	return fmt.Sprintf("\u65e5\u5e38\u5de1\u68c0\u6279\u6b21 slot-%02d \u4e0a\u5c42\u67b6\u4f4d", i)
}

func TestConfirmedHardCompactionShrinksSituationsBeforeBody(t *testing.T) {
	// 1. Direct compactConfirmedHardProtected call with long semicolon-separated
	// situations (zh full-width separator) shrinks situations with a counted
	// summary while keeping the full body (> 40 runes) and exception intact.
	zhBody := strings.Repeat("\u7a91", 60) + "-\u4e25\u7981\u8df3\u8fc7\u51b7\u5374\u68c0\u67e5"
	zhExc := "\u7d27\u6025\u65ad\u7535\u5904\u7f6e\u7a97\u53e3\u9664\u5916"
	var zhSits []string
	for i := 0; i < 40; i++ {
		zhSits = append(zhSits, fmt.Sprintf("\u6837\u54c1\u5de1\u68c0-%02d", i))
	}
	gotZh, omittedZh := compactConfirmedHardProtected(
		"[\u786c] ",
		zhBody,
		"[\u5df2\u622a\u65ad]",
		420,
		[]conditionVariant{{situation: strings.Join(zhSits[:20], "\uff1b")}},
		[]string{strings.Join(zhSits[20:], "\uff1b")},
		nil,
		[]carrierException{{text: zhExc}},
		nil,
		false,
		false,
		"zh",
	)
	if omittedZh != 0 {
		t.Fatalf("expected omitted=0 when shrinking situations fits, got %d (%q)", omittedZh, gotZh)
	}
	if len(gotZh) > 420 || !utf8.ValidString(gotZh) {
		t.Fatalf("zh compacted line violated cap: len=%d valid=%v text=%q", len(gotZh), utf8.ValidString(gotZh), gotZh)
	}
	for _, want := range []string{zhBody, zhExc, "40 \u79cd\u60c5\u5f62"} {
		if !strings.Contains(gotZh, want) {
			t.Fatalf("zh compacted line missing %q: %q", want, gotZh)
		}
	}
	if strings.Contains(gotZh, "[\u5df2\u622a\u65ad]") {
		t.Fatalf("zh compacted line must not truncate full body: %q", gotZh)
	}

	// 2. End-to-end FormatLine (en) over tight MaxBytes preserves full body and
	// exception without tripping HardLineProtectedTrimmed.
	enBody := strings.Repeat("verify-glaze-seal ", 10) + "before opening the kiln door"
	enExc := "unless safety supervisor signs override"
	enRes := FormatLine(Item{
		ID:                   "synth-hard-sit-en",
		Lane:                 "contract",
		Identity:             Identity{Tier: IdentityHard, Status: StatusActive},
		Prefix:               "[Hard] ",
		Body:                 enBody,
		Exception:            enExc,
		IsSynthesizedCarrier: true,
		ProtectedCore:        true,
		IsConfirmedHard:      true,
		Reading:              synthUnlimitedReading("synth-hard-sit-en", []string{"pass-a", "pass-b", "pass-c", "pass-d", "pass-e", "pass-f", "pass-g", "pass-h", "pass-i", "pass-j"}, "demo-shed"),
	}, Options{Now: "2026-12-14", Lang: "en", MaxBytes: 325})
	if enRes.Dropped || !enRes.HardLineCompacted || enRes.HardLineProtectedTrimmed || enRes.OmittedProtectedCount != 0 {
		t.Fatalf("unexpected flags on en confirmed-hard compaction: %+v", enRes)
	}
	if len(enRes.Text) > 325 || !utf8.ValidString(enRes.Text) {
		t.Fatalf("en compacted line violated cap: len=%d valid=%v text=%q", len(enRes.Text), utf8.ValidString(enRes.Text), enRes.Text)
	}
	for _, want := range []string{enBody, enExc, "demo-shed", "10 situations total"} {
		if !strings.Contains(enRes.Text, want) {
			t.Fatalf("en compacted line missing %q: %q", want, enRes.Text)
		}
	}
	if strings.Contains(enRes.Text, "[\u5df2\u622a\u65ad]") {
		t.Fatalf("en compacted line truncated body unexpectedly: %q", enRes.Text)
	}
}

func TestMaxBytesUTF8ByteCapAcrossLineClassesAndUnalignedCaps(t *testing.T) {
	cjk1500 := strings.Repeat("\u786e", 1500) // 4,500 UTF-8 bytes (> 4,096) yet 1,500 runes (< 4,096).

	regular := FormatLine(Item{
		ID:            "synth-reg-cjk",
		Lane:          "principle",
		Body:          cjk1500,
		ProtectedCore: false,
	}, Options{MaxBytes: 4096})
	if !regular.Dropped || regular.DropReason != DropOverBudget {
		t.Fatalf("regular 4,500-byte CJK line must drop over_budget: %+v", regular)
	}

	nonConfProt := FormatLine(Item{
		ID:                   "synth-prot-cjk",
		Lane:                 "guardrail",
		Identity:             Identity{Tier: IdentityGuardrail, Status: StatusActive},
		Body:                 "\u77ed\u6b63\u6587",
		Exception:            cjk1500,
		IsSynthesizedCarrier: true,
		ProtectedCore:        true,
		IsConfirmedHard:      false,
	}, Options{MaxBytes: 4096})
	if !nonConfProt.Dropped || nonConfProt.DropReason != DropOverBudget {
		t.Fatalf("non-confirmed protected 4,500-byte CJK exception must drop over_budget: %+v", nonConfProt)
	}

	for _, capBytes := range []int{4096, 100, 11, 2} {
		hard := FormatLine(Item{
			ID:                   fmt.Sprintf("synth-hard-cap-%d", capBytes),
			Lane:                 "contract",
			Identity:             Identity{Tier: IdentityHard, Status: StatusActive},
			Prefix:               "[\u786c] ",
			Body:                 cjk1500,
			IsSynthesizedCarrier: true,
			ProtectedCore:        true,
			IsConfirmedHard:      true,
		}, Options{MaxBytes: capBytes})
		if hard.Dropped {
			t.Fatalf("confirmed-hard line must not drop at cap=%d: %+v", capBytes, hard)
		}
		if len(hard.Text) > capBytes || !utf8.ValidString(hard.Text) {
			t.Fatalf("confirmed-hard cap=%d violated: len=%d valid=%v text=%q", capBytes, len(hard.Text), utf8.ValidString(hard.Text), hard.Text)
		}
		if capBytes == 2 && strings.Contains(hard.Text, "\u53e6\u6709") {
			t.Fatalf("tiny cap=%d without clauses emitted bogus omission text: %q", capBytes, hard.Text)
		}
	}
}
