package curate

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

// Text-only weak hints must not turn narratives about other people, generic
// frameworks or supplementary details into mutually-exclusive self facts.
func TestWeakSlotHintRejectsForeignSubjectsAndNarrativeMentions(t *testing.T) {
	cases := []*entry.Entry{
		{
			ID: "synthetic-other-subject", Facet: entry.World, Subject: "person:synthetic-other",
			Text: "synthetic narrative about another person and their employer",
		},
		{
			ID: "synthetic-person-card", Facet: entry.Persona, Person: "person:synthetic-other",
			Text: "synthetic person card: their job level is synthetic-level-x",
		},
		{
			ID: "synthetic-level-framework", Facet: entry.World,
			Text: "合成行业报告讨论职级体系、岗位待遇与公司雇主品牌",
		},
		{
			ID: "synthetic-team-gossip", Facet: entry.Persona,
			Text: "合成团队讨论岗位调整与级别变化，没有给出当前归属",
		},
		{
			ID: "synthetic-city-narrative", Facet: entry.World,
			Text: "合成城市观察：住在合成海滨区域的人群与通勤路线",
		},
		{
			ID: "synthetic-colleague-role", Facet: entry.Persona,
			Text: "我的同事目前的职位是合成职位",
		},
		{
			ID: "synthetic-english-generic-employer", Facet: entry.World,
			Text: "The employer is discussed in the synthetic industry report",
		},
	}
	for _, e := range cases {
		if res, ok := ResolveEntrySlot(e); ok {
			t.Errorf("%s must not weakly bind a self core slot, got %+v", e.ID, res)
		}
	}

	// An explicit structured predicate remains authoritative even when the
	// subject is another entity: it is namespaced, never folded into self.
	explicit := &entry.Entry{
		ID: "synthetic-explicit-other", Facet: entry.World,
		Subject: "person:synthetic-other", Predicate: "career.level", Target: "synthetic-level-x",
	}
	res, ok := ResolveEntrySlot(explicit)
	if !ok || res.Slot != "person:synthetic-other|career.level" || res.Core {
		t.Fatalf("explicit other-subject predicate must stay isolated: ok=%v res=%+v", ok, res)
	}
}

func TestWeakSlotHintExtractsProfileValues(t *testing.T) {
	cases := []struct {
		text  string
		slot  string
		value string
	}{
		{"我的当前职级是 synth-level-a", "self|career.level", "synth-level-a"},
		{"当前所在团队是 合成团队甲", "self|career.team", "合成团队甲"},
		{"现居合成海滨城", "self|loc.city", "合成海滨城"},
		{"我的别名是 合成小码", "self|identity.aliases", "合成小码"},
		{"本人目前居住城市：合成城", "self|loc.city", "合成城"},
		{"My current job title is Synth Engineer", "self|career.role", "Synth Engineer"},
		{"我已婚", "self|family.partner_status", "已婚"},
	}
	for _, tc := range cases {
		e := &entry.Entry{ID: "synthetic-profile", Facet: entry.Persona, Text: tc.text}
		res, ok := ResolveEntrySlot(e)
		if !ok || res.Slot != tc.slot || !res.Core {
			t.Errorf("profile text %q should resolve %s: ok=%v res=%+v", tc.text, tc.slot, ok, res)
			continue
		}
		if res.Value != tc.value {
			t.Errorf("profile text %q value = %q, want %q", tc.text, res.Value, tc.value)
		}
	}

	// An explicit self Subject is already authoritative ownership; an unusual
	// prefix must not hide a well-formed profile value boundary.
	explicitSelf := &entry.Entry{
		ID: "synthetic-explicit-self", Facet: entry.World, Subject: "self",
		Text: "İ合成叙述前缀：职级是 synth-level-self",
	}
	resSelf, ok := ResolveEntrySlot(explicitSelf)
	if !ok || resSelf.Slot != "self|career.level" || resSelf.Value != "synth-level-self" {
		t.Fatalf("explicit self subject with a value boundary should resolve: ok=%v res=%+v", ok, resSelf)
	}

	// An explicit Target always wins over text extraction.
	withTarget := &entry.Entry{
		ID: "synthetic-target", Facet: entry.Persona, Target: "synth-target-value",
		Text: "我的职级是 synth-text-value",
	}
	res, ok := ResolveEntrySlot(withTarget)
	if !ok || res.Value != "synth-target-value" {
		t.Fatalf("explicit Target must win: ok=%v res=%+v", ok, res)
	}
}

// Real same-subject changes expressed as profile prose must still flip the
// single-value slot and close the old interval; the narrowing only removes
// unattributable mentions, not genuine contradictions.
func TestWeakSlotHintTrueChangeStillFlips(t *testing.T) {
	oldEntry := &entry.Entry{
		ID: "synthetic-old-level", Facet: entry.Persona, Kind: entry.KindState,
		Text: "我的当前职级是 synth-level-old", Status: entry.Stable,
		Vt: &entry.ValidTime{F: "2026-11-01", P: entry.VTPrecDay, B: entry.VTBasisStated},
		Evidence: []entry.Evidence{wp14Evidence(entry.SrcAsk, "ask/synthetic-old", "2026-11-01", 0,
			entry.WhoSelf, "user", nil)},
	}
	newEntry := &entry.Entry{
		ID: "synthetic-new-level", Facet: entry.Persona, Kind: entry.KindState,
		Text: "我的当前职级是 synth-level-new", Status: entry.Candidate,
		Vt: &entry.ValidTime{F: "2026-12-05", P: entry.VTPrecDay, B: entry.VTBasisStated},
		Evidence: []entry.Evidence{wp14Evidence(entry.SrcChat, "chats/synthetic-new", "2026-12-05", 1,
			entry.WhoSelf, "user", func(ev *entry.Evidence) { ev.Chg = true })},
	}
	oldRes, ok := ResolveEntrySlot(oldEntry)
	if !ok {
		t.Fatal("old profile value did not resolve")
	}
	newRes, ok := ResolveEntrySlot(newEntry)
	if !ok || newRes.Slot != oldRes.Slot {
		t.Fatalf("new profile value did not resolve to the same slot: old=%+v new=%+v ok=%v", oldRes, newRes, ok)
	}
	if oldRes.Value != "synth-level-old" || newRes.Value != "synth-level-new" {
		t.Fatalf("unexpected extracted values: old=%q new=%q", oldRes.Value, newRes.Value)
	}

	d := settle.Settle(settle.Input{
		Slot: newRes.Slot, Spec: newRes.Spec, AsOf: "2026-12-06",
		Records: []settle.Record{
			EntryToSettleRecord(oldEntry, oldRes),
			EntryToSettleRecord(newEntry, newRes),
		},
	})
	if len(d.Current) != 1 || d.Current[0].Value != "synth-level-new" {
		t.Fatalf("true change must produce one new current value: %+v", d.Current)
	}
	if len(d.Closed) != 1 || d.Closed[0].ID != oldEntry.ID {
		t.Fatalf("old value interval must close once: %+v", d.Closed)
	}
	if len(d.Disputed) != 0 {
		t.Fatalf("a valid later change must not be reported as an unresolved dispute: %+v", d.Disputed)
	}
}

// Different wording of the same extracted value must join one value group
// instead of colliding as separate whole-sentence values.
func TestWeakSlotHintSameValueWordingsGroup(t *testing.T) {
	entries := []*entry.Entry{
		{
			ID: "synthetic-same-a", Facet: entry.Persona, Kind: entry.KindState,
			Text: "我的当前职级是 synth-level-same",
			Evidence: []entry.Evidence{wp14Evidence(entry.SrcChat, "chats/same-a", "2026-12-01", 1,
				entry.WhoSelf, "user", nil)},
		},
		{
			ID: "synthetic-same-b", Facet: entry.Persona, Kind: entry.KindState,
			Text: "用户目前的职级为 synth-level-same",
			Evidence: []entry.Evidence{wp14Evidence(entry.SrcChat, "chats/same-b", "2026-12-02", 1,
				entry.WhoSelf, "user", nil)},
		},
	}
	var records []settle.Record
	var res SlotResolution
	for _, e := range entries {
		var ok bool
		res, ok = ResolveEntrySlot(e)
		if !ok {
			t.Fatalf("%s did not resolve", e.ID)
		}
		records = append(records, EntryToSettleRecord(e, res))
	}
	d := settle.Settle(settle.Input{Slot: res.Slot, Spec: res.Spec, AsOf: "2026-12-06", Records: records})
	if len(d.Current) != 1 || d.Current[0].Value != "synth-level-same" {
		t.Fatalf("same extracted value must form one current group: %+v", d.Current)
	}
	if len(d.Disputed) != 0 {
		t.Fatalf("same value wordings must not dispute each other: %+v", d.Disputed)
	}
}

func TestWeakSlotHintEmptyAndDeterministic(t *testing.T) {
	if _, ok := ResolveEntrySlot(nil); ok {
		t.Fatal("nil entry must not resolve")
	}
	for _, e := range []*entry.Entry{
		{},
		{Facet: entry.Persona},
		{Facet: entry.Persona, Text: "   "},
		{Facet: entry.Persona, Inferred: true, Text: "我的职级是 synth-level-x"},
	} {
		if _, ok := ResolveEntrySlot(e); ok {
			t.Fatalf("empty/inferred entry must not resolve: %+v", e)
		}
	}
	e := &entry.Entry{ID: "synthetic-deterministic", Facet: entry.Persona, Text: "我的别名是 synth-alias"}
	first, ok := ResolveEntrySlot(e)
	if !ok {
		t.Fatal("deterministic fixture did not resolve")
	}
	for i := 0; i < 20; i++ {
		got, ok := ResolveEntrySlot(e)
		if !ok || got != first {
			t.Fatalf("resolution changed on iteration %d: first=%+v got=%+v ok=%v", i, first, got, ok)
		}
	}
}
