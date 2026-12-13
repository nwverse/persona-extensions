package curate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/export"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/verify"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/voice"
	"github.com/nwverse/persona/sdk/go/wire"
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

			// The daily settle pass must not promote a single reported_by_other quote to stable.
			c.settleAll(u.Day, run)
			settled := entryWith(c, it.Claim)
			if settled == nil {
				t.Fatal("world entry disappeared during settle")
			}
			if settled.Status != entry.Candidate {
				t.Errorf("settled entry status = %q, want %q", settled.Status, entry.Candidate)
			}
			if export.Usable(c.St.S, settled) {
				t.Error("settled all-day external fact became export-usable")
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
			name: "empty domain keeps the old owner gate",
			mutateItem: func(it *schema.Item) {
				it.Domain = ""
			},
			want: verify.NotAboutOwner,
		},
		{
			name: "implicit finance payload is not released",
			mutateItem: func(it *schema.Item) {
				it.Sensitive = ""
				it.Claim = "Nebula Queue salary review changed the rollout window."
			},
			want: verify.NotAboutOwner,
		},
		{
			name: "implicit health payload is not released",
			mutateItem: func(it *schema.Item) {
				it.Sensitive = ""
				it.Claim = "Nebula Queue on-call review noted insomnia symptoms."
			},
			want: verify.NotAboutOwner,
		},
		{
			name:   "recorded meeting without source marker stays restricted",
			ref:    "recordings/synth-meeting-plain-01",
			entity: "recordings",
			kind:   "meeting",
			want:   verify.NotAboutOwner,
		},
		{
			name:   "wearable source does not release a recorded meeting",
			ref:    "recordings/synth-meeting-wearable-01",
			entity: "recordings",
			kind:   "meeting",
			mutateUnit: func(u *Unit) {
				u.Meta.Source = "wearable"
			},
			want: verify.NotAboutOwner,
		},
		{
			name:   "wearable tag does not release a recorded meeting",
			ref:    "recordings/synth-meeting-tagged-01",
			entity: "recordings",
			kind:   "meeting",
			mutateUnit: func(u *Unit) {
				u.Meta.Tags = []string{"wearable"}
			},
			want: verify.NotAboutOwner,
		},
		{
			name: "agreement-only quote is not an external work fact",
			mutateUnit: func(u *Unit) {
				u.Lines[0].Body = "okay"
			},
			mutateItem: func(it *schema.Item) {
				it.Evidence[0].Quote = "okay"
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

func TestItemGateAllDayContextFailClosedAndClassScope(t *testing.T) {
	w := &verify.Window{
		Chat:  "recordings/synth-context-01",
		Kind:  "day",
		Owner: []string{"Psi Synthex"},
		All:   map[int]norm.Line{1: {N: 1, Body: allDayGateClaim}},
	}
	ev := []store.Evidence{{N: 1, Role: voice.RoleOther, Quote: allDayGateClaim}}
	it := newAllDayGateItem()

	// A caller without unit context cannot prove that this is a genuine all-day recording.
	if got := itemGateWithOptions(w, store.Fact, it, ev, nil, false); got != verify.NotAboutOwner {
		t.Fatalf("gate without context = %q, want fail-closed %q", got, verify.NotAboutOwner)
	}
	ctx := itemGateContext{allDayRecording: true}
	if got := itemGateWithOptions(w, store.Fact, it, ev, nil, false, ctx); got != "" {
		t.Fatalf("gate with all-day context = %q, want release", got)
	}
	for _, class := range []string{store.Practice, store.Knowledge} {
		if got := itemGateWithOptions(w, class, it, ev, nil, false, ctx); got != verify.NotAboutOwner {
			t.Errorf("class %s released with %q, want %q", class, got, verify.NotAboutOwner)
		}
	}
	meetingWindow := *w
	meetingWindow.Kind = "meeting"
	if got := itemGateWithOptions(&meetingWindow, store.Fact, it, ev, nil, false, ctx); got != verify.NotAboutOwner {
		t.Errorf("meeting window released with %q, want %q", got, verify.NotAboutOwner)
	}

	finance := it
	finance.Claim = "Nebula Queue salary review changed the rollout window."
	if got := itemGateWithOptions(w, store.Fact, finance, ev, nil, false, ctx); got != verify.NotAboutOwner {
		t.Errorf("implicit finance payload released with %q, want %q", got, verify.NotAboutOwner)
	}
	health := it
	health.Claim = "Nebula Queue on-call review noted insomnia symptoms."
	if got := itemGateWithOptions(w, store.Fact, health, ev, nil, false, ctx); got != verify.NotAboutOwner {
		t.Errorf("implicit health payload released with %q, want %q", got, verify.NotAboutOwner)
	}
}

func TestRecordingUnitAllDayFactSurvivesSettleAsCandidate(t *testing.T) {
	const recID = "rec-synth-settle-01"
	recap := fmt.Sprintf(`{
		"version": 1,
		"revision": 1,
		"generated_at": "2026-12-13T14:00:00Z",
		"final": true,
		"day": "2026-12-13",
		"summary": "Synthetic queue operations recap.",
		"timeline": [{"from": "09:30", "to": "10:15", "kind": "outside", "title": "Queue review", "points": [%q]}]
	}`, allDayGateClaim)
	kb := &syntheticKB{
		owner:   wire.KBOwner{Name: "Psi Synthex"},
		details: map[string]wire.KBDetail{
			"recordings/" + recID: {
				Kind:  "recordings",
				ID:    recID,
				Meta:  json.RawMessage(`{"id":"` + recID + `","kind":"day","started_at":"2026-12-13T09:00:00Z","revision":1}`),
				Recap: json.RawMessage(recap),
			},
		},
	}
	c, _ := newCurator(t, nil, "shadow")
	c.Src = kb
	c.Cfg.Language = "en"

	u, ok, err := c.recordingUnit(context.Background(), wire.KBEntry{Kind: "recordings", ID: recID}, "2026-12-13", true)
	if err != nil || !ok {
		t.Fatalf("recordingUnit: ok=%v err=%v", ok, err)
	}
	targetN := 0
	d := triage.Decision{Chat: u.Ref, Shown: map[int]bool{}, Tier: triage.TierOwn}
	for _, line := range u.Lines {
		d.Shown[line.N] = true
		if strings.Contains(line.Body, "Nebula Queue") {
			targetN = line.N
		}
	}
	if targetN == 0 {
		t.Fatalf("rendered recording has no target line: %+v", u.Lines)
	}
	if u.WhoAuthority[targetN] != entry.AuthReportedByOther {
		t.Fatalf("target authority = %q, want %q", u.WhoAuthority[targetN], entry.AuthReportedByOther)
	}

	it := newAllDayGateItem()
	it.Evidence = []schema.Evidence{{N: targetN, Quote: allDayGateClaim}}
	run := d8ingest(t, c, &u, d, schema.DailyOutput{Facts: []schema.Item{it}}, nil)
	if code := rejected(c, it.Claim); code != "" {
		t.Fatalf("recording fact rejected with %s (%+v)", code, c.St.S.Rejections)
	}
	e := entryWith(c, it.Claim)
	if e == nil {
		t.Fatal("recording fact entry not persisted")
	}
	if oneShot(e) {
		t.Fatal("reported_by_other recording quote must not satisfy oneShot")
	}

	c.settleAll(u.Day, run)
	e = entryWith(c, it.Claim)
	if e == nil || e.Status != entry.Candidate {
		t.Fatalf("entry after settle = %+v, want candidate", e)
	}
	if export.Usable(c.St.S, e) {
		t.Fatal("reported_by_other recording fact must not be export-usable after settle")
	}
}
