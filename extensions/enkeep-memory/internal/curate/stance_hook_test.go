package curate

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

type fakeDailyStanceModel struct {
	calls int
	reply string
}

func (f *fakeDailyStanceModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	f.calls++
	for _, m := range r.Models {
		if stance.IsForbiddenGPTModel(m) {
			return model.Response{}, stance.ErrNoAllowedModel
		}
	}
	return model.Response{Text: f.reply, Model: "gemini-2.5-flash"}, nil
}

func TestStanceLayerConfigAndEnvOverride(t *testing.T) {
	cfg := Defaults()
	if got := cfg.StanceLayerMode(); got != StanceLayerOff {
		t.Fatalf("default StanceLayerMode = %q, want off", got)
	}
	parsed, err := ParseConfig(json.RawMessage(`{"stance_layer":"INVALID"}`))
	if err != nil {
		t.Fatalf("ParseConfig err: %v", err)
	}
	if parsed.StanceLayer != StanceLayerOff {
		t.Fatalf("unknown stance_layer normalized to %q, want off", parsed.StanceLayer)
	}
	parsedOn, err := ParseConfig(json.RawMessage(`{"stance_layer":"shadow"}`))
	if err != nil {
		t.Fatalf("ParseConfig shadow err: %v", err)
	}
	if parsedOn.StanceLayerMode() != StanceLayerShadow {
		t.Fatalf("shadow mode = %q, want shadow", parsedOn.StanceLayerMode())
	}
	t.Setenv(StanceLayerEnv, "on")
	if got := parsedOn.StanceLayerMode(); got != StanceLayerOn {
		t.Fatalf("env override mode = %q, want on", got)
	}
}

func TestDailyStancePass_MultiSpeakerOwnerLineGuardAndPublishCache(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	cfg := Defaults()
	cfg.ModelPrimary = []string{"gpt-5.4", "gemini-2.5-flash"} // GPT must be stripped
	c := &Curator{
		St:   st,
		Cfg:  cfg,
		Live: &Live{},
		Now:  func() time.Time { return time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC) },
	}

	units := []Unit{
		// Group chat where line 1 is owner and line 2 is another participant.
		{
			Ref: "chats/group-101",
			Day: "2026-12-15",
			Meta: kbsrc.Meta{
				Kind:      "group",
				Projects:  []string{"atlas-core"},
				BodyState: kbsrc.BodyStateComplete,
				BodyBytes: 200,
			},
			Lines: []norm.Line{
				{N: 1, Time: "10:00", Speaker: "Owner", Body: "For atlas-core we should keep schemas strictly additive"},
				{N: 2, Time: "10:01", Speaker: "Colleague", Body: "I think we should rewrite the entire API from scratch"},
			},
			Who: map[int]string{
				1: entry.WhoSelf,
				2: "person:colleague-1",
			},
			WhoAuthority: map[int]entry.SpeakerAuthority{
				1: entry.AuthDirectSelfStatement,
			},
		},
	}

	// Model emits two candidates: one quoting Owner (line 1) and one wrongly quoting Colleague (line 2).
	fm := &fakeDailyStanceModel{
		reply: `{
			"candidates": [
				{
					"layer": "stance",
					"domain": "work",
					"topic": "schema evolution",
					"projects": ["atlas-core"],
					"stance_summary": "Keep atlas-core wire schemas strictly additive",
					"quote": "keep schemas strictly additive",
					"confidence": "high"
				},
				{
					"layer": "stance",
					"domain": "work",
					"topic": "api rewrite",
					"projects": ["atlas-core"],
					"stance_summary": "Rewrite the entire API from scratch",
					"quote": "rewrite the entire API from scratch",
					"confidence": "high"
				}
			]
		}`,
	}

	// 1) Under default stance_layer="off", runDailyStancePass is a zero-call no-op.
	runOff := &store.Run{Counts: map[string]int{}}
	c.runDailyStancePass(context.Background(), "2026-12-15", units, fm, false, runOff)
	if fm.calls != 0 {
		t.Fatalf("off mode invoked model %d times, want 0", fm.calls)
	}

	// 2) Under stance_layer="shadow", runDailyStancePass extracts and writes stances-state.json.
	c.UpdateConfig(func(cf *Config) { cf.StanceLayer = StanceLayerShadow })
	runShadow := &store.Run{Counts: map[string]int{}}
	c.runDailyStancePass(context.Background(), "2026-12-15", units, fm, false, runShadow)
	if fm.calls != 1 {
		t.Fatalf("shadow mode invoked model %d times, want 1", fm.calls)
	}

	loaded, err := stance.Load(dir)
	if err != nil {
		t.Fatalf("stance.Load: %v", err)
	}
	if len(loaded.Records) != 2 {
		t.Fatalf("stored records = %d, want 2", len(loaded.Records))
	}
	for _, r := range loaded.Records {
		switch r.Topic {
		case "schema evolution":
			if r.Status != stance.StatusActive || !r.HasVerifiedSelfSource() {
				t.Errorf("owner-quoted stance should be active+verified_self, got %+v", r)
			}
		case "api rewrite":
			if r.Status != stance.StatusTentativeUnverified || r.HasVerifiedSelfSource() {
				t.Errorf("colleague-quoted stance must be downgraded to tentative_unverified, got %+v", r)
			}
		}
	}

	// 3) Publish() builds and memoizes immutable snapshot (second Publish with unchanged file reuses same gen).
	st.Lock()
	c.Publish()
	views1, gen1 := c.StancesSnapshot()
	c.Publish()
	views2, gen2 := c.StancesSnapshot()
	st.Unlock()
	if len(views1) != 2 || gen1 == 0 {
		t.Fatalf("first Publish StancesSnapshot = (%d, %d), want (2, >0)", len(views1), gen1)
	}
	if len(views2) != 2 || gen2 != gen1 {
		t.Fatalf("second Publish without file change bumped gen: %d -> %d", gen1, gen2)
	}
}
