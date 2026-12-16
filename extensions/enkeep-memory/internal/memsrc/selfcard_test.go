package memsrc

import (
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// selfCardTestCurrent builds one settled CurrentValue for self-card projection tests.
func selfCardTestCurrent(slot, value, qual, day string, ch entry.Channel, confirmed bool) settle.CurrentValue {
	cv := settle.CurrentValue{
		Slot:      "self|" + slot,
		Value:     value,
		Qual:      qual,
		Channel:   ch,
		Confirmed: confirmed,
	}
	if day != "" {
		cv.Vt = &entry.ValidTime{F: day, P: entry.VTPrecMonth}
		cv.Sources = []settle.EvidenceCoord{{Source: "chat", Ref: "ref-" + slot, Day: day}}
	}
	return cv
}

func selfCardTestSlotInput(slot string, cvs ...settle.CurrentValue) SelfCardSlotInput {
	spec, ok := settle.CoreSlot(slot)
	if !ok {
		panic("unknown core slot " + slot)
	}
	return SelfCardSlotInput{Spec: spec, Decision: settle.Decision{Current: cvs}}
}

// allProjectedSelfCardInputs builds one confirmed current per projected core slot
// with short synthetic English values and complete qual/source labels.
func allProjectedSelfCardInputs() []SelfCardSlotInput {
	values := map[string]string{
		"identity.name":           "Theta Fixturely",
		"identity.aliases":        "Thetty, T. Fixturely",
		"bio.birth_year":          "1901",
		"bio.hometown":            "Synth Town A",
		"edu.highest":             "synth-degree-a",
		"career.employer":         "Synth Employer A",
		"career.level":            "synth-level-e",
		"career.role":             "synth-role-a",
		"career.team":             "Synth Team A",
		"loc.city":                "Synthville",
		"lang.primary":            "English",
		"work.primary_project":    "Synth Project A",
		"contact.primary_channel": "encrypted chat",
	}
	inputs := make([]SelfCardSlotInput, 0, len(settle.CoreSlots))
	for _, spec := range settle.CoreSlots {
		if !spec.ProjectToSelfCard {
			continue
		}
		v := values[spec.Slot]
		inputs = append(inputs, selfCardTestSlotInput(spec.Slot,
			selfCardTestCurrent(spec.Slot, v, "synthetic caliber for "+spec.Slot, "2026-11", entry.ChannelTyped, true)))
	}
	return inputs
}

func TestBuildSelfCardCapsAndLabels(t *testing.T) {
	card := BuildSelfCard(allProjectedSelfCardInputs(), "en")
	if card.LineCount > SelfCardMaxLines {
		t.Fatalf("self card lines %d exceed cap %d", card.LineCount, SelfCardMaxLines)
	}
	if card.Bytes > SelfCardMaxBytes {
		t.Fatalf("self card bytes %d exceed cap %d", card.Bytes, SelfCardMaxBytes)
	}
	if len(card.Lines) != card.LineCount {
		t.Fatalf("LineCount %d != len(Lines) %d", card.LineCount, len(card.Lines))
	}
	// The locked table has 13 projected rows but the line cap is 12: the
	// lowest-priority table-order tail (contact.primary_channel) is dropped.
	if len(card.Lines) != 12 {
		t.Fatalf("expected 12 lines under the line cap, got %d (dropped=%v)", len(card.Lines), card.DroppedSlots)
	}
	if len(card.DroppedSlots) != 1 || card.DroppedSlots[0] != "contact.primary_channel" {
		t.Fatalf("expected only contact.primary_channel dropped, got %v", card.DroppedSlots)
	}
	wantSlots := []string{
		"identity.name", "identity.aliases", "bio.birth_year", "bio.hometown", "edu.highest",
		"career.employer", "career.level", "career.role", "career.team", "loc.city",
		"lang.primary", "work.primary_project",
	}
	prevRank := SelfCardRankBase + 1
	for i, l := range card.Lines {
		if l.Slot != wantSlots[i] {
			t.Errorf("line %d slot = %q, want %q", i, l.Slot, wantSlots[i])
		}
		if strings.TrimSpace(l.Qual) == "" {
			t.Errorf("line %s missing qual", l.Slot)
		}
		if strings.TrimSpace(l.SourceLabel) == "" {
			t.Errorf("line %s missing source label", l.Slot)
		}
		if !strings.Contains(l.SourceLabel, "typed") || !strings.Contains(l.SourceLabel, "2026-11") {
			t.Errorf("line %s source label %q want channel + year-month", l.Slot, l.SourceLabel)
		}
		if l.Rank >= prevRank {
			t.Errorf("ranks not descending at %s: rank %d after %d", l.Slot, l.Rank, prevRank)
		}
		prevRank = l.Rank
		if !strings.Contains(l.Text, l.Value) {
			t.Errorf("line %s text %q does not contain value %q", l.Slot, l.Text, l.Value)
		}
	}
	// The top line carries the projected name.
	if !strings.Contains(card.Lines[0].Text, "Theta Fixturely") {
		t.Fatalf("top self-card line = %q, want the name", card.Lines[0].Text)
	}
}

func TestBuildSelfCardZhWording(t *testing.T) {
	card := BuildSelfCard(allProjectedSelfCardInputs()[:3], "zh-Hans")
	if len(card.Lines) != 3 {
		t.Fatalf("got %d lines", len(card.Lines))
	}
	if card.Lines[0].Label != "姓名" || !strings.Contains(card.Lines[0].Text, "姓名：") {
		t.Fatalf("zh name line = %+v text=%q", card.Lines[0], card.Lines[0].Text)
	}
	if !strings.Contains(card.Lines[2].Text, "出生年") {
		t.Fatalf("zh birth line = %q", card.Lines[2].Text)
	}
}

func TestBuildSelfCardExcludesDisputedAndUnconfirmed(t *testing.T) {
	// A disputed challenger lives in Decision.Disputed and must never appear;
	// a C3-only unconfirmed current is a candidate but must not project.
	in := selfCardTestSlotInput("career.level",
		selfCardTestCurrent("career.level", "synth-level-e", "confirmed caliber", "2026-11", entry.ChannelTyped, true),
	)
	in.Decision.Disputed = []settle.DisputedValue{{Slot: "self|career.level", Value: "synth-level-g-rumor", Reason: "fuse_not_met"}}
	asrOnly := selfCardTestSlotInput("loc.city",
		selfCardTestCurrent("loc.city", "Synth ASR Town", "speech candidate", "2026-11", entry.ChannelASR, false),
	)
	card := BuildSelfCard([]SelfCardSlotInput{in, asrOnly}, "en")
	if len(card.Lines) != 1 || card.Lines[0].Slot != "career.level" {
		t.Fatalf("expected only the confirmed career.level line, got %+v", card.Lines)
	}
	if strings.Contains(card.Lines[0].Text, "synth-level-g-rumor") {
		t.Fatalf("disputed value leaked into self card: %q", card.Lines[0].Text)
	}
	if strings.Contains(card.Lines[0].Text, "Synth ASR Town") {
		t.Fatalf("unconfirmed ASR candidate leaked into self card")
	}
}

func TestBuildSelfCardBirthYearAnchorNotDerived(t *testing.T) {
	in := selfCardTestSlotInput("bio.birth_year",
		selfCardTestCurrent("bio.birth_year", "1901", "stated birth year anchor", "1901", entry.ChannelConfirm, true),
	)
	card1 := BuildSelfCard([]SelfCardSlotInput{in}, "en")
	card2 := BuildSelfCard([]SelfCardSlotInput{in}, "en")
	if len(card1.Lines) != 1 {
		t.Fatalf("got %d lines", len(card1.Lines))
	}
	line := card1.Lines[0]
	if !strings.Contains(line.Text, "1901") {
		t.Fatalf("birth anchor missing from %q", line.Text)
	}
	// The card renders the anchor, never a derived age.
	if strings.Contains(line.Text, "125") || strings.Contains(line.Text, "age") || strings.Contains(line.Text, "岁") {
		t.Fatalf("self card must render the anchor not a derived age: %q", line.Text)
	}
	if card1.Lines[0].Text != card2.Lines[0].Text {
		t.Fatal("self-card projection not deterministic")
	}
}

func TestBuildSelfCardBudgetAlwaysHolds(t *testing.T) {
	inputs := allProjectedSelfCardInputs()
	// Inflate every value and qualifier with long synthetic runs.
	for i := range inputs {
		for j := range inputs[i].Decision.Current {
			inputs[i].Decision.Current[j].Value = strings.Repeat("v", 220)
			inputs[i].Decision.Current[j].Qual = strings.Repeat("q", 220)
		}
	}
	card := BuildSelfCard(inputs, "en")
	if card.LineCount > SelfCardMaxLines {
		t.Fatalf("line cap violated: %d", card.LineCount)
	}
	if card.Bytes > SelfCardMaxBytes {
		t.Fatalf("byte cap violated: %d > %d", card.Bytes, SelfCardMaxBytes)
	}
	for _, l := range card.Lines {
		// Under adversarial inflation, the full caliber and source suffix must
		// survive in Text (only the middle value is truncated). The per-line 240 B
		// target bounds the value region when the suffix is normally sized; the
		// segment caps above remain the hard outer limits.
		if !strings.Contains(l.Text, l.Qual) {
			t.Errorf("line %s lost its full qualifier in Text (%d bytes)", l.Slot, len(l.Text))
		}
		if l.SourceLabel != "" && !strings.Contains(l.Text, l.SourceLabel) {
			t.Errorf("line %s lost its source label in Text", l.Slot)
		}
	}
}

func TestCoreSlotSignatureCoversNonProjectedSlots(t *testing.T) {
	base := allProjectedSelfCardInputs()
	sig1 := CoreSlotSignature(base)
	sig2 := CoreSlotSignature(allProjectedSelfCardInputs())
	if sig1 != sig2 {
		t.Fatal("same inputs must give the same core signature")
	}
	// Change a NON-projected sensitive slot (family.partner_status): the freeze
	// break signal must still move.
	changed := allProjectedSelfCardInputs()
	changed = append(changed, selfCardTestSlotInput("family.partner_status",
		selfCardTestCurrent("family.partner_status", "partnered", "user confirmed", "2026-11", entry.ChannelConfirm, true)))
	if CoreSlotSignature(changed) == sig1 {
		t.Fatal("signature must include non-projected core slot changes")
	}
}

// The narrow freeze signature tracks only C0/C1 currents; a change between
// two ordinary C2 typed values must not move it, while a C1 correction or
// C0 confirmation must.
func TestCoreCorrectionSignatureOnlyTracksC0C1(t *testing.T) {
	mk := func(ch entry.Channel, value string) []SelfCardSlotInput {
		return []SelfCardSlotInput{selfCardTestSlotInput("loc.city",
			selfCardTestCurrent("loc.city", value, "q", "2026-11", ch, true))}
	}
	c2a := CoreCorrectionSignature(mk(entry.ChannelTyped, "Synthville"))
	c2b := CoreCorrectionSignature(mk(entry.ChannelTyped, "Synth Town B"))
	if c2a != c2b {
		t.Fatal("C2 typed value changes must not move the C0/C1 freeze signature")
	}
	if c1 := CoreCorrectionSignature(mk(entry.ChannelCorrect, "Synth Town B")); c1 == c2a {
		t.Fatal("a C1 correction must move the C0/C1 freeze signature")
	}
	if c0 := CoreCorrectionSignature(mk(entry.ChannelConfirm, "Synthville")); c0 == c2a {
		t.Fatal("a C0 confirmation must move the C0/C1 freeze signature")
	}
}

func TestBuildSelfCardExcludesHistoryEraCurrents(t *testing.T) {
	histCV := selfCardTestCurrent("bio.hometown", "Synth Archive Town", "", "2019-05", entry.ChannelTyped, true)
	histCV.Era = entry.EraHistory
	histIn := selfCardTestSlotInput("bio.hometown", histCV)

	liveCV := selfCardTestCurrent("identity.name", "Theta Fixturely", "stated", "2026-11", entry.ChannelConfirm, true)
	liveIn := selfCardTestSlotInput("identity.name", liveCV)

	// History-only empty stable slot must not enter the self card or standing surface.
	cardOnlyHist := BuildSelfCard([]SelfCardSlotInput{histIn}, "en")
	if len(cardOnlyHist.Lines) != 0 || cardOnlyHist.Bytes != 0 {
		t.Fatalf("history-era current must not reach self card: %+v", cardOnlyHist)
	}
	cardZh := BuildSelfCard([]SelfCardSlotInput{histIn}, "zh-Hans")
	if len(cardZh.Lines) != 0 {
		t.Fatalf("history-era current must not reach zh self card: %+v", cardZh)
	}

	// Normal live values remain unaffected when a history-only slot is present.
	surfLive := CompileSelfCardSurface(SurfaceCompileInput{
		AsOfDay:    "2026-12-15",
		Lang:       "en",
		SlotInputs: []SelfCardSlotInput{liveIn},
	})
	surfWithHist := CompileSelfCardSurface(SurfaceCompileInput{
		AsOfDay:    "2026-12-15",
		Lang:       "en",
		SlotInputs: []SelfCardSlotInput{liveIn, histIn},
	})
	if len(surfWithHist.SelfCard.Lines) != 1 || surfWithHist.SelfCard.Lines[0].Slot != "identity.name" {
		t.Fatalf("expected only live identity.name on self card, got %+v", surfWithHist.SelfCard.Lines)
	}
	for _, e := range surfWithHist.Entries {
		if e.ID == "w2:selfcard:bio.hometown" || strings.Contains(e.Text, "Synth Archive Town") {
			t.Fatalf("history-era value leaked into standing surface entry: %+v", e)
		}
	}
	for _, cv := range surfWithHist.CoreValues {
		if cv.Slot == "bio.hometown" {
			t.Fatalf("history-era value leaked into CoreValues: %+v", surfWithHist.CoreValues)
		}
	}
	if surfWithHist.CoreSig != surfLive.CoreSig {
		t.Fatalf("history-era fill must not change CoreSlotSignature: %q vs %q", surfWithHist.CoreSig, surfLive.CoreSig)
	}
	histConfirm := histCV
	histConfirm.Channel = entry.ChannelConfirm
	if CoreCorrectionSignature([]SelfCardSlotInput{liveIn, selfCardTestSlotInput("bio.hometown", histConfirm)}) != CoreCorrectionSignature([]SelfCardSlotInput{liveIn}) {
		t.Fatal("history-era fill must not change CoreCorrectionSignature")
	}

	// A live bio.hometown value projects normally.
	liveHometown := selfCardTestSlotInput("bio.hometown",
		selfCardTestCurrent("bio.hometown", "Synth Live Town", "stated", "2026-11", entry.ChannelTyped, true),
	)
	cardLive := BuildSelfCard([]SelfCardSlotInput{liveHometown}, "en")
	if len(cardLive.Lines) != 1 || cardLive.Lines[0].Slot != "bio.hometown" || cardLive.Lines[0].Value != "Synth Live Town" {
		t.Fatalf("live bio.hometown must project normally, got %+v", cardLive.Lines)
	}
}
