package curate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/kbsrc"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/norm"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/schema"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/triage"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/verify"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// All fixtures in this file use fictional orchard, bakery, pottery kiln, and greenhouse scenarios.

type unreadableReplyMode string

const (
	modeTruncatedEmpty    unreadableReplyMode = "truncated_empty"
	modeTruncatedFragment unreadableReplyMode = "truncated_fragment"
	modeValidJSONBadType  unreadableReplyMode = "valid_json_bad_type"
)

func makeUnreadableHub(rt *model.Route, decide func(step, userText string, models []string) (mode unreadableReplyMode, replyJSON string)) model.Hub {
	return model.Hub{
		Route: rt,
		TestCall: func(_ context.Context, params, out any) error {
			b, _ := json.Marshal(params)
			var p struct {
				Label    string `json:"label"`
				Messages []struct {
					Content string `json:"content"`
				} `json:"messages"`
				Models []string `json:"models"`
			}
			_ = json.Unmarshal(b, &p)
			userText := ""
			if len(p.Messages) > 0 {
				userText = p.Messages[0].Content
			}
			mode, replyJSON := decide(p.Label, userText, p.Models)
			switch mode {
			case modeTruncatedEmpty:
				data, _ := json.Marshal(wire.ModelInvalidOutput{
					Problem: "the reply has no JSON value (the reply was cut off at max_tokens)",
					Text:    "",
				})
				return &ext.Error{
					Code:    wire.ModelErrorCodeInvalidOutput,
					Message: "model.complete: the reply has no JSON value (the reply was cut off at max_tokens)",
					Data:    data,
				}
			case modeTruncatedFragment:
				data, _ := json.Marshal(wire.ModelInvalidOutput{
					Problem: "the reply has no JSON value (the reply was cut off at max_tokens)",
					Text:    `{"summary":[{"text":"Preheat the stone hearth before loading rye`,
				})
				return &ext.Error{
					Code:    wire.ModelErrorCodeInvalidOutput,
					Message: "model.complete: the reply has no JSON value (the reply was cut off at max_tokens)",
					Data:    data,
				}
			case modeValidJSONBadType:
				data, _ := json.Marshal(wire.ModelInvalidOutput{
					Problem: "$.observations: expected array",
					Text:    `{"observations":"not-an-array","summary":[]}`,
				})
				return &ext.Error{
					Code:    wire.ModelErrorCodeInvalidOutput,
					Message: "model.complete: $.observations: expected array",
					Data:    data,
				}
			}
			cand := "synth-primary"
			if len(p.Models) > 0 {
				cand = p.Models[0]
			}
			res := struct {
				wire.ModelCompleteResult
				Candidate string `json:"candidate,omitempty"`
			}{
				ModelCompleteResult: wire.ModelCompleteResult{
					Text:       replyJSON,
					JSON:       json.RawMessage(replyJSON),
					Model:      cand,
					StopReason: "end_turn",
				},
				Candidate: cand,
			}
			rb, _ := json.Marshal(res)
			return json.Unmarshal(rb, out)
		},
	}
}

func refusalToMap(t *testing.T, r store.Refusal) map[string]any {
	t.Helper()
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("marshal refusal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal refusal: %v", err)
	}
	return m
}

func makeSyntheticOrchardChat(id, name string, dayBase time.Time) (wire.KBEntry, wire.KBDetail) {
	meta, _ := json.Marshal(map[string]any{"id": id, "source": "persona", "kind": "assistant", "name": name, "mine": true})
	return wire.KBEntry{Kind: "chats", ID: id, Name: name, Updated: dayBase, Source: "persona", Extra: "assistant"},
		wire.KBDetail{Kind: "chats", ID: id, Meta: meta}
}

// TestDailyUnreadableRepliesNeverMarkedDoneSplitAndRecover verifies that truncated empty text,
// non-JSON truncated fragments, and valid JSON objects with mismatched field types all trigger
// binary split in daily digestion, never write Done for unreadable leaves, keep refusal counters
// untouched, record content-free unreadable entries, render a separate report section, and
// recover only the skipped leaf on a subsequent forced rerun.
func TestDailyUnreadableRepliesNeverMarkedDoneSplitAndRecover(t *testing.T) {
	const day = "2026-06-02"
	const leafMarker = "SYNTH_RYE_TRUNC_14"

	modes := []unreadableReplyMode{
		modeTruncatedEmpty,
		modeTruncatedFragment,
		modeValidJSONBadType,
	}

	for _, mode := range modes {
		t.Run(string(mode), func(t *testing.T) {
			dir := t.TempDir()
			st, err := store.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			dayBase := time.Date(2026, 6, 2, 9, 0, 0, 0, time.UTC)
			eBakery, dBakery := makeSyntheticOrchardChat("synth-bakery", "Synth Rye Bakery", dayBase)
			msgs := make([]wire.KBDayMessage, 16)
			for i := 0; i < 16; i++ {
				n := i + 1
				switch {
				case n == 14:
					msgs[i] = wire.KBDayMessage{N: n, Text: fmt.Sprintf("09:%02d 我: 酸面团进石窑前先核对蒸汽表 %s。", i, leafMarker)}
				case n%2 == 1:
					msgs[i] = wire.KBDayMessage{N: n, Text: fmt.Sprintf("09:%02d 我: 第 %d 批面团室温发酵。", i, n)}
				default:
					msgs[i] = wire.KBDayMessage{N: n, Text: fmt.Sprintf("09:%02d 助手: 已记下第 %d 批发酵时间。", i, n)}
				}
			}
			kb := &synthBackfillKB{
				day:     day,
				entries: []wire.KBEntry{eBakery},
				details: map[string]wire.KBDetail{"chats/synth-bakery": dBakery},
				days:    map[string]wire.KBDayResult{"synth-bakery@" + day: {Day: day, Messages: msgs}},
			}

			now := time.Date(2026, 6, 3, 3, 0, 0, 0, time.UTC)
			rt := &model.Route{
				Short: "synth-primary",
				Long:  "synth-primary",
				Stats: model.OpenStats(dir, now),
				Now:   func() time.Time { return now },
			}
			rt.Stats.Loc = time.UTC

			allowLeaf := false
			var mu sync.Mutex
			var rerunLines [][]int

			hub := makeUnreadableHub(rt, func(step, userText string, _ []string) (unreadableReplyMode, string) {
				if step != "daily" {
					return "", `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`
				}
				var in schema.DailyInput
				_ = json.Unmarshal([]byte(userText), &in)
				ns := make([]int, len(in.Lines))
				for i, l := range in.Lines {
					ns[i] = l.N
				}
				mu.Lock()
				recovering := allowLeaf
				if recovering {
					rerunLines = append(rerunLines, ns)
				}
				mu.Unlock()
				if strings.Contains(userText, leafMarker) {
					if !recovering {
						return mode, ""
					}
					outObj := schema.DailyOutput{
						Observations: []schema.Observation{{
							Facet:      "workflow",
							Text:       "酸面团进石窑前先核对蒸汽表",
							Situation:  "酸面团进石窑前",
							Choice:     "先核对蒸汽表再入炉",
							Domain:     entry.Work,
							Confidence: "high",
							Impact:     schema.ObsImpact{Moment: "every_turn", Action: "装炉前检查蒸汽表"},
							Evidence:   []schema.Evidence{{N: 14, Quote: "酸面团进石窑前先核对蒸汽表"}},
						}},
					}
					rb, _ := json.Marshal(outObj)
					return "", string(rb)
				}
				return "", `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`
			})

			cfg := Defaults()
			cfg.Mode = "shadow"
			cfg.Language = "zh-Hans"
			cfg.AdmitAllBelowTokens = 0
			cfg.Graph = false
			cfg.ModelShort = "synth-primary"
			cfg.ModelLong = "synth-primary"

			c := &Curator{
				Src:     kb,
				Model:   hub,
				St:      st,
				Cfg:     cfg,
				Loc:     time.UTC,
				Now:     func() time.Time { return now },
				Live:    &Live{},
				Workers: 1,
			}

			run, err := c.RunDaily(context.Background(), day, false)
			if err != nil {
				t.Fatalf("RunDaily returned error (day stuck): %v", err)
			}
			if run.Counts["digest_errors"] != 0 || run.Counts["answer_unparsed"] != 0 {
				t.Fatalf("unexpected error/unparsed counts: %v", run.Counts)
			}
			if run.Counts["daily_refused"] != 0 || run.Counts["daily_refused_skipped"] != 0 || run.Counts["daily_refused_lines"] != 0 {
				t.Fatalf("unreadable reply polluted refusal counts: %v", run.Counts)
			}
			if run.Counts["digested"] != 2 {
				t.Fatalf("digested = %d, want 2 (1-8 and 9-12)", run.Counts["digested"])
			}
			if run.Counts["daily_split_calls"] != 5 {
				t.Fatalf("daily_split_calls = %d, want 5 (1-16, 1-8, 9-16, 9-12, 13-16)", run.Counts["daily_split_calls"])
			}

			// Verify 3 unreadable records: 1-16 split, 9-16 split, 13-16 skipped, all with cause="unreadable" and zero message text.
			if len(run.Refusals) != 3 {
				t.Fatalf("len(run.Refusals) = %d, want 3: %+v", len(run.Refusals), run.Refusals)
			}
			wantRanges := [][2]int{{1, 16}, {9, 16}, {13, 16}}
			wantOutcomes := []string{store.RefusalSplit, store.RefusalSplit, store.RefusalSkipped}
			for i, r := range run.Refusals {
				if r.From != wantRanges[i][0] || r.To != wantRanges[i][1] || r.Outcome != wantOutcomes[i] {
					t.Fatalf("Refusals[%d] = (%d-%d %s), want (%d-%d %s)", i, r.From, r.To, r.Outcome, wantRanges[i][0], wantRanges[i][1], wantOutcomes[i])
				}
				if strings.Contains(r.Reason, leafMarker) || strings.Contains(r.Reason, "酸面团") {
					t.Fatalf("unreadable record leaked message text: %+v", r)
				}
				m := refusalToMap(t, r)
				if m["cause"] != "unreadable" {
					t.Fatalf("Refusals[%d] JSON cause = %v, want %q", i, m["cause"], "unreadable")
				}
			}

			// Verify Done records exist ONLY for 1-8 and 9-12, NEVER for 13-16 or 1-16.
			var doneParts []string
			if err := c.St.RangeDone(func(d *store.Done) error {
				if d != nil && d.Step == "daily" && d.Day == day {
					doneParts = append(doneParts, d.Part)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			slices.Sort(doneParts)
			if !slices.Equal(doneParts, []string{"1-8", "9-12"}) {
				t.Fatalf("daily Done parts = %v, want [1-8 9-12] (unreadable leaf 13-16 must not be marked Done)", doneParts)
			}

			// Report must separate unreadable from refusals.
			if !strings.Contains(run.Report, "## 回复截断或不可解析") {
				t.Fatalf("report missing unreadable section:\n%s", run.Report)
			}
			if !strings.Contains(run.Report, "跳过 1 批（摘要没读 4 行）") {
				t.Fatalf("report missing unreadable skipped summary:\n%s", run.Report)
			}
			if strings.Contains(run.Report, "## 模型拒答") {
				t.Fatalf("report wrongly showed refusal section for unreadable-only run:\n%s", run.Report)
			}

			// Forced rerun recovers ONLY leaf 13-16 (1 call); siblings 1-8 and 9-12 replay with 0 calls.
			mu.Lock()
			allowLeaf = true
			mu.Unlock()
			if _, err := c.QueueRerun(day, day, "2026-06-03", true); err != nil {
				t.Fatalf("QueueRerun force: %v", err)
			}
			rerun, err := c.RunDaily(context.Background(), day, false)
			if err != nil {
				t.Fatalf("forced rerun RunDaily: %v", err)
			}
			mu.Lock()
			gotRerun := slices.Clone(rerunLines)
			mu.Unlock()
			if len(gotRerun) != 1 || !slices.Equal(gotRerun[0], []int{13, 14, 15, 16}) {
				t.Fatalf("forced rerun calls = %v, want single call [[13 14 15 16]]", gotRerun)
			}
			if rerun.Counts["digest_replayed"] != 2 || rerun.Counts["digested"] != 1 {
				t.Fatalf("forced rerun counts = %v, want digest_replayed=2 digested=1", rerun.Counts)
			}
		})
	}
}

// TestDailyRefusalByteForByteInvariance pins that refusal records omit "cause" in JSON, preserve
// all existing refusal counters, and keep the refusal report section unchanged.
func TestDailyRefusalByteForByteInvariance(t *testing.T) {
	const day = "2026-06-04"
	const marker = "SYNTH_REFUSAL_INVARIANT_6"

	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	dayBase := time.Date(2026, 6, 4, 9, 0, 0, 0, time.UTC)
	eKiln, dKiln := makeSyntheticOrchardChat("synth-kiln", "Synth Brick Kiln", dayBase)
	msgs := make([]wire.KBDayMessage, 8)
	for i := 0; i < 8; i++ {
		n := i + 1
		if n == 6 {
			msgs[i] = wire.KBDayMessage{N: n, Text: fmt.Sprintf("10:%02d 我: 装窑前确认釉料浓度 %s。", i, marker)}
		} else if n%2 == 1 {
			msgs[i] = wire.KBDayMessage{N: n, Text: fmt.Sprintf("10:%02d 我: 第 %d 层留出排烟通道。", i, n)}
		} else {
			msgs[i] = wire.KBDayMessage{N: n, Text: fmt.Sprintf("10:%02d 助手: 已记录第 %d 层排法。", i, n)}
		}
	}
	kb := &synthBackfillKB{
		day:     day,
		entries: []wire.KBEntry{eKiln},
		details: map[string]wire.KBDetail{"chats/synth-kiln": dKiln},
		days:    map[string]wire.KBDayResult{"synth-kiln@" + day: {Day: day, Messages: msgs}},
	}
	now := time.Date(2026, 6, 5, 3, 0, 0, 0, time.UTC)
	rt := &model.Route{
		Short: "synth-primary",
		Long:  "synth-primary",
		Stats: model.OpenStats(dir, now),
		Now:   func() time.Time { return now },
	}
	hub := makeRefusedThenFormatHub(t, rt, func(step, userText string, _ []string) synthChainOutcome {
		if step == "daily" && strings.Contains(userText, marker) {
			return synthChainOutcome{refusedThenFormat: true}
		}
		return synthChainOutcome{replyJSON: `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`}
	})
	cfg := Defaults()
	cfg.Mode = "shadow"
	cfg.Language = "zh-Hans"
	cfg.AdmitAllBelowTokens = 0
	cfg.Graph = false
	cfg.ModelShort = "synth-primary"
	cfg.ModelLong = "synth-primary"

	c := &Curator{
		Src:   kb,
		Model: hub,
		St:    st,
		Cfg:   cfg,
		Loc:   time.UTC,
		Now:   func() time.Time { return now },
		Live:  &Live{},
	}
	run, err := c.RunDaily(context.Background(), day, false)
	if err != nil {
		t.Fatalf("RunDaily: %v", err)
	}
	if run.Counts["daily_refused"] != 2 || run.Counts["daily_refused_skipped"] != 1 || run.Counts["daily_refused_lines"] != 4 {
		t.Fatalf("refusal counts = %v, want daily_refused=2 daily_refused_skipped=1 daily_refused_lines=4", run.Counts)
	}
	if len(run.Refusals) != 2 {
		t.Fatalf("len(run.Refusals) = %d, want 2", len(run.Refusals))
	}
	for i, r := range run.Refusals {
		m := refusalToMap(t, r)
		if _, hasCause := m["cause"]; hasCause {
			t.Fatalf("Refusals[%d] must omit \"cause\" for refusal invariance, got %v", i, m)
		}
		if m["reason"] != "ai: the model declined to answer" {
			t.Fatalf("Refusals[%d] reason = %v, want %q", i, m["reason"], "ai: the model declined to answer")
		}
	}
	if !strings.Contains(run.Report, "## 模型拒答") || strings.Contains(run.Report, "## 回复截断或不可解析") {
		t.Fatalf("refusal-only report section mismatch:\n%s", run.Report)
	}
	if snap := c.Live.Snapshot(); snap == nil || snap.Daily == nil || snap.Daily.Skipped != 4 {
		t.Fatalf("snapshot daily skipped mismatch: %+v", snap)
	}
}

// TestWeeklyClusterMergeTypeMismatchFallsBackDeterministically pins the weekly.go:1021 fix:
// when the model returns a valid JSON object whose field types fail json.Unmarshal into
// schema.WeeklyOutput, consolidateItemsUnlocked must record the parse error and run
// deterministicMerges instead of silently dropping merges.
func TestWeeklyClusterMergeTypeMismatchFallsBackDeterministically(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 8, 4, 0, 0, 0, time.UTC)
	st.S.Items = map[string]*store.Item{
		"it-orchard-1": {
			ID:       "it-orchard-1",
			Class:    store.Fact,
			Claim:    "Prune apple tree water sprouts in late winter before buds swell",
			Status:   "candidate",
			Days:     []string{"2026-06-02"},
			Weeks:    []string{"2026-W23"},
			Sources:  2,
			Evidence: []store.Evidence{{Chat: "chats/orchard-a", Day: "2026-06-02", N: 1, Quote: "prune water sprouts"}, {Chat: "chats/orchard-b", Day: "2026-06-02", N: 2, Quote: "late winter pruning"}},
		},
		"it-orchard-2": {
			ID:       "it-orchard-2",
			Class:    store.Fact,
			Claim:    "Prune apple tree water sprouts in late winter before buds swell",
			Status:   "candidate",
			Days:     []string{"2026-06-03"},
			Weeks:    []string{"2026-W23"},
			Sources:  1,
			Evidence: []store.Evidence{{Chat: "chats/orchard-c", Day: "2026-06-03", N: 3, Quote: "prune sprouts late winter"}},
		},
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}

	rt := &model.Route{
		Short: "synth-primary",
		Long:  "synth-primary",
		Stats: model.OpenStats(dir, now),
		Now:   func() time.Time { return now },
	}
	// Valid JSON object whose "merges" field has wrong type (string instead of array): passes
	// fromInvalidOutput's JSON-object check (merr == nil) and fails json.Unmarshal into WeeklyOutput.
	hub := model.Hub{
		Route: rt,
		TestCall: func(_ context.Context, _, out any) error {
			data, _ := json.Marshal(wire.ModelInvalidOutput{
				Problem: "$.merges: expected array",
				Text:    `{"merges":"not-an-array","conflicts":[]}`,
			})
			return &ext.Error{
				Code:    wire.ModelErrorCodeInvalidOutput,
				Message: "model.complete: $.merges: expected array",
				Data:    data,
			}
		},
	}

	cfg := Defaults()
	cfg.Language = "en"
	c := &Curator{
		St:    st,
		Cfg:   cfg,
		Loc:   time.UTC,
		Now:   func() time.Time { return now },
		Model: hub,
	}
	run := newRunT()
	days := []string{"2026-06-01", "2026-06-02", "2026-06-03", "2026-06-04", "2026-06-05", "2026-06-06", "2026-06-07"}
	if err := c.consolidateItemsUnlocked(context.Background(), hub, "2026-W23", days, run, false); err != nil {
		t.Fatalf("consolidateItemsUnlocked: %v", err)
	}
	if run.Counts["merged"] != 1 {
		t.Fatalf("run.Counts[merged] = %d, want 1 (deterministicMerges fallback must run on JSON type mismatch)", run.Counts["merged"])
	}
	relItems, err := st.AcquireItems()
	if err != nil {
		t.Fatal(err)
	}
	defer relItems()
	if st.S.Items["it-orchard-2"].Status != "merged" || st.S.Items["it-orchard-2"].MergedInto != "it-orchard-1" {
		t.Fatalf("duplicate item not deterministically merged: %+v", st.S.Items["it-orchard-2"])
	}
	if !slices.ContainsFunc(run.Notes, func(s string) bool { return strings.Contains(s, "周级合并：模型出错") }) {
		t.Fatalf("run.Notes missing weekly merge error note: %v", run.Notes)
	}
	var weeklyDone int
	if err := st.RangeDone(func(d *store.Done) error {
		if d != nil && d.Step == "weekly" {
			weeklyDone++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if weeklyDone != 0 {
		t.Fatalf("weekly Done count = %d, want 0 (unparseable reply must not be marked Done)", weeklyDone)
	}
}

// TestOtherCurateStepsHandleUnreadableOutput verifies every other curate step against truncated
// unreadable replies: triage/merge/abstract/review skip without aborting or advancing signatures,
// consolidate/cards halve to standalone, and seed_sensitive still aborts import.
func TestOtherCurateStepsHandleUnreadableOutput(t *testing.T) {
	now := time.Date(2026, 6, 8, 12, 0, 0, 0, time.UTC)

	t.Run("triage_records_unreadable_without_refusal_count", func(t *testing.T) {
		c := lockedCurator(t)
		rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		hub := makeUnreadableHub(rt, func(string, string, []string) (unreadableReplyMode, string) {
			return modeTruncatedEmpty, ""
		})
		u := &Unit{
			Ref:   "chats/synth-greenhouse",
			Day:   "2026-06-08",
			Meta:  kbsrc.Meta{ID: "synth-greenhouse", Name: "Synth Greenhouse", Kind: "group", Source: "lark"},
			Lines: []norm.Line{{N: 1, Time: "09:00", Speaker: "gardener-a", Body: "Vent roof panels at noon"}},
		}
		d := triage.Decision{Chat: u.Ref, Shown: map[int]bool{1: true}}
		run := newRunT()
		down := false
		var why error
		c.aiTriage(context.Background(), hub, u, &d, []string{"gardener-a"}, run, &down, &why)
		if down || why != nil {
			t.Fatalf("aiTriage marked model down: down=%v why=%v", down, why)
		}
		if d.Action != triage.DigestOnly {
			t.Fatalf("d.Action = %q, want %q", d.Action, triage.DigestOnly)
		}
		if run.Counts["triage_refused"] != 0 {
			t.Fatalf("triage_refused = %d, want 0", run.Counts["triage_refused"])
		}
		if len(run.Refusals) != 1 || run.Refusals[0].Step != "triage" || run.Refusals[0].Outcome != store.RefusalWeekly {
			t.Fatalf("run.Refusals = %+v, want 1 triage weekly record", run.Refusals)
		}
		if m := refusalToMap(t, run.Refusals[0]); m["cause"] != "unreadable" {
			t.Fatalf("triage record cause = %v, want unreadable", m["cause"])
		}
	})

	t.Run("consolidate_splits_unreadable_without_refusal_count", func(t *testing.T) {
		c := lockedCurator(t)
		c.Observe(act(entry.Workflow, "Check cedar mulch depth before frost", "chats/orchard-1", "2026-06-02", "quote-1"), "t")
		c.Observe(act(entry.Workflow, "Inspect graft tape SYNTH_CONS_UNREAD", "chats/orchard-2", "2026-06-03", "quote-2"), "t")

		rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		hub := makeUnreadableHub(rt, func(step, userText string, _ []string) (unreadableReplyMode, string) {
			if step == "consolidate" && strings.Contains(userText, "SYNTH_CONS_UNREAD") {
				return modeTruncatedFragment, ""
			}
			if step == "consolidate" {
				return "", `{"decisions":[{"item":"a1","action":"new","reason":"orchard","new":{"key":"mulch-depth","type":"check","text":"Check cedar mulch depth before frost"}}]}`
			}
			return "", `{}`
		})
		run := newRunT()
		if err := c.Consolidate(context.Background(), hub, "2026-06-04", run); err != nil {
			t.Fatalf("Consolidate returned error on unreadable: %v", err)
		}
		if run.Counts["consolidate_refused"] != 0 {
			t.Fatalf("consolidate_refused = %d, want 0", run.Counts["consolidate_refused"])
		}
		if run.Counts["consolidate_errors"] != 0 || run.Counts["consolidate_standalone"] != 1 {
			t.Fatalf("consolidate counts = %v, want errors=0 standalone=1", run.Counts)
		}
	})

	t.Run("cards_splits_unreadable_without_refusal_count", func(t *testing.T) {
		c := cardCurator(t)
		cardAct(c, pA, entry.PartFact, "responsibility", "Roasts barley malt on Mondays", "chats/mill-1", "2026-06-02", pA, false)
		cardAct(c, pA, entry.PartFact, "responsibility", "Sieves rye flour SYNTH_CARD_UNREAD", "chats/mill-2", "2026-06-03", pA, false)

		rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		hub := makeUnreadableHub(rt, func(_ string, userText string, _ []string) (unreadableReplyMode, string) {
			if strings.Contains(userText, "SYNTH_CARD_UNREAD") {
				return modeTruncatedEmpty, ""
			}
			return "", `{"lines":[{"line":"","key":"malt","part":"fact","dim":"responsibility","text":"Roasts barley malt on Mondays","items":["a1"]}],"skip":[],"advice":""}`
		})
		run := newRunT()
		c.RunCards(context.Background(), hub, "2026-06-08", run)
		if run.Counts["cards_refused"] != 0 {
			t.Fatalf("cards_refused = %d, want 0", run.Counts["cards_refused"])
		}
		if run.Counts["cards_errors"] != 0 || run.Counts["cards_people"] != 1 {
			t.Fatalf("cards counts = %v, want errors=0 people=1", run.Counts)
		}
	})

	t.Run("merge_chunked_unreadable_does_not_advance_group_sig", func(t *testing.T) {
		c := lockedCurator(t)
		const groupKey = "workflow:orchard"
		for i := 1; i <= 170; i++ {
			id := fmt.Sprintf("e-unr-%03d", i)
			c.St.S.Entries[id] = &entry.Entry{
				ID:       id,
				Facet:    entry.Workflow,
				Grain:    entry.Class,
				Type:     "orchard",
				Text:     fmt.Sprintf("Inspect nozzle #%03d before dawn misting", i),
				Status:   entry.Stable,
				Origin:   entry.Behavior,
				Count:    2,
				First:    "2026-06-01",
				Last:     "2026-06-07",
				Updated:  "2026-06-07T00:00:00Z",
				Evidence: []entry.Evidence{{Source: entry.SrcChat, Ref: "chats/orchard", Day: "2026-06-01", N: i, Who: entry.WhoSelf, Quote: fmt.Sprintf("nozzle #%03d", i)}},
			}
		}
		rt1 := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		hub1 := makeUnreadableHub(rt1, func(_ string, userText string, _ []string) (unreadableReplyMode, string) {
			if strings.Contains(userText, "nozzle #001") {
				return modeTruncatedEmpty, ""
			}
			return "", `{"kinds":[]}`
		})
		run1 := newRunT()
		if err := c.mergeClasses(context.Background(), hub1, run1); err != nil {
			t.Fatalf("run1 mergeClasses error: %v", err)
		}
		if run1.Counts["merge_refused"] != 0 || run1.Counts["merge_calls"] != 2 {
			t.Fatalf("run1 counts = %v, want merge_refused=0 merge_calls=2", run1.Counts)
		}
		if sig := c.St.S.MergeGroupSigs[groupKey]; sig != "" {
			t.Fatalf("run1 wrote MergeGroupSigs[%q] = %q despite unreadable chunk, want empty", groupKey, sig)
		}
		var sawFirst bool
		rt2 := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		hub2 := makeUnreadableHub(rt2, func(_ string, userText string, _ []string) (unreadableReplyMode, string) {
			if strings.Contains(userText, "nozzle #001") {
				sawFirst = true
			}
			return "", `{"kinds":[]}`
		})
		run2 := newRunT()
		if err := c.mergeClasses(context.Background(), hub2, run2); err != nil {
			t.Fatalf("run2 mergeClasses error: %v", err)
		}
		if run2.Counts["merge_calls"] != 3 || !sawFirst {
			t.Fatalf("run2 did not retry unreadable chunk: calls=%d sawFirst=%v", run2.Counts["merge_calls"], sawFirst)
		}
	})

	t.Run("abstract_and_review_skip_unreadable_without_refusal_count", func(t *testing.T) {
		c := lockedCurator(t)
		for i := 1; i <= 3; i++ {
			c.create(&entry.Entry{Facet: entry.Interaction, Grain: entry.Class, Type: "garden", Text: fmt.Sprintf("Greenhouse shade note %d", i), Status: entry.Stable}, "t")
			c.create(&entry.Entry{Facet: entry.Workflow, Grain: entry.Class, Type: "kiln", Text: fmt.Sprintf("Kiln glaze step %d", i), Status: entry.Stable}, "t")
		}
		rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		var seenFacets []string
		hub := makeUnreadableHub(rt, func(step, userText string, _ []string) (unreadableReplyMode, string) {
			if step == "review" {
				return modeTruncatedEmpty, ""
			}
			var in struct {
				Facet string `json:"facet"`
			}
			_ = json.Unmarshal([]byte(userText), &in)
			seenFacets = append(seenFacets, in.Facet)
			if in.Facet == string(entry.Interaction) {
				return modeTruncatedEmpty, ""
			}
			return "", `{"abstracts":[]}`
		})
		run := newRunT()
		if err := c.liftAbstracts(context.Background(), hub, run); err != nil {
			t.Fatalf("liftAbstracts aborted on unreadable: %v", err)
		}
		if run.Counts["abstract_refused"] != 0 || run.Counts["abstract_calls"] != 1 || !slices.Contains(seenFacets, string(entry.Workflow)) {
			t.Fatalf("liftAbstracts counts=%v seen=%v", run.Counts, seenFacets)
		}
		got, calls, refused, err := c.reviewPure(context.Background(), hub, `{"entries":[]}`)
		if err != nil || calls != 0 || refused != 0 || len(got) != 0 {
			t.Fatalf("reviewPure = (len=%d, calls=%d, refused=%d, err=%v), want (0, 0, 0, nil)", len(got), calls, refused, err)
		}
	})

	t.Run("seed_sensitive_still_aborts_import_on_unreadable", func(t *testing.T) {
		rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(t.TempDir(), now), Now: func() time.Time { return now }}
		hub := makeUnreadableHub(rt, func(string, string, []string) (unreadableReplyMode, string) {
			return modeTruncatedEmpty, ""
		})
		c, _ := newCurator(t, hub, "review")
		seedDoc := SeedFormat{
			Source: "notes",
			Items:  []SeedItem{{ID: "s1", Kind: "fact", Text: "Cedar benches get linseed oil each autumn", Confirmed: "2026-06-01"}},
		}
		_, err := c.ImportSeeds(context.Background(), seedDoc, true, 0)
		if err == nil {
			t.Fatal("ImportSeeds succeeded despite unreadable seed_sensitive reply, want error")
		}
		if errors.Is(err, model.ErrRefused) {
			t.Fatalf("unreadable seed_sensitive must not classify as ErrRefused: %v", err)
		}
		if len(c.St.S.Entries) != 0 {
			t.Fatalf("imported %d entries despite unreadable error, want 0", len(c.St.S.Entries))
		}
	})
}

// TestHistoricalAnswerUnparsedForcedRerunRecovery constructs handwritten pre-fix historical state
// (Done records with Passed=0/Flagged=0/Reject=0 + bad raw files + answer/schema Rejections) across
// all three bad raw shapes (empty, truncated non-JSON fragment, valid JSON with wrong field type)
// plus two control units (valid empty observations, intact sibling with 1 observation). It verifies:
//   - Normal daily run does not scan raw files or re-send any historical chunks (0 calls).
//   - Forced rerun re-sends ONLY the 3 historically unparseable chunks, replays both controls with
//     0 calls, clears the 3 historical rejections, counts only digest_unparsed_requeued=3 without
//     polluting existing counters, and replays all 5 chunks with 0 calls on a subsequent forced rerun.
func TestHistoricalAnswerUnparsedForcedRerunRecovery(t *testing.T) {
	const day = "2026-05-12"
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	dayBase := time.Date(2026, 5, 12, 9, 0, 0, 0, time.UTC)

	type unitSpec struct {
		id         string
		name       string
		lineText   string
		rawContent string
		passed     int
		wantReSend bool
		addRej     bool
	}
	specs := []unitSpec{
		{
			id:         "orchard-empty-trunc",
			name:       "Orchard Empty Truncated",
			lineText:   "09:00 我: 苹果树冬剪前先给剪刀消毒。",
			rawContent: "",
			passed:     0,
			wantReSend: true,
			addRej:     true,
		},
		{
			id:         "orchard-frag-trunc",
			name:       "Orchard Fragment Truncated",
			lineText:   "09:05 我: 梨树疏果留在六月上旬完成。",
			rawContent: `{"summary":[{"text":"Thin pear clusters in early June`,
			passed:     0,
			wantReSend: true,
			addRej:     true,
		},
		{
			id:         "orchard-type-bad",
			name:       "Orchard Type Mismatch",
			lineText:   "09:10 我: 核桃林灌水前先看土壤湿度计。",
			rawContent: `{"observations":"not-an-array","summary":[]}`,
			passed:     0,
			wantReSend: true,
			addRej:     true,
		},
		{
			id:         "orchard-valid-empty",
			name:       "Orchard Valid Empty",
			lineText:   "09:15 我: 今天果园巡查一切正常。",
			rawContent: `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`,
			passed:     0,
			wantReSend: false,
			addRej:     false,
		},
		{
			id:         "orchard-intact-sibling",
			name:       "Orchard Intact Sibling",
			lineText:   "09:20 我: 温室苗床夜间盖好保温帘。",
			rawContent: `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[{"facet":"workflow","text":"温室苗床夜间盖好保温帘","situation":"温室夜间","choice":"盖好保温帘","domain":"work","confidence":"high","impact":{"moment":"every_turn","action":"夜间拉上保温帘"},"evidence":[{"n":1,"quote":"温室苗床夜间盖好保温帘"}]}]}`,
			passed:     1,
			wantReSend: false,
			addRej:     false,
		},
	}

	kb := &synthBackfillKB{
		day:     day,
		details: map[string]wire.KBDetail{},
		days:    map[string]wire.KBDayResult{},
	}
	for _, sp := range specs {
		e, d := makeSyntheticOrchardChat(sp.id, sp.name, dayBase)
		kb.entries = append(kb.entries, e)
		kb.details["chats/"+sp.id] = d
		kb.days[sp.id+"@"+day] = wire.KBDayResult{
			Day: day,
			Messages: []wire.KBDayMessage{
				{N: 1, Text: sp.lineText},
				{N: 2, Text: "09:30 助手: 好的，已记录。"},
			},
		}
	}

	now := time.Date(2026, 5, 13, 4, 0, 0, 0, time.UTC)
	cfg := Defaults()
	cfg.Mode = "shadow"
	cfg.Language = "zh-Hans"
	cfg.AdmitAllBelowTokens = 0
	cfg.Graph = false
	cfg.ModelShort = "synth-primary"
	cfg.ModelLong = "synth-primary"

	// Hand-write legacy on-disk Done + raw/<key>.json + Rejection records exactly as old code wrote them.
	seedC := &Curator{Src: kb, St: st, Cfg: cfg, Loc: time.UTC, Now: func() time.Time { return now }}
	units, err := seedC.units(context.Background(), day)
	if err != nil {
		t.Fatalf("seed units: %v", err)
	}
	known := seedC.knownEntities(context.Background())
	specByRef := map[string]unitSpec{}
	for _, sp := range specs {
		specByRef["chats/"+sp.id] = sp
	}
	st.Lock()
	relDone, err := st.AcquireDone()
	if err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	for i := range units {
		u := &units[i]
		sp := specByRef[u.Ref]
		dec := triage.Decision{Chat: u.Ref, Tier: triage.TierOwn, Shown: map[int]bool{1: true, 2: true}}
		key := seedC.dailyDoneKey(u, dec, known)
		rawName, err := st.PutRaw(key, []byte(sp.rawContent))
		if err != nil {
			relDone()
			st.Unlock()
			t.Fatal(err)
		}
		st.PutDone(&store.Done{
			Key:     key,
			Step:    "daily",
			Chat:    u.Ref,
			Day:     day,
			At:      "2026-05-12T23:59:00Z",
			Raw:     rawName,
			Prompt:  schema.DailyPrompt,
			Ruleset: schema.Ruleset,
			Tier:    triage.TierOwn,
			Shown:   []int{1, 2},
			Passed:  sp.passed,
			Flagged: 0,
			Reject:  0,
		})
		if sp.addRej {
			st.S.Rejections = append(st.S.Rejections, store.Rejection{
				Key:   key,
				Class: "answer",
				Code:  verify.Schema,
				Claim: "",
				Day:   day,
			})
		}
	}
	if err := st.Save(); err != nil {
		relDone()
		st.Unlock()
		t.Fatal(err)
	}
	relDone()
	st.Unlock()

	var mu sync.Mutex
	var calledChats []string
	rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(dir, now), Now: func() time.Time { return now }}
	hub := makeUnreadableHub(rt, func(step, userText string, _ []string) (unreadableReplyMode, string) {
		if step == "daily" {
			var in schema.DailyInput
			_ = json.Unmarshal([]byte(userText), &in)
			mu.Lock()
			calledChats = append(calledChats, in.Chat)
			mu.Unlock()
		}
		return "", `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`
	})

	c := &Curator{
		Src:     kb,
		Model:   hub,
		St:      st,
		Cfg:     cfg,
		Loc:     time.UTC,
		Now:     func() time.Time { return now },
		Workers: 4,
	}

	// 1. Normal daily run (NOT forced): must make 0 model calls and perform 0 history raw-scan requeues.
	normalRun, err := c.RunDaily(context.Background(), day, false)
	if err != nil {
		t.Fatalf("normal RunDaily: %v", err)
	}
	mu.Lock()
	normalCalls := slices.Clone(calledChats)
	calledChats = nil
	mu.Unlock()
	if len(normalCalls) != 0 {
		t.Fatalf("normal RunDaily unexpectedly called model for %v, want 0 calls", normalCalls)
	}
	if normalRun.Counts["digest_unchanged"] != 5 || normalRun.Counts["digested"] != 0 ||
		normalRun.Counts["digest_unparsed_requeued"] != 0 || normalRun.Counts["digest_raw_missing"] != 0 {
		t.Fatalf("normal RunDaily counts = %v, want unchanged=5 digested=0 unparsed_requeued=0 raw_missing=0", normalRun.Counts)
	}
	if len(st.S.Rejections) != 3 {
		t.Fatalf("normal RunDaily altered rejections: got %d, want 3", len(st.S.Rejections))
	}

	// 2. Forced rerun: must re-send ONLY the 3 unparseable chunks and replay valid-empty + intact sibling with 0 calls.
	if _, err := c.QueueRerun(day, day, "2026-05-13", true); err != nil {
		t.Fatalf("QueueRerun force: %v", err)
	}
	forcedRun, err := c.RunDaily(context.Background(), day, false)
	if err != nil {
		t.Fatalf("forced RunDaily: %v", err)
	}
	mu.Lock()
	forcedCalls := slices.Clone(calledChats)
	calledChats = nil
	mu.Unlock()
	slices.Sort(forcedCalls)
	wantCalls := []string{"chats/orchard-empty-trunc", "chats/orchard-frag-trunc", "chats/orchard-type-bad"}
	if !slices.Equal(forcedCalls, wantCalls) {
		t.Fatalf("forced rerun called %v, want %v", forcedCalls, wantCalls)
	}
	if forcedRun.Counts["digest_unparsed_requeued"] != 3 {
		t.Fatalf("digest_unparsed_requeued = %d, want 3 (counts=%v)", forcedRun.Counts["digest_unparsed_requeued"], forcedRun.Counts)
	}
	if forcedRun.Counts["digest_replayed"] != 2 || forcedRun.Counts["digested"] != 3 {
		t.Fatalf("forced rerun counts = %v, want digest_replayed=2 digested=3", forcedRun.Counts)
	}
	if forcedRun.Counts["digest_raw_missing"] != 0 || forcedRun.Counts["daily_refused"] != 0 ||
		forcedRun.Counts["daily_refused_skipped"] != 0 || forcedRun.Counts["answer_unparsed"] != 0 {
		t.Fatalf("forced rerun polluted existing counters: %v", forcedRun.Counts)
	}
	for _, r := range st.S.Rejections {
		if r.Class == "answer" && r.Code == verify.Schema && r.Day == day {
			t.Fatalf("stale historical answer/schema rejection was not cleared on recovery: %+v", r)
		}
	}

	// 3. Second forced rerun after recovery: all 5 units now replay cleanly with 0 model calls.
	if _, err := c.QueueRerun(day, day, "2026-05-14", true); err != nil {
		t.Fatalf("second QueueRerun force: %v", err)
	}
	secondRun, err := c.RunDaily(context.Background(), day, false)
	if err != nil {
		t.Fatalf("second forced RunDaily: %v", err)
	}
	mu.Lock()
	secondCalls := slices.Clone(calledChats)
	mu.Unlock()
	if len(secondCalls) != 0 || secondRun.Counts["digest_replayed"] != 5 || secondRun.Counts["digest_unparsed_requeued"] != 0 {
		t.Fatalf("second forced rerun: calls=%v counts=%v, want 0 calls and digest_replayed=5", secondCalls, secondRun.Counts)
	}
}

// TestHistoricalUnparsedForcedRerunRespectsForget verifies that forgotten units (whether scrubbed by
// Forget + absent from KB, carrying an active ForgottenSources marker with deleted/unparsed raw, or
// listed in BlockChats) are never re-sent to the model or resurrected during a forced rerun.
func TestHistoricalUnparsedForcedRerunRespectsForget(t *testing.T) {
	const day = "2026-05-13"
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	dayBase := time.Date(2026, 5, 13, 9, 0, 0, 0, time.UTC)

	eBerry, dBerry := makeSyntheticOrchardChat("berry-01", "Berry Patch", dayBase)
	ePlum, dPlum := makeSyntheticOrchardChat("plum-01", "Plum Terrace", dayBase)
	eCedar, dCedar := makeSyntheticOrchardChat("cedar-01", "Cedar Shed", dayBase)
	eApple, dApple := makeSyntheticOrchardChat("apple-01", "Apple Grove", dayBase)

	kb := &synthBackfillKB{
		day:     day,
		entries: []wire.KBEntry{eBerry, ePlum, eCedar, eApple},
		details: map[string]wire.KBDetail{
			"chats/berry-01": dBerry,
			"chats/plum-01":  dPlum,
			"chats/cedar-01": dCedar,
			"chats/apple-01": dApple,
		},
		days: map[string]wire.KBDayResult{
			"berry-01@" + day: {Day: day, Messages: []wire.KBDayMessage{{N: 1, Text: "09:00 我: 蓝莓灌木秋季加松针。"}, {N: 2, Text: "09:01 助手: 收到。"}}},
			"plum-01@" + day:  {Day: day, Messages: []wire.KBDayMessage{{N: 1, Text: "09:05 我: 李子园支架在雨季前加固。"}, {N: 2, Text: "09:06 助手: 收到。"}}},
			"cedar-01@" + day: {Day: day, Messages: []wire.KBDayMessage{{N: 1, Text: "09:10 我: 雪松工具棚通风口定期清灰。"}, {N: 2, Text: "09:11 助手: 收到。"}}},
			"apple-01@" + day: {Day: day, Messages: []wire.KBDayMessage{{N: 1, Text: "09:15 我: 苹果树春季补施堆肥。"}, {N: 2, Text: "09:16 助手: 收到。"}}},
		},
	}

	now := time.Date(2026, 5, 14, 4, 0, 0, 0, time.UTC)
	cfg := Defaults()
	cfg.Mode = "shadow"
	cfg.Language = "zh-Hans"
	cfg.AdmitAllBelowTokens = 0
	cfg.Graph = false
	cfg.BlockChats = []string{"cedar-01"}
	cfg.ModelShort = "synth-primary"
	cfg.ModelLong = "synth-primary"

	seedC := &Curator{Src: kb, St: st, Cfg: cfg, Loc: time.UTC, Now: func() time.Time { return now }}
	units, err := seedC.units(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	known := seedC.knownEntities(context.Background())

	var plumRawPath string
	st.Lock()
	relDone, err := st.AcquireDone()
	if err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	for i := range units {
		u := &units[i]
		dec := triage.Decision{Chat: u.Ref, Tier: triage.TierOwn, Shown: map[int]bool{1: true, 2: true}}
		key := seedC.dailyDoneKey(u, dec, known)
		rawName, err := st.PutRaw(key, []byte(`{"summary":[{"text":"Truncated`))
		if err != nil {
			relDone()
			st.Unlock()
			t.Fatal(err)
		}
		if u.Ref == "chats/plum-01" {
			plumRawPath = filepath.Join(dir, "raw", filepath.Base(rawName))
		}
		st.PutDone(&store.Done{
			Key:     key,
			Step:    "daily",
			Chat:    u.Ref,
			Day:     day,
			At:      "2026-05-13T23:59:00Z",
			Raw:     rawName,
			Prompt:  schema.DailyPrompt,
			Ruleset: schema.Ruleset,
			Tier:    triage.TierOwn,
			Shown:   []int{1, 2},
		})
	}
	if err := st.Save(); err != nil {
		relDone()
		st.Unlock()
		t.Fatal(err)
	}
	relDone()
	st.Unlock()

	// 1. Forget "berry" through Forget() and remove from KB (normal kb.forgotten flow).
	if _, err := seedC.Forget("berry"); err != nil {
		t.Fatalf("Forget(berry): %v", err)
	}
	kb.entries = []wire.KBEntry{ePlum, eCedar, eApple}
	delete(kb.details, "chats/berry-01")
	delete(kb.days, "berry-01@"+day)

	// 2. Mark "plum" as forgotten via active ForgottenSources marker and delete its raw file while KB still returns it.
	if err := os.Remove(plumRawPath); err != nil {
		t.Fatalf("remove plum raw: %v", err)
	}
	st.Lock()
	st.S.ForgetEpoch++
	st.S.ForgottenSources = map[string]uint64{"plum": st.S.ForgetEpoch}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatal(err)
	}
	st.Unlock()

	var mu sync.Mutex
	var calledChats []string
	rt := &model.Route{Short: "synth-primary", Long: "synth-primary", Stats: model.OpenStats(dir, now), Now: func() time.Time { return now }}
	hub := makeUnreadableHub(rt, func(step, userText string, _ []string) (unreadableReplyMode, string) {
		if step == "daily" {
			var in schema.DailyInput
			_ = json.Unmarshal([]byte(userText), &in)
			mu.Lock()
			calledChats = append(calledChats, in.Chat)
			mu.Unlock()
		}
		return "", `{"summary":[],"facts":[],"mentions":[],"assertions":[],"observations":[]}`
	})

	c := &Curator{
		Src:     kb,
		Model:   hub,
		St:      st,
		Cfg:     cfg,
		Loc:     time.UTC,
		Now:     func() time.Time { return now },
		Workers: 2,
	}
	if _, err := c.QueueRerun(day, day, "2026-05-14", true); err != nil {
		t.Fatalf("QueueRerun force: %v", err)
	}
	run, err := c.RunDaily(context.Background(), day, false)
	if err != nil {
		t.Fatalf("RunDaily: %v", err)
	}
	mu.Lock()
	gotCalls := slices.Clone(calledChats)
	mu.Unlock()
	if !slices.Equal(gotCalls, []string{"chats/apple-01"}) {
		t.Fatalf("forced rerun called %v, want only [chats/apple-01] (forgotten/blocked units must never be re-sent)", gotCalls)
	}
	if run.Counts["digest_unparsed_requeued"] != 1 || run.Counts["digest_raw_missing"] != 0 {
		t.Fatalf("counts = %v, want digest_unparsed_requeued=1 digest_raw_missing=0", run.Counts)
	}
	for _, e := range st.S.Entries {
		if e == nil {
			continue
		}
		for _, ev := range e.Evidence {
			if strings.HasPrefix(ev.Ref, "chats/berry-") || strings.HasPrefix(ev.Ref, "chats/plum-") || strings.HasPrefix(ev.Ref, "chats/cedar-") {
				t.Fatalf("resurrected forgotten/blocked evidence: %+v", ev)
			}
		}
	}
}
