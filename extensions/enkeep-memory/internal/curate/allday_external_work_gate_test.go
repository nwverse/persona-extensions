package curate

import (
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/verify"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/voice"
)

const allDayGateClaim = "Nebula Queue moved metadata compaction into the maintenance window."

func newAllDayGateUnit(ref, entity, kind string) *Unit {
	return &Unit{
		Ref:    ref,
		Entity: entity,
		Day:    "2026-12-13",
		Meta:   kbsrc.Meta{ID: "synth-allday-gate", Kind: kind},
		Lines:  []norm.Line{{N: 1, Body: allDayGateClaim}},
		Who:    map[int]string{1: ""},
		WhoAuthority: map[int]entry.SpeakerAuthority{
			1: entry.AuthReportedByOther,
		},
		WhoReportedBy: map[int]string{1: ref},
	}
}

func newAllDayGateItem() schema.Item {
	return schema.Item{
		About:        "Nebula Queue",
		Kind:         "status",
		Claim:        allDayGateClaim,
		Moment:       "kb_lookup",
		Impact:       "answer questions about the Nebula Queue rollout state",
		ImpactObject: "Nebula Queue",
		Domain:       entry.Work,
		Confidence:   "high",
		Evidence:     []schema.Evidence{{N: 1, Quote: allDayGateClaim}},
	}
}

func ingestAllDayGateCase(t *testing.T, u *Unit, it schema.Item) (*Curator, *store.Run) {
	t.Helper()
	c, _ := newCurator(t, nil, "shadow")
	c.Cfg.Language = "en"
	d := triage.Decision{Chat: u.Ref, Shown: map[int]bool{1: true}, Tier: triage.TierOwn}
	run := d8ingest(t, c, u, d, schema.DailyOutput{Facts: []schema.Item{it}}, nil)
	return c, run
}

func allDayStoredItem(c *Curator, claim string) *store.Item {
	for _, it := range c.St.S.Items {
		if it.Claim == claim {
			return it
		}
	}
	return nil
}

func TestAllDayExternalWorkFactControlledRelease(t *testing.T) {
	tests := []struct {
		name       string
		about      string
		mutateUnit func(*Unit)
	}{
		{name: "unknown project uses item gate", about: "Nebula Queue"},
		{name: "known world entity uses world gate", about: "projects/px"},
		{
			name:  "wearable source is also all day",
			about: "Nebula Queue",
			mutateUnit: func(u *Unit) {
				u.Meta.Kind = "memo"
				u.Meta.Source = "wearable"
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			u := newAllDayGateUnit("recordings/synth-allday-gate-01", "recordings", "day")
			if tc.mutateUnit != nil {
				tc.mutateUnit(u)
			}
			it := newAllDayGateItem()
			it.About = tc.about

			c, run := ingestAllDayGateCase(t, u, it)
			if code := rejected(c, it.Claim); code != "" {
				t.Fatalf("external work fact rejected with %s (rejections=%+v)", code, c.St.S.Rejections)
			}
			si := allDayStoredItem(c, it.Claim)
			if si == nil {
				t.Fatal("kept store item not found")
			}
			if si.Status != "candidate" {
				t.Errorf("store item status = %q, want candidate", si.Status)
			}
			e := entryWith(c, it.Claim)
			if e == nil {
				t.Fatal("world entry not persisted")
			}
			if e.Status != entry.Candidate {
				t.Errorf("entry status = %q, want %q", e.Status, entry.Candidate)
			}
			if e.Facet != entry.World || e.Domain != entry.Work {
				t.Errorf("entry facet/domain = %q/%q, want %q/%q", e.Facet, e.Domain, entry.World, entry.Work)
			}
			if e.LedgerRef != "" {
				t.Errorf("all-day external work fact acquired ledger ref %q", e.LedgerRef)
			}
			for _, ev := range e.Evidence {
				if ev.Ref != u.Ref {
					continue
				}
				if ev.Who == entry.WhoSelf {
					t.Error("unattributed all-day evidence must never become self-attributed")
				}
				if ev.Authority != entry.AuthReportedByOther || !ev.Reported {
					t.Errorf("evidence authority/reported = %q/%v, want %q/true", ev.Authority, ev.Reported, entry.AuthReportedByOther)
				}
				if ch := entry.ChannelOf(ev, entry.UnitMeta{Kind: "recordings"}); ch.Weight() > entry.ChannelASR.Weight() {
					t.Errorf("evidence channel = %q, above the C3 ASR ceiling", ch)
				}
			}
			if run.Counts["ledger_recorded"] != 0 {
				t.Errorf("ledger_recorded = %d, want 0", run.Counts["ledger_recorded"])
			}
			if len(c.St.S.Rules) != 0 {
				t.Errorf("all-day external work fact created %d rules, want 0", len(c.St.S.Rules))
			}
			for _, other := range c.St.S.Entries {
				if other.Facet != entry.World {
					t.Errorf("unexpected non-world observation facet %q from all-day fact", other.Facet)
				}
			}
		})
	}
}

func TestAllDayControlledReleaseKeepsNegativeGates(t *testing.T) {
	tests := []struct {
		name       string
		ref        string
		entity     string
		kind       string
		mutateUnit func(*Unit)
		mutateItem func(*schema.Item)
		want       string
	}{
		{
			name: "owner about without self speaker still blocked by gate two",
			mutateItem: func(it *schema.Item) {
				it.About = "Psi Synthex"
			},
			want: RejRecordingSelfFactNoSelfSpeaker,
		},
		{
			name: "sensitive fact keeps the old owner gate",
			mutateItem: func(it *schema.Item) {
				it.Sensitive = "health"
			},
			want: verify.NotAboutOwner,
		},
		{
			name: "life domain keeps the old owner gate",
			mutateItem: func(it *schema.Item) {
				it.Domain = entry.Life
			},
			want: verify.NotAboutOwner,
		},
		{
			name: "decision is not an objective world kind",
			mutateItem: func(it *schema.Item) {
				it.Kind = "decision"
			},
			want: verify.NotAboutOwner,
		},
		{
			name:   "ordinary group chat unchanged",
			ref:    "chats/synth-group-gate-01",
			entity: "chats",
			kind:   "group",
			want:   verify.NotAboutOwner,
		},
		{
			name:   "meeting entity with day kind is not all day",
			ref:    "meetings/synth-day-meeting-01",
			entity: "meetings",
			kind:   "day",
			want:   verify.NotAboutOwner,
		},
		{
			name: "assistant line is never released",
			mutateUnit: func(u *Unit) {
				u.Lines[0].Speaker = voice.AI
			},
			want: verify.AssistantSource,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ref, entity, kind := tc.ref, tc.entity, tc.kind
			if ref == "" {
				ref = "recordings/synth-allday-negative-01"
			}
			if entity == "" {
				entity = "recordings"
			}
			if kind == "" {
				kind = "day"
			}
			u := newAllDayGateUnit(ref, entity, kind)
			if tc.mutateUnit != nil {
				tc.mutateUnit(u)
			}
			it := newAllDayGateItem()
			if tc.mutateItem != nil {
				tc.mutateItem(&it)
			}

			c, _ := ingestAllDayGateCase(t, u, it)
			if got := rejected(c, it.Claim); got != tc.want {
				t.Errorf("rejection = %q, want %q (all rejections=%+v)", got, tc.want, c.St.S.Rejections)
			}
			if kept(c, it.Claim) || entryWith(c, it.Claim) != nil {
				t.Error("negative-gate fact must not be persisted")
			}
		})
	}
}
