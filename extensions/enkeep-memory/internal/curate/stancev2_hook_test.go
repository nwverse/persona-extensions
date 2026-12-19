package curate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/memguard"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stance"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/stancev2"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
)

type fakeDailyStanceV2Model struct {
	calls        atomic.Int32
	extractReply string
	linkReply    string
	onCall       func(r model.Request)
}

func (f *fakeDailyStanceV2Model) Complete(_ context.Context, r model.Request) (model.Response, error) {
	f.calls.Add(1)
	if f.onCall != nil {
		f.onCall(r)
	}
	if !r.StrictModels {
		return model.Response{}, errors.New("expected StrictModels=true")
	}
	for _, m := range r.Models {
		if !stance.IsAllowedStanceModel(m) {
			return model.Response{}, stance.ErrNoAllowedModel
		}
	}
	if r.Step == "stance_v2_link" {
		rep := f.linkReply
		if rep == "" {
			rep = `{"relation":"new"}`
		}
		return model.Response{Text: rep, Model: "gemini-2.5-flash", InTokens: 60, OutTokens: 25}, nil
	}
	rep := f.extractReply
	if rep == "" {
		rep = `{"candidates":[]}`
	}
	return model.Response{Text: rep, Model: "gemini-2.5-flash", InTokens: 100, OutTokens: 45}, nil
}

func TestStanceV2ConfigDefaultsAndEnvOverride(t *testing.T) {
	t.Setenv(StanceV2Env, "")
	cfg := Defaults()
	if got := cfg.EffectiveStanceV2Mode(); got != StanceV2Shadow {
		t.Fatalf("default EffectiveStanceV2Mode = %q, want %q", got, StanceV2Shadow)
	}
	if cfg.ResolvedStanceV2().Mode != StanceV2Shadow {
		t.Fatalf("default ResolvedStanceV2.Mode = %q, want %q", cfg.ResolvedStanceV2().Mode, StanceV2Shadow)
	}

	parsedOff, err := ParseConfig(json.RawMessage(`{"stance_v2_mode":"off"}`))
	if err != nil {
		t.Fatalf("ParseConfig off err: %v", err)
	}
	if parsedOff.EffectiveStanceV2Mode() != StanceV2Off {
		t.Fatalf("parsed off mode = %q, want off", parsedOff.EffectiveStanceV2Mode())
	}

	parsedNested, err := ParseConfig(json.RawMessage(`{"stance_v2":{"mode":"on"}}`))
	if err != nil {
		t.Fatalf("ParseConfig nested err: %v", err)
	}
	if parsedNested.EffectiveStanceV2Mode() != StanceV2On {
		t.Fatalf("parsed nested on mode = %q, want on", parsedNested.EffectiveStanceV2Mode())
	}

	parsedInvalid, err := ParseConfig(json.RawMessage(`{"stance_v2_mode":"UNKNOWN"}`))
	if err != nil {
		t.Fatalf("ParseConfig invalid err: %v", err)
	}
	if parsedInvalid.EffectiveStanceV2Mode() != StanceV2Shadow {
		t.Fatalf("invalid stance_v2_mode normalized to %q, want shadow", parsedInvalid.EffectiveStanceV2Mode())
	}

	t.Setenv(StanceV2Env, "off")
	if got := parsedNested.EffectiveStanceV2Mode(); got != StanceV2Off {
		t.Fatalf("env override mode = %q, want off", got)
	}
}

func TestBuildStanceV2UnitsFromAdmitted_PrivacyDefenseInDepthAndSignalRanking(t *testing.T) {
	private := []string{"secret-payroll-token"}
	uDM := &Unit{
		Ref: "chats/dm-design",
		Day: "2026-12-18",
		Meta: kbsrc.Meta{
			ID:        "dm-design",
			Kind:      "dm",
			Name:      "Direct Design Thread",
			People:    []string{"owner", "partner"},
			BodyState: kbsrc.BodyStateComplete,
			BodyBytes: 512,
		},
		Lines: []norm.Line{
			{N: 1, Time: "10:00", Speaker: "Partner", Body: "Should we share secret-payroll-token in staging?"},
			{N: 2, Time: "10:01", Speaker: "Partner", Body: "Should we ship the cache rewrite without load testing?"},
			{N: 3, Time: "10:02", Speaker: "Owner", Body: "No, never ship without load testing."},
			{N: 4, Time: "10:03", Speaker: "Owner", Body: "Unshown line must stay out."},
		},
		Who: map[int]string{
			1: "person:p1",
			2: "person:p1",
			3: entry.WhoSelf,
			4: entry.WhoSelf,
		},
		WhoAuthority: map[int]entry.SpeakerAuthority{
			3: entry.AuthDirectSelfStatement,
			4: entry.AuthDirectSelfStatement,
		},
	}
	uLargeGroup := &Unit{
		Ref: "chats/group-allhands",
		Day: "2026-12-18",
		Meta: kbsrc.Meta{
			ID:     "group-allhands",
			Kind:   "group",
			Name:   "Company Lounge",
			People: make([]string, 60),
		},
		Lines: []norm.Line{
			{N: 1, Time: "09:00", Speaker: "Someone", Body: "Coffee machine is fixed on floor three."},
		},
		Who: map[int]string{1: "person:p2"},
	}

	admitted := []triage.Decision{
		{Chat: uLargeGroup.Ref, Action: triage.Include, Shown: map[int]bool{1: true}},
		{Chat: uDM.Ref, Action: triage.Include, Shown: map[int]bool{1: true, 2: true, 3: true}},
		{Chat: "chats/dropped-room", Action: triage.Drop, Shown: map[int]bool{1: true}},
	}
	byRef := map[string]*Unit{
		uDM.Ref:         uDM,
		uLargeGroup.Ref: uLargeGroup,
	}

	units := buildStanceV2UnitsFromAdmitted("2026-12-18", admitted, byRef, 1, private)
	if len(units) != 1 {
		t.Fatalf("ranked capped units = %d, want 1", len(units))
	}
	got := units[0]
	if got.Ref != uDM.Ref {
		t.Fatalf("top ranked unit = %q, want %q (DM must outrank noisy large group)", got.Ref, uDM.Ref)
	}
	if strings.Contains(got.Body, "secret-payroll-token") {
		t.Fatalf("privacy-matched line leaked into Body: %s", got.Body)
	}
	if strings.Contains(got.Body, "Unshown line") {
		t.Fatalf("unshown line leaked into Body: %s", got.Body)
	}
	if len(got.OwnerLines) != 1 || got.OwnerLines[0] != "No, never ship without load testing." {
		t.Fatalf("OwnerLines = %v", got.OwnerLines)
	}
	if len(got.OtherLines) != 1 || got.OtherLines[0] != "Should we ship the cache rewrite without load testing?" {
		t.Fatalf("OtherLines = %v", got.OtherLines)
	}
	if got.Meta == nil || len(got.Meta.People) != 0 {
		t.Fatalf("expected slimmed Meta without People slice, got %+v", got.Meta)
	}
}

func TestRunDailyStanceV2PassUnlocked_ShadowIsolationGuardsAndForgetSources(t *testing.T) {
	// Pin runtime memory budget deterministically (320 MiB soft -> 336 MiB stance yield line)
	// so CI GOMEMLIMIT settings cannot perturb the adaptive threshold.
	t.Setenv(memguard.EnvMemoryLimitMiB, "320")
	t.Setenv(memguard.EnvStanceMemoryYieldMiB, "")

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	stateBefore, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}

	cfg := Defaults()
	cfg.ModelPrimary = []string{"gemini-2.5-flash"}
	c := &Curator{
		St:  st,
		Cfg: cfg,
		Loc: time.UTC,
		Now: func() time.Time { return time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC) },
	}
	rt, err := c.resolveStanceRoute()
	if err != nil {
		t.Fatalf("resolveStanceRoute err: %v", err)
	}

	units := []stancev2.Unit{
		{
			Source:          "S2",
			Ref:             "chats/srcx-dm1",
			Day:             "2026-12-18",
			UnitKind:        "dm",
			SpeakerStatus:   stancev2.AuthVerifiedSelf,
			SpeakerVerified: true,
			OwnerLines:      []string{"No, keep the canary window at 24 hours."},
			OtherLines:      []string{"Can we shrink the canary window to 10 minutes?"},
			Body:            "[OTHER] Pat: Can we shrink the canary window to 10 minutes?\n[OWNER] Owner: No, keep the canary window at 24 hours.",
		},
	}

	// 1) BackgroundPaused yields before any model call.
	c.SetPauseBackground(true)
	c.stanceV2Hook.memSampler = func() int64 { return 64 }
	fm := &fakeDailyStanceV2Model{
		extractReply: `{"candidates":[{
			"domain":"work",
			"topic":"canary window",
			"speech_act":"veto",
			"commitment":"hard_decision",
			"stimulus":{"speaker_role":"other","quote":"Can we shrink the canary window to 10 minutes?"},
			"reaction_quote":"No, keep the canary window at 24 hours.",
			"proposition":"Keep the canary window at 24 hours."
		}]}`,
	}
	repPaused, err := c.runDailyStanceV2PassUnlocked(context.Background(), "2026-12-18", dir, StanceV2Shadow, units, fm, rt, c.Config())
	if err != nil {
		t.Fatalf("paused pass err: %v", err)
	}
	if !repPaused.Yielded || fm.calls.Load() != 0 {
		t.Fatalf("expected immediate yield under BackgroundPaused: yielded=%v calls=%d", repPaused.Yielded, fm.calls.Load())
	}

	// 2) RSS above stance threshold yields without calling model.
	c.SetPauseBackground(false)
	c.stanceV2Hook.memSampler = func() int64 { return 360 }
	repRSS, err := c.runDailyStanceV2PassUnlocked(context.Background(), "2026-12-18", dir, StanceV2Shadow, units, fm, rt, c.Config())
	if err != nil {
		t.Fatalf("rss yield err: %v", err)
	}
	if !repRSS.Yielded || repRSS.UnitsYieldedRSS != 1 || fm.calls.Load() != 0 {
		t.Fatalf("expected memory yield: rep=%+v calls=%d", repRSS, fm.calls.Load())
	}

	// 3) Healthy shadow pass writes ONLY to stance-shadow-v2/, leaves state.json
	//    byte-for-byte unchanged, and never creates stances-state.json.
	c.stanceV2Hook.memSampler = func() int64 { return 120 }
	repOK, err := c.runDailyStanceV2PassUnlocked(context.Background(), "2026-12-18", dir, StanceV2Shadow, units, fm, rt, c.Config())
	if err != nil {
		t.Fatalf("shadow pass err: %v", err)
	}
	if repOK.ExchangeEvents != 1 || fm.calls.Load() != 1 {
		t.Fatalf("unexpected shadow pass report: %+v calls=%d", repOK, fm.calls.Load())
	}
	stateAfter, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(stateBefore) != string(stateAfter) {
		t.Fatalf("shadow pass mutated state.json")
	}
	if _, err := os.Stat(filepath.Join(dir, stance.StateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shadow pass must never touch stances-state.json")
	}

	// 4) Curator.ForgetSources cleans stance-shadow-v2/ entries for forgotten source "srcx".
	removed, err := c.ForgetSources([]string{"srcx"})
	if err != nil {
		t.Fatalf("ForgetSources err: %v", err)
	}
	if removed == 0 {
		t.Fatalf("expected ForgetSources to report removed stancev2 records, got 0")
	}
	evs, _, err := stancev2.LoadEventsReadOnly(dir)
	if err != nil || len(evs) != 0 {
		t.Fatalf("events after ForgetSources = %d (err=%v), want 0", len(evs), err)
	}
	posSnap, err := stancev2.LoadPositions(dir)
	if err != nil || len(posSnap.Positions) != 0 {
		t.Fatalf("positions after ForgetSources = %d (err=%v), want 0", len(posSnap.Positions), err)
	}
}
