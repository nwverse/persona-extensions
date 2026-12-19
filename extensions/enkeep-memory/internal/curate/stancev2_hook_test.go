package curate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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
			Space:     "secret-payroll-token private space",
			Projects:  []string{"proj-core", "secret-payroll-token-ops"},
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
	// Stage 2 snapshot holds only single windowed BodyLines representation
	// (zero duplicate Body / OwnerLines / OtherLines allocations across Stages 3-5).
	if got.Body != "" || len(got.OwnerLines) != 0 || len(got.OtherLines) != 0 {
		t.Fatalf("expected single BodyLines representation, got Body=%q OwnerLines=%d OtherLines=%d",
			got.Body, len(got.OwnerLines), len(got.OtherLines))
	}
	// OriginSpace and Projects must also be filtered against private keywords.
	if got.OriginSpace != "" {
		t.Fatalf("private OriginSpace leaked: %q", got.OriginSpace)
	}
	if len(got.Projects) != 1 || got.Projects[0] != "proj-core" {
		t.Fatalf("Projects after privacy filter = %v, want [proj-core]", got.Projects)
	}
	rendered, _ := stancev2.BuildAnchorWindowedBody(got, stancev2.DefaultMaxBodyRunes)
	if strings.Contains(rendered, "secret-payroll-token") {
		t.Fatalf("privacy-matched line leaked into rendered body: %s", rendered)
	}
	if strings.Contains(rendered, "Unshown line") {
		t.Fatalf("unshown line leaked into rendered body: %s", rendered)
	}
	var ownerBodies, otherBodies []string
	for _, bl := range got.BodyLines {
		if bl.IsOwner {
			ownerBodies = append(ownerBodies, bl.Body)
		} else if bl.IsOther {
			otherBodies = append(otherBodies, bl.Body)
		}
	}
	if len(ownerBodies) != 1 || ownerBodies[0] != "No, never ship without load testing." {
		t.Fatalf("owner BodyLines = %v", ownerBodies)
	}
	if len(otherBodies) != 1 || otherBodies[0] != "Should we ship the cache rewrite without load testing?" {
		t.Fatalf("other BodyLines = %v", otherBodies)
	}
	if got.Meta == nil || len(got.Meta.People) != 0 {
		t.Fatalf("expected slimmed Meta without People slice, got %+v", got.Meta)
	}
}

// TestBuildStanceV2UnitsFromAdmitted_TwoPassWindowingBounded verifies that:
// Even with dozens of large admitted chats (>15,000 runes each), Pass 2 retains
// only top-N units and immediately windows each unit's BodyLines to <= DefaultMaxBodyRunes.
func TestBuildStanceV2UnitsFromAdmitted_TwoPassWindowingBounded(t *testing.T) {
	const totalChats = 60
	const capN = 5
	admitted := make([]triage.Decision, 0, totalChats)
	byRef := make(map[string]*Unit, totalChats)
	filler := strings.Repeat("engineering discussion line with synthetic context ", 8) // ~400 chars
	for i := 0; i < totalChats; i++ {
		ref := fmt.Sprintf("chats/room-%03d", i)
		lines := make([]norm.Line, 0, 50)
		shown := make(map[int]bool, 50)
		who := make(map[int]string, 50)
		auth := make(map[int]entry.SpeakerAuthority, 50)
		for ln := 1; ln <= 50; ln++ {
			body := fmt.Sprintf("turn-%02d %s", ln, filler)
			if i < capN && ln == 25 {
				body = "不行，不要跳过灰度发布检查。"
			}
			lines = append(lines, norm.Line{N: ln, Time: "10:00", Speaker: "Speaker", Body: body})
			shown[ln] = true
			if i < capN && ln == 25 {
				who[ln] = entry.WhoSelf
				auth[ln] = entry.AuthDirectSelfStatement
			} else {
				who[ln] = "person:other"
			}
		}
		kind := "group"
		if i < capN {
			kind = "dm"
		}
		byRef[ref] = &Unit{
			Ref:          ref,
			Day:          "2026-12-18",
			Meta:         kbsrc.Meta{ID: fmt.Sprintf("room-%03d", i), Kind: kind},
			Lines:        lines,
			Who:          who,
			WhoAuthority: auth,
		}
		admitted = append(admitted, triage.Decision{Chat: ref, Action: triage.Include, Shown: shown})
	}

	got := buildStanceV2UnitsFromAdmitted("2026-12-18", admitted, byRef, capN, nil)
	if len(got) != capN {
		t.Fatalf("got %d units, want %d", len(got), capN)
	}
	for _, u := range got {
		if u.Body != "" || len(u.OwnerLines) != 0 || len(u.OtherLines) != 0 {
			t.Fatalf("unit %s retained duplicate body/speaker slices", u.Ref)
		}
		totalRunes := 0
		for _, bl := range u.BodyLines {
			totalRunes += utf8.RuneCountInString(bl.Body)
		}
		// WindowUnitLines caps formatted output at DefaultMaxBodyRunes (plus small header/prefix tolerance).
		if totalRunes > stancev2.DefaultMaxBodyRunes+512 {
			t.Fatalf("unit %s retained %d runes > bounded limit", u.Ref, totalRunes)
		}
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

	// 4) Curator.ForgetSources cleans stance-shadow-v2/ entries for forgotten source "srcx"
	//    while keeping the primary removed count strictly unchanged.
	removed, err := c.ForgetSources([]string{"srcx"})
	if err != nil {
		t.Fatalf("ForgetSources err: %v", err)
	}
	if removed != 0 {
		t.Fatalf("expected primary removed count 0 (sidecar count logged separately), got %d", removed)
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

// TestForgetSources_PurgesStanceV2SidecarEvenOnPrimarySaveError verifies that:
// Even when the primary store save returns an error during ForgetSources, the
// deferred sidecar purge MUST still execute (after c.St.Unlock()) and clean
// stance-shadow-v2/.
func TestForgetSources_PurgesStanceV2SidecarEvenOnPrimarySaveError(t *testing.T) {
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
		t.Fatal(err)
	}
	c.stanceV2Hook.memSampler = func() int64 { return 100 }
	fm := &fakeDailyStanceV2Model{
		extractReply: `{"candidates":[{
			"domain":"work",
			"topic":"rollback policy",
			"speech_act":"assert",
			"commitment":"hard_decision",
			"reaction_quote":"Always keep automatic rollback enabled.",
			"proposition":"Keep automatic rollback enabled."
		}]}`,
	}
	units := []stancev2.Unit{{
		Source:          "S2",
		Ref:             "chats/srcerr-dm1",
		Day:             "2026-12-18",
		UnitKind:        "dm",
		SpeakerStatus:   stancev2.AuthVerifiedSelf,
		SpeakerVerified: true,
		OwnerLines:      []string{"Always keep automatic rollback enabled."},
		Body:            "[OWNER] Owner: Always keep automatic rollback enabled.",
	}}
	rep, err := c.runDailyStanceV2PassUnlocked(context.Background(), "2026-12-18", dir, StanceV2Shadow, units, fm, rt, c.Config())
	if err != nil || rep.ExchangeEvents != 1 {
		t.Fatalf("seed sidecar err=%v rep=%+v", err, rep)
	}

	// Seed one primary item referencing srcerr-dm1 so ForgetSources hits primary
	// state and invokes c.St.Save(), then replace state.json with a non-empty
	// directory so primary Save fails (cross-platform, root-safe) while
	// stance-shadow-v2/ remains writable.
	st.MutateItems()["it-srcerr"] = &store.Item{
		ID:       "it-srcerr",
		Claim:    "synthetic primary item",
		Evidence: []store.Evidence{{Chat: "chats/srcerr-dm1", Day: "2026-12-18"}},
	}
	statePath := filepath.Join(dir, "state.json")
	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(statePath, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(statePath, "blocker"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, ferr := c.ForgetSources([]string{"srcerr"})
	if ferr == nil {
		t.Fatalf("expected primary Save error when state.json is a non-empty directory")
	}
	evs, _, err := stancev2.LoadEventsReadOnly(dir)
	if err != nil || len(evs) != 0 {
		t.Fatalf("sidecar events after primary-error ForgetSources = %d (err=%v), want 0", len(evs), err)
	}
	posSnap, err := stancev2.LoadPositions(dir)
	if err != nil || len(posSnap.Positions) != 0 {
		t.Fatalf("sidecar positions after primary-error ForgetSources = %d (err=%v), want 0", len(posSnap.Positions), err)
	}
}

// TestRunDailyStanceV2PostPass_WallClockBudgetAndGPTMetric verifies wall-clock
// yielding and ErrNoAllowedModel metric attribution.
func TestRunDailyStanceV2PostPass_WallClockBudgetAndGPTMetric(t *testing.T) {
	t.Setenv(memguard.EnvMemoryLimitMiB, "320")
	t.Setenv(memguard.EnvStanceMemoryYieldMiB, "")

	t.Run("wall_clock_budget_yields_cleanly_between_units", func(t *testing.T) {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		var tick atomic.Int64
		base := time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC)
		cfg := Defaults()
		cfg.ModelPrimary = []string{"gemini-2.5-flash"}
		c := &Curator{
			St:  st,
			Cfg: cfg,
			Loc: time.UTC,
			Now: func() time.Time {
				// First few calls are within budget; once unit 1 finishes, clock jumps +30s.
				n := tick.Add(1)
				if n <= 3 {
					return base
				}
				return base.Add(30 * time.Second)
			},
		}
		c.stanceV2Hook.memSampler = func() int64 { return 100 }
		c.stanceV2Hook.wallClockBudgetOverride = 5 * time.Second
		rt, err := c.resolveStanceRoute()
		if err != nil {
			t.Fatal(err)
		}
		fm := &fakeDailyStanceV2Model{extractReply: `{"candidates":[]}`}
		units := []stancev2.Unit{
			{
				Source: "S2", Ref: "chats/dm-wc-1", Day: "2026-12-18", UnitKind: "dm",
				SpeakerStatus: stancev2.AuthVerifiedSelf, SpeakerVerified: true,
				OwnerLines: []string{"Keep unit one short."},
				Body:       "[OWNER] Owner: Keep unit one short.",
			},
			{
				Source: "S2", Ref: "chats/dm-wc-2", Day: "2026-12-18", UnitKind: "dm",
				SpeakerStatus: stancev2.AuthVerifiedSelf, SpeakerVerified: true,
				OwnerLines: []string{"Unit two should yield on wall clock."},
				Body:       "[OWNER] Owner: Unit two should yield on wall clock.",
			},
		}
		rep, err := c.runDailyStanceV2PassUnlocked(context.Background(), "2026-12-18", dir, StanceV2Shadow, units, fm, rt, c.Config())
		if err != nil {
			t.Fatalf("wall clock pass err: %v", err)
		}
		if !rep.Yielded || rep.YieldReason != "wall_clock_budget" {
			t.Fatalf("expected wall_clock_budget yield, got rep=%+v", rep)
		}
		if rep.UnitsAttempted != 1 || fm.calls.Load() != 1 {
			t.Fatalf("expected exactly 1 unit attempted before budget yield, got attempted=%d calls=%d", rep.UnitsAttempted, fm.calls.Load())
		}
	})

	t.Run("gpt_only_route_records_forbidden_gpt_metric", func(t *testing.T) {
		dir := t.TempDir()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		cfg := Defaults()
		cfg.ModelPrimary = []string{"gpt-5.4"}
		cfg.ModelFallback = nil
		c := &Curator{
			St:    st,
			Cfg:   cfg,
			Loc:   time.UTC,
			Model: &fakeDailyStanceV2Model{},
			Now:   func() time.Time { return time.Date(2026, 12, 18, 4, 0, 0, 0, time.UTC) },
		}
		units := []stancev2.Unit{{
			Source: "S2", Ref: "chats/dm-gpt", Day: "2026-12-18", UnitKind: "dm",
			SpeakerStatus: stancev2.AuthVerifiedSelf, SpeakerVerified: true,
			OwnerLines: []string{"Never call forbidden models."},
			Body:       "[OWNER] Owner: Never call forbidden models.",
		}}
		c.runDailyStanceV2PostPassUnlocked(context.Background(), "2026-12-18", StanceV2Shadow, units)
		raw, err := os.ReadFile(stancev2.MetricsDailyPath(dir))
		if err != nil {
			t.Fatalf("read metrics.jsonl: %v", err)
		}
		var m stancev2.DailyMetric
		if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &m); err != nil {
			t.Fatalf("unmarshal metric: %v", err)
		}
		if m.Errors != 1 || m.ForbiddenGPTBlocked != 1 {
			t.Fatalf("metric = %+v, want Errors=1 ForbiddenGPTBlocked=1", m)
		}
	})
}
