package curate

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/ledger"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// All fixtures in this file are synthetic and generic.

type ruleBackfillTestModel struct {
	calls   int
	efforts []string
	respond func(objects []ruleBackfillObject) (string, error)
}

func (m *ruleBackfillTestModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	m.calls++
	m.efforts = append(m.efforts, r.Effort)
	var in struct {
		Objects []ruleBackfillObject `json:"objects"`
	}
	if err := json.Unmarshal([]byte(r.User), &in); err != nil {
		return model.Response{}, err
	}
	if m.respond != nil {
		text, err := m.respond(in.Objects)
		return model.Response{Text: text}, err
	}
	answer := ruleBackfillAnswer{}
	for _, obj := range in.Objects {
		answer.Items = append(answer.Items, ruleBackfillAnswerItem{
			ObjectID:     obj.ObjectID,
			Situation:    "when checking a synthetic verification gate",
			ScenarioTags: []string{entry.ScenarioVerifyGate, entry.ScenarioReport, "unknown_code"},
			CompactText:  "Check the synthetic evidence and record a verifiable result before closing",
		})
	}
	raw, _ := json.Marshal(answer)
	return model.Response{Text: string(raw)}, nil
}

func writeRuleBackfillFixture(t *testing.T, dir string, entries map[string]*entry.Entry, rules map[string]*ledger.LedgerRule) {
	t.Helper()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	st.Lock()
	for id, e := range entries {
		st.S.Entries[id] = e
	}
	if err := st.Save(); err != nil {
		st.Unlock()
		t.Fatalf("store.Save: %v", err)
	}
	st.Unlock()
	if err := st.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	ls := ledger.NewState()
	for id, r := range rules {
		ls.Rules[id] = r
	}
	if err := ledger.SaveState(dir, ls); err != nil {
		t.Fatalf("ledger.SaveState: %v", err)
	}
}

func syntheticBackfillEntry(id, text string) *entry.Entry {
	return &entry.Entry{
		ID:      id,
		Facet:   entry.Workflow,
		Grain:   entry.Class,
		Type:    "synthetic_procedure",
		Text:    text,
		Status:  entry.Stable,
		Origin:  entry.Behavior,
		Count:   2,
		First:   "2026-12-01",
		Last:    "2026-12-10",
		Updated: "2026-12-10T00:00:00Z",
	}
}

func syntheticBackfillRule(id, text string, status ledger.RuleStatus) *ledger.LedgerRule {
	return &ledger.LedgerRule{
		ID:             id,
		Kind:           ledger.KindRule,
		Scope:          "global",
		Text:           text,
		CompactText:    "short",
		Status:         status,
		Origin:         ledger.OriginExtracted,
		FirstSeen:      "2026-12-01",
		LastEvidenceAt: "2026-12-10",
	}
}

func snapshotDirectoryFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, path)
		if d.IsDir() {
			out[rel+"/"] = nil
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		out[rel] = raw
		return nil
	})
	if err != nil {
		t.Fatalf("walk state dir: %v", err)
	}
	return out
}

func TestRuleBackfillDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	e := syntheticBackfillEntry("e-backfill-dry", "Check the synthetic gate before closing")
	r := syntheticBackfillRule("lr-backfill-dry", "Check the synthetic gate before closing", ledger.StatusProposed)
	writeRuleBackfillFixture(t, dir, map[string]*entry.Entry{e.ID: e}, map[string]*ledger.LedgerRule{r.ID: r})
	before := snapshotDirectoryFiles(t, dir)

	m := &ruleBackfillTestModel{}
	rep, err := RunRuleBackfill(context.Background(), RuleBackfillOptions{
		StateDir: dir, Model: m, DryRun: true, BatchSize: 1,
		Now: func() time.Time { return time.Date(2026, 12, 14, 1, 2, 3, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("RunRuleBackfill: %v", err)
	}
	if rep.Mode != "dry-run" || rep.UpdatedRules != 1 || rep.UpdatedEntries != 1 {
		t.Fatalf("unexpected preview report: %+v", rep)
	}
	if rep.StateBackups != 0 {
		t.Fatalf("dry-run created backups: %+v", rep)
	}
	after := snapshotDirectoryFiles(t, dir)
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("dry-run changed the state directory:\nbefore=%v\nafter=%v", keysOf(before), keysOf(after))
	}
	if m.calls != 2 {
		t.Fatalf("model calls = %d, want 2", m.calls)
	}
	if len(m.efforts) != 2 || m.efforts[0] != "minimal" {
		t.Fatalf("efforts = %v, want minimal", m.efforts)
	}
}

func keysOf(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func TestRuleBackfillApplyRespectsUserEditsAndPersistsEntryContract(t *testing.T) {
	dir := t.TempDir()
	normal := syntheticBackfillRule("lr-backfill-normal", "Verify the synthetic result before reporting it", ledger.StatusProposed)
	locked := syntheticBackfillRule("lr-backfill-locked", "Locked synthetic wording", ledger.StatusActive)
	locked.UserEdited = true
	locked.CompactText = "Locked compact wording"
	locked.Situation = "locked situation"
	locked.Exception = "locked exception"
	e := syntheticBackfillEntry("e-backfill-apply", "Verify the synthetic result before reporting it")
	e.Flags = []string{"durable"}
	evidence := []entry.Evidence{{Source: "S1", Ref: "synthetic/unit/1", Day: "2026-12-10"}}
	e.Evidence = evidence
	userEntry := syntheticBackfillEntry("e-backfill-user-edited", "Original synthetic wording")
	userEntry.User = &entry.UserEdit{Text: "User-edited synthetic wording", At: "2026-12-11"}
	userEntry.Flags = []string{"durable"}
	mapped := syntheticBackfillEntry("e-backfill-mapped", "Already linked synthetic workflow")
	mapped.LedgerRef = normal.ID

	writeRuleBackfillFixture(t, dir,
		map[string]*entry.Entry{e.ID: e, userEntry.ID: userEntry, mapped.ID: mapped},
		map[string]*ledger.LedgerRule{normal.ID: normal, locked.ID: locked})

	m := &ruleBackfillTestModel{}
	rep, err := RunRuleBackfill(context.Background(), RuleBackfillOptions{
		StateDir: dir, Model: m, BatchSize: 2,
		Now: func() time.Time { return time.Date(2026, 12, 14, 2, 3, 4, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("RunRuleBackfill: %v", err)
	}
	if rep.UpdatedRules != 2 || rep.UpdatedEntries != 1 {
		t.Fatalf("update counts = rules %d entries %d, want 2/1; report=%+v", rep.UpdatedRules, rep.UpdatedEntries, rep)
	}
	if rep.SkippedUserEdited != 2 {
		t.Fatalf("SkippedUserEdited = %d, want locked rule and user-edited entry", rep.SkippedUserEdited)
	}
	if rep.SituationsFilled != 2 || rep.ScenarioTagsFilled != 3 || rep.CompactsFilled != 1 {
		t.Fatalf("field counts situation=%d tags=%d compact=%d", rep.SituationsFilled, rep.ScenarioTagsFilled, rep.CompactsFilled)
	}
	if rep.ModelCalls != 2 {
		t.Fatalf("model calls = %d, want 2", rep.ModelCalls)
	}

	ls, err := ledger.LoadState(dir)
	if err != nil {
		t.Fatalf("ledger.LoadState: %v", err)
	}
	gotNormal := ls.Resolve(normal.ID)
	if gotNormal.Situation == "" || len(gotNormal.ScenarioTags) != 2 || gotNormal.CompactText == "short" {
		t.Fatalf("normal rule not enriched: %+v", gotNormal)
	}
	gotLocked := ls.Resolve(locked.ID)
	if gotLocked.Text != "Locked synthetic wording" || gotLocked.CompactText != "Locked compact wording" ||
		gotLocked.Situation != "locked situation" || gotLocked.Exception != "locked exception" {
		t.Fatalf("user-edited protected fields changed: %+v", gotLocked)
	}
	if want := []string{entry.ScenarioVerifyGate, entry.ScenarioReport}; !reflect.DeepEqual(gotLocked.ScenarioTags, want) {
		t.Fatalf("empty tags on user-edited rule were not supplemented: %v", gotLocked.ScenarioTags)
	}

	st, err := store.Load(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatalf("store.Load: %v", err)
	}
	gotEntry := st.Entries[e.ID]
	if gotEntry.Situation == "" {
		t.Fatal("entry situation was not filled")
	}
	if tags := entryScenarioTags(gotEntry.Flags); len(tags) != 2 {
		t.Fatalf("entry scenario flags = %v, want two canonical tags", gotEntry.Flags)
	}
	if !slices.Contains(gotEntry.Flags, "durable") {
		t.Fatalf("unrelated entry flag was removed: %v", gotEntry.Flags)
	}
	gotUserEntry := st.Entries[userEntry.ID]
	if gotUserEntry.Situation != "" || !reflect.DeepEqual(gotUserEntry.Flags, []string{"durable"}) ||
		gotUserEntry.User == nil || gotUserEntry.User.Text != "User-edited synthetic wording" {
		t.Fatalf("user-edited entry changed: %+v", gotUserEntry)
	}
	if gotEntry.Impact.Moment != "report" {
		t.Fatalf("entry moment = %q, want report", gotEntry.Impact.Moment)
	}
	if !reflect.DeepEqual(gotEntry.Evidence, evidence) {
		t.Fatalf("entry evidence changed: %+v", gotEntry.Evidence)
	}
	if st.Entries[mapped.ID].Situation != "" {
		t.Fatal("already-ledger-linked entry should not be backfilled as unmapped")
	}

	matches, err := filepath.Glob(filepath.Join(dir, "state.json"+ruleBackfillBackupSuffix+"*"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("state backup missing: %v %v", matches, err)
	}
	ledgerMatches, _ := filepath.Glob(filepath.Join(dir, ledger.File+ruleBackfillBackupSuffix+"*"))
	if len(ledgerMatches) == 0 {
		t.Fatal("ledger backup missing")
	}
	if _, err := os.Stat(filepath.Join(dir, "backfill-rule-meta-cache.json")); err != nil {
		t.Fatalf("checkpoint cache missing: %v", err)
	}

	// A second pass has no eligible objects and must not call the model again.
	failing := &ruleBackfillTestModel{respond: func(_ []ruleBackfillObject) (string, error) {
		return "", errors.New("model must not be called on settled objects")
	}}
	rep2, err := RunRuleBackfill(context.Background(), RuleBackfillOptions{StateDir: dir, Model: failing})
	if err != nil {
		t.Fatalf("second RunRuleBackfill: %v", err)
	}
	if failing.calls != 0 || rep2.Selected != 0 {
		t.Fatalf("second pass called model: calls=%d selected=%d", failing.calls, rep2.Selected)
	}

	rawReport, _ := json.Marshal(rep)
	for _, forbidden := range []string{"synthetic", normal.ID, locked.ID, e.ID, "locked situation"} {
		if strings.Contains(string(rawReport), forbidden) {
			t.Fatalf("report leaks %q: %s", forbidden, rawReport)
		}
	}
}

func TestRuleBackfillCacheAppliesWithoutModel(t *testing.T) {
	dir := t.TempDir()
	r := syntheticBackfillRule("lr-backfill-cache", "Use the cached synthetic trigger", ledger.StatusProposed)
	writeRuleBackfillFixture(t, dir, nil, map[string]*ledger.LedgerRule{r.ID: r})

	hash := ruleBackfillHash("rule", r.ID, r.Kind, r.Scope, r.Text, r.Exception)
	cache := &ruleBackfillCache{
		Version:       ruleBackfillCacheVersion,
		PromptVersion: ruleBackfillPromptVersion,
		Items: map[string]ruleBackfillCached{
			hash: {
				Done:         true,
				Situation:    "when a cached gate closes",
				ScenarioTags: []string{entry.ScenarioSchedule},
				CompactText:  "Check the cached schedule and record the decision before closing",
			},
		},
	}
	cachePath := filepath.Join(dir, "cache.json")
	if err := saveRuleBackfillCache(cachePath, cache); err != nil {
		t.Fatalf("saveRuleBackfillCache: %v", err)
	}

	rep, err := RunRuleBackfill(context.Background(), RuleBackfillOptions{
		StateDir: dir, CachePath: cachePath, Model: nil,
	})
	if err != nil {
		t.Fatalf("RunRuleBackfill: %v", err)
	}
	if rep.CacheHits != 1 || rep.ModelCalls != 0 || rep.UpdatedRules != 1 {
		t.Fatalf("unexpected cache report: %+v", rep)
	}
	ls, _ := ledger.LoadState(dir)
	got := ls.Resolve(r.ID)
	if got.Situation != "when a cached gate closes" || len(got.ScenarioTags) != 1 {
		t.Fatalf("cached metadata not applied: %+v", got)
	}
}

func TestRuleBackfillBadBatchDoesNotStopLaterBatches(t *testing.T) {
	dir := t.TempDir()
	bad := syntheticBackfillRule("lr-backfill-bad", "Bad batch synthetic rule", ledger.StatusProposed)
	good := syntheticBackfillRule("lr-backfill-good", "Good batch synthetic rule", ledger.StatusProposed)
	writeRuleBackfillFixture(t, dir, nil, map[string]*ledger.LedgerRule{bad.ID: bad, good.ID: good})

	m := &ruleBackfillTestModel{respond: func(objects []ruleBackfillObject) (string, error) {
		if len(objects) == 1 && strings.Contains(objects[0].Text, "Bad batch") {
			return `{"items":[`, nil
		}
		answer := ruleBackfillAnswer{Items: []ruleBackfillAnswerItem{{
			ObjectID:     objects[0].ObjectID,
			Situation:    "when a good synthetic gate closes",
			ScenarioTags: []string{entry.ScenarioVerifyGate},
			CompactText:  "Verify the good synthetic result and record it before closing",
		}}}
		raw, _ := json.Marshal(answer)
		return string(raw), nil
	}}
	rep, err := RunRuleBackfill(context.Background(), RuleBackfillOptions{
		StateDir: dir, Model: m, BatchSize: 1,
	})
	if err != nil {
		t.Fatalf("RunRuleBackfill: %v", err)
	}
	if rep.UnreadableBatches != 1 || rep.UpdatedRules != 1 || rep.FailedObjects != 1 {
		t.Fatalf("unexpected failure-isolation report: %+v", rep)
	}
	ls, _ := ledger.LoadState(dir)
	if ls.Resolve(bad.ID).Situation != "" {
		t.Fatal("bad batch rule was partially applied")
	}
	if ls.Resolve(good.ID).Situation == "" {
		t.Fatal("later batch did not apply")
	}
}

func TestRuleBackfillHashChangesWithKeyText(t *testing.T) {
	a := ruleBackfillHash("rule", "id", "first synthetic text")
	b := ruleBackfillHash("rule", "id", "second synthetic text")
	if a == b {
		t.Fatal("hash did not change when key text changed")
	}
}
