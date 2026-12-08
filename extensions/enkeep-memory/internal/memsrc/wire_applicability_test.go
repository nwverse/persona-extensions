package memsrc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/exitline"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/profile"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func synthWireEntry(id, text, scopeKind, scopeName string, ev []entry.Evidence) *entry.Entry {
	e := &entry.Entry{
		ID:       id,
		Facet:    entry.Workflow,
		Text:     text,
		Status:   entry.Stable,
		Count:    max(1, len(ev)),
		First:    "2026-08-01",
		Last:     "2026-08-10",
		Evidence: ev,
	}
	if scopeKind != "" {
		e.Scopes = []entry.Scope{{Kind: scopeKind, Name: scopeName}}
	}
	return e
}

func TestFoldEntriesForWireDelegatesToSettleFoldForWire(t *testing.T) {
	now := "2026-08-15"
	projEntry := synthWireEntry(
		"e-orchard-irrigate",
		"Irrigate orchard terrace plots before sunrise",
		entry.ScopeProject, "orchard-alpha",
		[]entry.Evidence{{
			Source:    entry.SrcAgent,
			Ref:       "agent/orchard-alpha-01",
			Day:       "2026-08-10",
			Workspace: "orchard-alpha",
			Space:     "botanical",
		}},
	)
	globalEntry := synthWireEntry(
		"e-greenhouse-log",
		"Label every glasshouse tray with cultivar and sowing day",
		entry.ScopeGlobal, "",
		[]entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/profile-01",
			Day:    "2026-08-05",
		}},
	)
	globalEntry.Origin = entry.SelfReport

	unstatedEntry := synthWireEntry(
		"e-bakery-oven",
		"Preheat stone hearth deck for forty minutes before proofing",
		"", "",
		[]entry.Evidence{{
			Source:    entry.SrcAgent,
			Ref:       "agent/bakery-north-02",
			Day:       "2026-08-09",
			Workspace: "bakery-north",
			Space:     "kitchen",
		}},
	)

	opts := WireFoldOptions{Now: now}
	var audit WireApplicabilityAudit

	for _, tc := range []struct {
		name     string
		e        *entry.Entry
		wantMode string
	}{
		{"project_limited", projEntry, settle.WireModeLimited},
		{"self_report_global", globalEntry, settle.WireModeAny},
		{"unstated_with_origin", unstatedEntry, settle.WireModeUnstated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := FoldEntriesForWire(tc.e.ID, []*entry.Entry{tc.e}, opts, &audit)
			if got.NoSend {
				t.Fatalf("unexpected NoSend for %s", tc.name)
			}
			if got.Where == nil || got.Who == nil || got.When == nil {
				t.Fatalf("expected non-nil where/who/when blocks, got %+v", got)
			}
			// Must match direct settle.FoldForWire output using the single shared reader.
			directReading := exitline.ReadingFromEntries(tc.e.ID, []*entry.Entry{tc.e}, settle.ClaimsContext{ID: tc.e.ID})
			wantWire := settle.FoldForWire(directReading, nil, now, false)
			if !reflect.DeepEqual(*got.Where, wantWire.Where) {
				t.Errorf("where mismatch:\n got=%+v\nwant=%+v", *got.Where, wantWire.Where)
			}
			if !reflect.DeepEqual(*got.Who, wantWire.Who) {
				t.Errorf("who mismatch:\n got=%+v\nwant=%+v", *got.Who, wantWire.Who)
			}
			if !reflect.DeepEqual(*got.When, wantWire.When) {
				t.Errorf("when mismatch:\n got=%+v\nwant=%+v", *got.When, wantWire.When)
			}
			if got.Where.Mode != tc.wantMode {
				t.Errorf("where.mode = %q, want %q", got.Where.Mode, tc.wantMode)
			}
			wErrs, whoErrs, whenErrs := ValidateWireTripleForHub(got.Where, got.Who, got.When)
			if len(wErrs) > 0 || len(whoErrs) > 0 || len(whenErrs) > 0 {
				t.Errorf("Hub validation errors: where=%v who=%v when=%v", wErrs, whoErrs, whenErrs)
			}
		})
	}

	if audit.Evaluated != 3 || audit.Attached != 3 || audit.NoSend != 0 || audit.DegradedEntries != 0 {
		t.Errorf("audit summary mismatch: %+v", audit)
	}
}

func TestWireEntryJSONContractAndOmitEmpty(t *testing.T) {
	// 1. Nil applicability blocks must omit where/who/when completely.
	plain := Entry{ID: "e-plain-01", Text: "Dry lavender stems in shaded shed", Status: "active"}
	plainRaw, err := json.Marshal(plain)
	if err != nil {
		t.Fatalf("marshal plain entry: %v", err)
	}
	var plainMap map[string]any
	if err := json.Unmarshal(plainRaw, &plainMap); err != nil {
		t.Fatalf("unmarshal plain entry: %v", err)
	}
	for _, k := range []string{"where", "who", "when"} {
		if _, ok := plainMap[k]; ok {
			t.Errorf("plain entry JSON must omit %q: %s", k, string(plainRaw))
		}
	}

	// 2. Populated applicability triple must match the Hub schema JSON field names.
	full := Entry{
		ID:     "e-full-01",
		Text:   "Inspect cellar barrels on Monday mornings",
		Status: "active",
		Where: &settle.WireWhere{
			Mode:       settle.WireModeLimited,
			Places:     []settle.WirePlace{{Kind: settle.WirePlaceProject, ID: "orchard-alpha", Name: "Orchard Alpha"}},
			Excluded:   []settle.WirePlace{{Kind: settle.WirePlaceSpace, ID: "botanical"}},
			Reincluded: []settle.WirePlace{{Kind: settle.WirePlaceProject, ID: "orchard-alpha"}},
		},
		Who: &settle.WireWho{
			Mode:      settle.WireModeLimited,
			Executors: []string{"main", "worker"},
		},
		When: &settle.WireWhen{
			Mode:  settle.WireModeLimited,
			Start: "2026-08-01",
			End: &settle.WireWhenEnd{
				Date:  "2026-12-31",
				Event: "todo_closed",
				Ref:   "todo-harvest-7",
				Label: "Close autumn harvest",
			},
		},
	}
	fullRaw, err := json.Marshal(full)
	if err != nil {
		t.Fatalf("marshal full entry: %v", err)
	}
	var fullMap map[string]any
	if err := json.Unmarshal(fullRaw, &fullMap); err != nil {
		t.Fatalf("unmarshal full entry: %v", err)
	}
	whereObj := fullMap["where"].(map[string]any)
	for _, k := range []string{"mode", "places", "excluded", "reincluded"} {
		if _, ok := whereObj[k]; !ok {
			t.Errorf("where missing %q: %s", k, string(fullRaw))
		}
	}
	place0 := whereObj["places"].([]any)[0].(map[string]any)
	for _, k := range []string{"kind", "id", "name"} {
		if _, ok := place0[k]; !ok {
			t.Errorf("where.places[0] missing %q: %s", k, string(fullRaw))
		}
	}
	whoObj := fullMap["who"].(map[string]any)
	if whoObj["mode"] != "limited" || len(whoObj["executors"].([]any)) != 2 {
		t.Errorf("unexpected who JSON: %s", string(fullRaw))
	}
	whenObj := fullMap["when"].(map[string]any)
	endObj := whenObj["end"].(map[string]any)
	if whenObj["mode"] != "limited" || whenObj["start"] != "2026-08-01" ||
		endObj["date"] != "2026-12-31" || endObj["event"] != "todo_closed" ||
		endObj["ref"] != "todo-harvest-7" || endObj["label"] != "Close autumn harvest" {
		t.Errorf("unexpected when JSON: %s", string(fullRaw))
	}
}

func TestFoldReadingForWireNoSend(t *testing.T) {
	now := "2026-08-15"
	var audit WireApplicabilityAudit

	// 1. Empty reading produces NoSend.
	resEmpty := FoldReadingForWire(settle.ClaimsReading{ID: "synth-empty"}, nil, WireFoldOptions{Now: now}, &audit)
	if !resEmpty.NoSend {
		t.Fatalf("expected NoSend for empty reading, got %+v", resEmpty)
	}
	if resEmpty.Where != nil || resEmpty.Who != nil || resEmpty.When != nil {
		t.Errorf("NoSend result must leave wire blocks nil: %+v", resEmpty)
	}

	// 2. Live entry with all places excluded by user correction produces NoSend.
	e := synthWireEntry(
		"e-orchard-excluded-all",
		"Prune winter dormant pear branches in late January",
		entry.ScopeProject, "orchard-alpha",
		[]entry.Evidence{{
			Source:    entry.SrcAgent,
			Ref:       "agent/orchard-alpha-02",
			Day:       "2026-08-10",
			Workspace: "orchard-alpha",
			Space:     "botanical",
		}},
	)
	excludeAll := []settle.ClaimsCorrection{{
		Event: settle.ApplicabilityCorrection{
			ID:         "corr-exclude-all",
			At:         "2026-08-12",
			Type:       settle.ApplicabilityNotHere,
			Dimension:  settle.CorrectionDimensionPlace,
			All:        true,
			DirectUser: true,
		},
	}}
	resExcl := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{
		Now:         now,
		BaseContext: settle.ClaimsContext{Corrections: excludeAll},
	}, &audit)
	if !resExcl.NoSend {
		t.Fatalf("expected NoSend when every group is excluded everywhere, got %+v", resExcl)
	}
	if resExcl.Where != nil || resExcl.Who != nil || resExcl.When != nil {
		t.Errorf("NoSend result must leave wire blocks nil: %+v", resExcl)
	}

	if audit.Evaluated != 2 || audit.NoSend != 2 || audit.Attached != 0 {
		t.Errorf("audit counts = %+v, want Evaluated=2 NoSend=2 Attached=0", audit)
	}
}

func TestFoldReadingForWireReincludedFlag(t *testing.T) {
	now := "2026-08-15"
	e := synthWireEntry(
		"e-botanical-reinclude",
		"Measure potting soil moisture before misting seedlings",
		entry.ScopeGlobal, "",
		[]entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/botanical-01",
			Day:    "2026-08-01",
		}},
	)
	e.Origin = entry.SelfReport

	cs := []settle.ClaimsCorrection{
		{
			Event: settle.ApplicabilityCorrection{
				ID:         "corr-excl-space",
				At:         "2026-08-05",
				Type:       settle.ApplicabilityNotHere,
				Dimension:  settle.CorrectionDimensionPlace,
				Place:      &settle.Place{System: settle.SystemPersona, Space: "botanical"},
				DirectUser: true,
			},
		},
		{
			Event: settle.ApplicabilityCorrection{
				ID:         "corr-reinc-proj",
				At:         "2026-08-08",
				Type:       settle.ApplicabilityHereToo,
				Dimension:  settle.CorrectionDimensionPlace,
				Place:      &settle.Place{System: settle.SystemPersona, Space: "botanical", Project: "orchard-alpha"},
				DirectUser: true,
			},
		},
	}

	var auditOff, auditOn WireApplicabilityAudit
	resOff := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{
		Now:           now,
		HubReincluded: false,
		BaseContext:   settle.ClaimsContext{Corrections: cs},
	}, &auditOff)
	if resOff.NoSend || resOff.Where == nil {
		t.Fatalf("expected attached wire block with HubReincluded=false, got %+v", resOff)
	}
	if len(resOff.Where.Reincluded) != 0 {
		t.Errorf("HubReincluded=false must not emit reincluded: %+v", resOff.Where.Reincluded)
	}
	if auditOff.Inexact[settle.FoldInexactExclusionDrop] == 0 {
		t.Errorf("HubReincluded=false must count %s, got %+v", settle.FoldInexactExclusionDrop, auditOff.Inexact)
	}

	resOn := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{
		Now:           now,
		HubReincluded: true,
		BaseContext:   settle.ClaimsContext{Corrections: cs},
	}, &auditOn)
	if resOn.NoSend || resOn.Where == nil {
		t.Fatalf("expected attached wire block with HubReincluded=true, got %+v", resOn)
	}
	if len(resOn.Where.Excluded) != 1 || resOn.Where.Excluded[0].ID != "botanical" {
		t.Errorf("HubReincluded=true excluded = %+v, want [space:botanical]", resOn.Where.Excluded)
	}
	if len(resOn.Where.Reincluded) != 1 || resOn.Where.Reincluded[0].ID != "orchard-alpha" {
		t.Errorf("HubReincluded=true reincluded = %+v, want [project:orchard-alpha]", resOn.Where.Reincluded)
	}
	if wErrs, whoErrs, whenErrs := ValidateWireTripleForHub(resOn.Where, resOn.Who, resOn.When); len(wErrs) > 0 || len(whoErrs) > 0 || len(whenErrs) > 0 {
		t.Errorf("Hub validation errors: where=%v who=%v when=%v", wErrs, whoErrs, whenErrs)
	}
}

func TestWireBoundaryPerDimensionDegradation(t *testing.T) {
	now := "2026-08-15"

	t.Run("user_exclusions_over_32_degrades_where_only_and_preserves_who_when", func(t *testing.T) {
		e := synthWireEntry(
			"e-orchard-many-excl",
			"Check irrigation valves before dawn during harvest window",
			entry.ScopeGlobal, "",
			[]entry.Evidence{{
				Source: entry.SrcAbout,
				Ref:    "about/orchard-01",
				Day:    "2026-08-01",
			}},
		)
		e.Origin = entry.SelfReport
		e.Vt = &entry.ValidTime{F: "2026-08-01", T: "2026-10-01"}

		// Build 33 user-grade place exclusions so FoldForWire records FoldViolationUserExclusions
		// and returns >32 exclusions.
		cs := make([]settle.ClaimsCorrection, 0, 33)
		for i := 0; i < 33; i++ {
			cs = append(cs, settle.ClaimsCorrection{
				Event: settle.ApplicabilityCorrection{
					ID:         fmt.Sprintf("corr-excl-%02d", i),
					At:         "2026-08-05",
					Type:       settle.ApplicabilityNotHere,
					Dimension:  settle.CorrectionDimensionPlace,
					Place:      &settle.Place{System: settle.SystemPersona, Project: fmt.Sprintf("plot-%02d", i)},
					DirectUser: true,
				},
			})
		}

		var audit WireApplicabilityAudit
		res := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{
			Now:         now,
			BaseContext: settle.ClaimsContext{Corrections: cs},
		}, &audit)
		if res.NoSend || !res.Degraded {
			t.Fatalf("expected degraded attached result, got %+v", res)
		}
		// where must be degraded whole to explicit unstated (not nil, not truncated).
		if res.Where == nil || res.Where.Mode != settle.WireModeUnstated ||
			len(res.Where.Places) != 0 || len(res.Where.Excluded) != 0 || len(res.Where.Reincluded) != 0 {
			t.Errorf("where must degrade whole to explicit unstated, got %+v", res.Where)
		}
		// Valid who and when remain untouched.
		if res.Who == nil {
			t.Fatalf("who must remain non-nil")
		}
		if res.When == nil || res.When.Mode != settle.WireModeLimited || res.When.Start != "2026-08-01" ||
			res.When.End == nil || res.When.End.Date != "2026-10-01" {
			t.Errorf("valid when must be preserved untouched, got %+v", res.When)
		}
		// Degraded output must pass Hub validation with zero errors.
		if wErrs, whoErrs, whenErrs := ValidateWireTripleForHub(res.Where, res.Who, res.When); len(wErrs) > 0 || len(whoErrs) > 0 || len(whenErrs) > 0 {
			t.Errorf("degraded triple must pass Hub validation, got where=%v who=%v when=%v", wErrs, whoErrs, whenErrs)
		}
		if audit.DegradedEntries != 1 || audit.DegradedReasons[WireDegradeExcludedOver32] != 1 {
			t.Errorf("expected DegradedEntries=1 and excluded_over_32=1, got %+v", audit)
		}
		if audit.Violations[settle.FoldViolationUserExclusions] != 1 {
			t.Errorf("expected FoldViolationUserExclusions=1, got %+v", audit.Violations)
		}
	})

	t.Run("invalid_place_id_slash_and_non_ascii_degrade_where_only", func(t *testing.T) {
		// Unlocated task ref containing '/' (e.g., "agent/terrace-9") and non-ASCII/spaced project name.
		eSlash := synthWireEntry(
			"e-slash-task",
			"Check skylight latch in upper conservatory",
			"", "",
			[]entry.Evidence{{
				Source: entry.SrcAgent,
				Ref:    "agent/terrace-9",
				Day:    "2026-08-10",
			}},
		)
		eSlash.Vt = &entry.ValidTime{F: "2026-08-01", T: "2026-09-30"}

		eCJK := synthWireEntry(
			"e-cjk-project",
			"Rotate glazed clay pots in north nursery",
			entry.ScopeProject, "果园 北区",
			[]entry.Evidence{{
				Source:    entry.SrcAgent,
				Ref:       "agent/nursery-1",
				Day:       "2026-08-10",
				Workspace: "果园 北区",
				Space:     "botanical",
			}},
		)
		eCJK.Vt = &entry.ValidTime{F: "2026-08-01", T: "2026-09-30"}

		eClean := synthWireEntry(
			"e-clean-plot",
			"Record rainwater barrel depth every evening",
			entry.ScopeProject, "orchard-alpha",
			[]entry.Evidence{{
				Source:    entry.SrcAgent,
				Ref:       "agent/orchard-alpha-05",
				Day:       "2026-08-10",
				Workspace: "orchard-alpha",
				Space:     "botanical",
			}},
		)

		var audit WireApplicabilityAudit
		for _, bad := range []*entry.Entry{eSlash, eCJK} {
			res := FoldEntriesForWire(bad.ID, []*entry.Entry{bad}, WireFoldOptions{Now: now}, &audit)
			if res.NoSend || !res.Degraded {
				t.Fatalf("%s: expected degraded attached result, got %+v", bad.ID, res)
			}
			if res.Where == nil || res.Where.Mode != settle.WireModeUnstated || len(res.Where.Places) != 0 {
				t.Errorf("%s: where must degrade whole to explicit unstated, got %+v", bad.ID, res.Where)
			}
			// Sibling valid when block must survive degradation intact.
			if res.When == nil || res.When.Mode != settle.WireModeLimited || res.When.End == nil || res.When.End.Date != "2026-09-30" {
				t.Errorf("%s: valid when block must survive where degradation, got %+v", bad.ID, res.When)
			}
			if wErrs, whoErrs, whenErrs := ValidateWireTripleForHub(res.Where, res.Who, res.When); len(wErrs) > 0 || len(whoErrs) > 0 || len(whenErrs) > 0 {
				t.Errorf("%s: degraded output failed Hub validation: where=%v who=%v when=%v", bad.ID, wErrs, whoErrs, whenErrs)
			}
		}

		resClean := FoldEntriesForWire(eClean.ID, []*entry.Entry{eClean}, WireFoldOptions{Now: now}, &audit)
		if resClean.Degraded || resClean.Where == nil || resClean.Where.Mode != settle.WireModeLimited {
			t.Fatalf("clean entry should not degrade, got %+v", resClean)
		}

		// Audit must expose exact degraded share: 2 degraded out of 3 evaluated.
		if audit.Evaluated != 3 || audit.Attached != 3 || audit.DegradedEntries != 2 {
			t.Fatalf("audit counts = %+v, want Evaluated=3 Attached=3 DegradedEntries=2", audit)
		}
		if audit.DegradedReasons[WireDegradeInvalidPlaceID] != 2 {
			t.Errorf("invalid_place_id count = %d, want 2 (full=%+v)", audit.DegradedReasons[WireDegradeInvalidPlaceID], audit.DegradedReasons)
		}
		if math.Abs(audit.DegradedRatio()-(2.0/3.0)) > 1e-9 {
			t.Errorf("DegradedRatio = %f, want 2/3", audit.DegradedRatio())
		}
	})

	t.Run("who_and_when_bounds_degrade_independently_of_valid_where", func(t *testing.T) {
		// Direct validator check for all three independent dimensions.
		validWhere := &settle.WireWhere{
			Mode:   settle.WireModeLimited,
			Places: []settle.WirePlace{{Kind: settle.WirePlaceProject, ID: "orchard-alpha", Name: "Orchard Alpha"}},
		}
		badWho := &settle.WireWho{Mode: settle.WireModeLimited, Executors: []string{"unknown_actor"}}
		badWhen := &settle.WireWhen{
			Mode:  settle.WireModeLimited,
			Start: "2026-02-30",
			End:   &settle.WireWhenEnd{},
		}
		wErrs, whoErrs, whenErrs := ValidateWireTripleForHub(validWhere, badWho, badWhen)
		if len(wErrs) != 0 {
			t.Errorf("valid where should produce 0 errors, got %v", wErrs)
		}
		if !slices.Equal(whoErrs, []string{WireDegradeWhoBounds}) {
			t.Errorf("whoErrs = %v, want [%s]", whoErrs, WireDegradeWhoBounds)
		}
		if !slices.Equal(whenErrs, []string{WireDegradeWhenBounds}) {
			t.Errorf("whenErrs = %v, want [%s]", whenErrs, WireDegradeWhenBounds)
		}

		// When a reading carries an over-128-rune todo ref, only when degrades to unstated while where stays limited.
		longTodoRef := strings.Repeat("b", 130)
		eLongWhen := synthWireEntry(
			"e-long-todo-ref",
			"Maintain greenhouse shade cloth until canopy repair finishes",
			entry.ScopeProject, "orchard-alpha",
			[]entry.Evidence{{
				Source:    entry.SrcAgent,
				Ref:       "agent/orchard-alpha-09",
				Day:       "2026-08-10",
				Workspace: "orchard-alpha",
				Space:     "botanical",
			}},
		)
		reading := exitline.ReadingFromEntries(eLongWhen.ID, []*entry.Entry{eLongWhen}, settle.ClaimsContext{ID: eLongWhen.ID})
		reading.Groups[0].App.Time.Value = settle.TriLimited
		reading.Groups[0].App.Time.TodoEnd = &settle.TodoEndRef{TodoID: longTodoRef}

		var audit WireApplicabilityAudit
		res := FoldReadingForWire(reading, nil, WireFoldOptions{Now: now}, &audit)
		if res.NoSend || !res.Degraded {
			t.Fatalf("expected degraded attached result, got %+v", res)
		}
		if res.Where == nil || res.Where.Mode != settle.WireModeLimited {
			t.Errorf("valid where must stay limited when only when degrades, got %+v", res.Where)
		}
		if res.When == nil || res.When.Mode != settle.WireModeUnstated || res.When.End != nil || res.When.Start != "" {
			t.Errorf("over-bound when must degrade whole to explicit unstated, got %+v", res.When)
		}
		if audit.DegradedReasons[WireDegradeWhenBounds] != 1 || audit.DegradedEntries != 1 {
			t.Errorf("expected when_bounds=1 DegradedEntries=1, got %+v", audit)
		}
	})
}

func TestFoldEntriesForWireAuditCounts(t *testing.T) {
	now := "2026-08-15"

	t.Run("system_mapping_mismatch_falls_back_to_unstated", func(t *testing.T) {
		e := synthWireEntry(
			"e-orchard-map-check",
			"Check irrigation valve pressure before opening north gate",
			entry.ScopeProject, "orchard-alpha",
			[]entry.Evidence{{
				Source:    entry.SrcAgent,
				Ref:       "agent/orchard-alpha-03",
				Day:       "2026-08-10",
				Workspace: "orchard-alpha",
				Space:     "botanical",
			}},
		)
		var audit WireApplicabilityAudit
		res := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{
			Now:                 now,
			ExpectedHubSystemID: "other-hub-system",
		}, &audit)
		if res.NoSend || !res.Degraded || res.Where == nil {
			t.Fatalf("expected degraded fallback unstated where, got %+v", res)
		}
		if res.Where.Mode != settle.WireModeUnstated || len(res.Where.Places) != 0 || len(res.Where.Excluded) != 0 {
			t.Errorf("mismatched system id must degrade where to bare unstated, got %+v", res.Where)
		}
		if audit.SystemMappingMismatch != 1 || audit.DegradedEntries != 1 || audit.DegradedReasons[WireDegradeSystemMapping] != 1 {
			t.Errorf("audit mismatch: %+v", audit)
		}

		// Matching system id preserves the folded limited block without counting mismatch.
		var auditOK WireApplicabilityAudit
		resOK := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{
			Now:                 now,
			ExpectedHubSystemID: settle.HubSystemPersona,
		}, &auditOK)
		if resOK.Degraded || resOK.Where == nil || resOK.Where.Mode != settle.WireModeLimited {
			t.Errorf("matching system id should keep limited mode, got %+v", resOK)
		}
		if auditOK.SystemMappingMismatch != 0 || auditOK.DegradedEntries != 0 {
			t.Errorf("auditOK mismatch: %+v", auditOK)
		}
	})

	t.Run("groups_over_16_and_unreadable_claims", func(t *testing.T) {
		ev := []entry.Evidence{{
			Source:    entry.SrcAgent,
			Ref:       "agent/orchard-alpha-10",
			Day:       "2026-08-10",
			Workspace: "orchard-alpha",
			Space:     "botanical",
		}}
		makeClaimsWithN := func(n int) *entry.Claims {
			c := entry.NewClaims()
			for i := 0; i < n; i++ {
				obs, err := entry.NewClaimObs(
					entry.ClaimKey{
						Sc: []entry.ClaimScope{{K: entry.ScopeProject, N: fmt.Sprintf("plot-%02d", i)}},
						Ss: entry.ClaimStated,
					},
					"", "",
					fmt.Sprintf("agent/plot-%02d", i),
					"2026-08-10",
					false,
					[]entry.ClaimCoord{{S: entry.SrcAgent, RK: "agent", Ws: fmt.Sprintf("plot-%02d", i)}},
				)
				if err != nil {
					t.Fatalf("NewClaimObs(%d): %v", i, err)
				}
				if err := c.Apply(obs); err != nil {
					t.Fatalf("Apply(%d): %v", i, err)
				}
			}
			c.SetSeen(ev)
			return c
		}

		// 16 groups: within threshold.
		e16 := synthWireEntry("e-16-groups", "Harvest early plums from terrace rows", entry.ScopeProject, "orchard-alpha", ev)
		e16.Claims = makeClaimsWithN(16)
		var audit16 WireApplicabilityAudit
		FoldEntriesForWire(e16.ID, []*entry.Entry{e16}, WireFoldOptions{Now: now}, &audit16)
		if audit16.GroupsOver16 != 0 || audit16.TotalUnreadable() != 0 {
			t.Errorf("16 valid groups should not warn: %+v", audit16)
		}

		// 17 groups: counted under GroupsOver16.
		e17 := synthWireEntry("e-17-groups", "Harvest late pears from terrace rows", entry.ScopeProject, "orchard-alpha", ev)
		e17.Claims = makeClaimsWithN(17)
		var audit17 WireApplicabilityAudit
		FoldEntriesForWire(e17.ID, []*entry.Entry{e17}, WireFoldOptions{Now: now}, &audit17)
		if audit17.GroupsOver16 != 1 || audit17.TotalUnreadable() != 0 {
			t.Errorf("17 valid groups should count GroupsOver16=1 only: %+v", audit17)
		}

		// Version mismatch.
		eVer := synthWireEntry("e-ver-mismatch", "Check kiln vents before firing glaze batch", entry.ScopeProject, "orchard-alpha", ev)
		eVer.Claims = makeClaimsWithN(1)
		eVer.Claims.V = entry.ClaimsVersion + 1

		// Seen digest mismatch.
		eSeen := synthWireEntry("e-seen-mismatch", "Sweep sawdust from carpentry bench nightly", entry.ScopeProject, "orchard-alpha", ev)
		eSeen.Claims = makeClaimsWithN(1)
		eSeen.Claims.Seen = "e1-0000000000000000"

		// Rejected sighting.
		eRej := synthWireEntry("e-key-rejected", "Store cedar shingles dry under roof eaves", entry.ScopeProject, "orchard-alpha", ev)
		eRej.Claims = makeClaimsWithN(1)
		eRej.Claims.Reject()

		// Corrupt groups (out-of-order group ids).
		eCorrupt := synthWireEntry("e-groups-corrupt", "Rotate seed jars to shaded north shelf", entry.ScopeProject, "orchard-alpha", ev)
		eCorrupt.Claims = makeClaimsWithN(2)
		eCorrupt.Claims.G[0], eCorrupt.Claims.G[1] = eCorrupt.Claims.G[1], eCorrupt.Claims.G[0]

		var auditBad WireApplicabilityAudit
		for _, bad := range []*entry.Entry{eVer, eSeen, eRej, eCorrupt} {
			FoldEntriesForWire(bad.ID, []*entry.Entry{bad}, WireFoldOptions{Now: now}, &auditBad)
		}
		for _, wantReason := range []string{
			entry.ClaimsUnreadableVersion,
			entry.ClaimsUnreadableSeen,
			entry.ClaimsUnreadableRejected,
			entry.ClaimsUnreadableGroups,
		} {
			if auditBad.UnreadableClaims[wantReason] != 1 {
				t.Errorf("UnreadableClaims[%q] = %d, want 1 (full=%+v)", wantReason, auditBad.UnreadableClaims[wantReason], auditBad.UnreadableClaims)
			}
		}
		if auditBad.UnreadableClaims[entry.ClaimsUnreadableAbsent] != 0 {
			t.Errorf("absent claims must not be counted as unreadable: %+v", auditBad.UnreadableClaims)
		}
	})

	t.Run("external_system_inner_inexact_reason", func(t *testing.T) {
		e := synthWireEntry(
			"e-legacy-bench",
			"Export botanical index archive in tab-separated tables",
			entry.ScopeProject, "legacy-greenhouse",
			[]entry.Evidence{{
				Source:    "legacy-platform",
				Ref:       "threads/legacy-greenhouse-01",
				Day:       "2026-08-02",
				Workspace: "legacy-greenhouse",
			}},
		)
		var audit WireApplicabilityAudit
		res := FoldEntriesForWire(e.ID, []*entry.Entry{e}, WireFoldOptions{Now: now}, &audit)
		if res.NoSend || res.Where == nil {
			t.Fatalf("expected attached where block, got %+v", res)
		}
		if res.Where.Mode != settle.WireModeLimited || len(res.Where.Places) != 1 || res.Where.Places[0].Kind != settle.WirePlaceSystem {
			t.Errorf("external limited entry should fold to system node only, got %+v", res.Where)
		}
		if audit.Inexact[settle.FoldInexactExternalInner] == 0 {
			t.Errorf("expected inexact %s count, got %+v", settle.FoldInexactExternalInner, audit.Inexact)
		}
	})

	t.Run("no_backing_entries_keeps_nil_blocks", func(t *testing.T) {
		var audit WireApplicabilityAudit
		dead := synthWireEntry("e-dead", "Archived terrace note", entry.ScopeGlobal, "", nil)
		dead.Status = entry.Retired
		res := FoldEntriesForWire("profile:summary", []*entry.Entry{dead}, WireFoldOptions{Now: now}, &audit)
		if res.NoSend || res.Where != nil || res.Who != nil || res.When != nil {
			t.Errorf("no live backing entries must return nil blocks with NoSend=false, got %+v", res)
		}
		if audit.NoBacking != 1 || audit.Evaluated != 0 {
			t.Errorf("audit = %+v, want NoBacking=1 Evaluated=0", audit)
		}
	})
}

func TestHubPageWithWireApplicabilityOffByteIdenticalAndOnBehavior(t *testing.T) {
	ClearPagePoolCache()
	now := "2026-08-15"

	entries := map[string]*entry.Entry{}
	// Populate >64 entries so pagePoolView exercises its O(1) fast-key cache path.
	for i := 0; i < 70; i++ {
		id := fmt.Sprintf("e-terrace-%03d", i)
		entries[id] = synthWireEntry(
			id,
			fmt.Sprintf("Inspect orchard irrigation line %d before sunrise", i),
			entry.ScopeProject, "orchard-alpha",
			[]entry.Evidence{{
				Source:    entry.SrcAgent,
				Ref:       fmt.Sprintf("agent/orchard-alpha-%03d", i),
				Day:       "2026-08-10",
				Workspace: "orchard-alpha",
				Space:     "botanical",
			}},
		)
	}
	eGlobal := synthWireEntry(
		"e-orchard-global",
		"Log every grafted sapling lot number in the orchard binder",
		entry.ScopeGlobal, "",
		[]entry.Evidence{{
			Source: entry.SrcAbout,
			Ref:    "about/orchard-binder",
			Day:    "2026-08-05",
		}},
	)
	eGlobal.Origin = entry.SelfReport
	entries[eGlobal.ID] = eGlobal

	st := &store.State{Entries: entries}
	sum := &profile.Summary{
		Version:     1,
		GeneratedAt: "2026-08-14T10:00:00Z",
		Day:         "2026-08-14",
		SourceCount: 3,
		Overview:    "Synthetic botanical nursery and bakery workshop overview.",
	}
	extras := []Extra{
		{
			Entry: Entry{
				ID:     "ov:orchard-rule",
				Text:   "Check drip line filters before opening greenhouse misting",
				Facet:  string(entry.Workflow),
				Status: "active",
				Rank:   910,
			},
			Last:     "2026-08-10",
			Kind:     entry.KindRules,
			Score:    5,
			Evidence: []string{"e-terrace-000"},
		},
		{
			LedgerItems: []entry.ResidentLedgerItem{{
				ID:             "lr-orchard-01",
				Kind:           entry.LedgerKindRule,
				Scope:          "project:orchard-alpha",
				Text:           "Rinse copper sprayers after every citrus oil batch",
				Status:         entry.LedgerStatusActive,
				Origin:         "extracted",
				CoveredIDs:     []string{"e-terrace-001"},
				LastEvidenceAt: "2026-08-10",
			}},
			PortraitView: &entry.PortraitExportView{
				GeneratedAt: "2026-08-14T10:00:00Z",
				BioOverview: "Synthetic botanical steward.",
				Claims: []entry.PortraitExportClaim{{
					ID:          "pc-orchard-01",
					Dimension:   entry.PortraitDimThinkingDecision,
					Text:        "Records soil pH before selecting compost blend",
					Status:      entry.PortraitStatusConfirmed,
					SourceKind:  "self_statement",
					Confidence:  "high",
					EvidenceIDs: []string{eGlobal.ID},
					UpdatedAt:   "2026-08-10",
				}},
			},
		},
	}

	// 1. Off mode: zero-value Params and explicit WireApplicability=false are byte-for-byte identical
	// and omit where/who/when completely.
	resZero, _, err := HubPageWith(st, sum, extras, Params{
		Contribution: "memory",
		Limit:        200,
		AsOfDay:      now,
		ExtrasGen:    1,
	})
	if err != nil {
		t.Fatalf("HubPageWith zero: %v", err)
	}
	resOff, _, err := HubPageWith(st, sum, extras, Params{
		Contribution:      "memory",
		Limit:             200,
		AsOfDay:           now,
		ExtrasGen:         1,
		WireApplicability: false,
	})
	if err != nil {
		t.Fatalf("HubPageWith off: %v", err)
	}
	rawZero, _ := json.Marshal(resZero)
	rawOff, _ := json.Marshal(resOff)
	if !bytes.Equal(rawZero, rawOff) {
		t.Fatalf("WireApplicability=false differs from zero-value Params")
	}
	if bytes.Contains(rawOff, []byte(`"where":`)) || bytes.Contains(rawOff, []byte(`"who":`)) || bytes.Contains(rawOff, []byte(`"when":`)) {
		t.Fatalf("off mode must not emit where/who/when fields")
	}

	// 2. On mode on the SAME state & ExtrasGen (cache-isolation check: no fast-key bleed from off mode).
	var audit WireApplicabilityAudit
	resOn, _, err := HubPageWith(st, sum, extras, Params{
		Contribution:      "memory",
		Limit:             200,
		AsOfDay:           now,
		ExtrasGen:         1,
		WireApplicability: true,
		WireAudit:         &audit,
	})
	if err != nil {
		t.Fatalf("HubPageWith on: %v", err)
	}

	byID := make(map[string]Entry, len(resOn.Entries))
	for _, ent := range resOn.Entries {
		byID[ent.ID] = ent
	}

	// Curated limited entry carries limited where.
	if ent, ok := byID["e-terrace-000"]; !ok || ent.Where == nil || ent.Where.Mode != settle.WireModeLimited {
		t.Errorf("e-terrace-000 want limited where, got ok=%v ent=%+v", ok, ent)
	}
	// Curated self-report global entry carries any where.
	if ent, ok := byID[eGlobal.ID]; !ok || ent.Where == nil || ent.Where.Mode != settle.WireModeAny {
		t.Errorf("%s want any where, got ok=%v ent=%+v", eGlobal.ID, ok, ent)
	}
	// Overview extra backed by e-terrace-000 carries limited where.
	if ent, ok := byID["ov:orchard-rule"]; !ok || ent.Where == nil || ent.Where.Mode != settle.WireModeLimited {
		t.Errorf("ov:orchard-rule want limited where, got ok=%v ent=%+v", ok, ent)
	}
	// Ledger item backed by e-terrace-001 carries limited where.
	if ent, ok := byID["lr-orchard-01"]; !ok || ent.Where == nil || ent.Where.Mode != settle.WireModeLimited {
		t.Errorf("lr-orchard-01 want limited where, got ok=%v ent=%+v", ok, ent)
	}
	// Portrait dimension item backed by eGlobal carries any where.
	if ent, ok := byID["portrait:"+entry.PortraitDimThinkingDecision]; !ok || ent.Where == nil || ent.Where.Mode != settle.WireModeAny {
		t.Errorf("portrait dim want any where, got ok=%v ent=%+v", ok, ent)
	}
	// Pure synthetic summary items without backing entries must be present and omit where/who/when.
	for _, synthID := range []string{"profile:overview", "portrait:overview"} {
		ent, ok := byID[synthID]
		if !ok {
			t.Errorf("expected pure synthetic %s to be emitted", synthID)
			continue
		}
		if ent.Where != nil || ent.Who != nil || ent.When != nil {
			t.Errorf("pure synthetic %s must omit where/who/when, got %+v", synthID, ent)
		}
	}
	if audit.Evaluated == 0 || audit.Attached == 0 || audit.NoBacking == 0 {
		t.Errorf("expected non-zero Evaluated/Attached/NoBacking in audit, got %+v", audit)
	}

	// 3. NoSend entries are omitted when WireApplicability=true.
	excludeAll := []settle.ClaimsCorrection{{
		Event: settle.ApplicabilityCorrection{
			ID:         "corr-all-hide",
			At:         "2026-08-12",
			Type:       settle.ApplicabilityNotHere,
			Dimension:  settle.CorrectionDimensionPlace,
			All:        true,
			DirectUser: true,
		},
	}}
	var auditNoSend WireApplicabilityAudit
	resNoSend, _, err := HubPageWith(st, nil, nil, Params{
		Contribution:      "memory",
		Limit:             200,
		AsOfDay:           now,
		ExtrasGen:         1,
		WireApplicability: true,
		WireContext:       settle.ClaimsContext{Corrections: excludeAll},
		WireAudit:         &auditNoSend,
	})
	if err != nil {
		t.Fatalf("HubPageWith NoSend: %v", err)
	}
	if len(resNoSend.Entries) != 0 {
		t.Errorf("all-excluded curated entries must be omitted when WireApplicability=true, got %d", len(resNoSend.Entries))
	}
	if auditNoSend.NoSend != len(st.Entries) {
		t.Errorf("auditNoSend.NoSend = %d, want %d", auditNoSend.NoSend, len(st.Entries))
	}

	// 4. Switching back to WireApplicability=false stays byte-identical to initial off output.
	resOffAgain, _, err := HubPageWith(st, sum, extras, Params{
		Contribution:      "memory",
		Limit:             200,
		AsOfDay:           now,
		ExtrasGen:         1,
		WireApplicability: false,
	})
	if err != nil {
		t.Fatalf("HubPageWith off again: %v", err)
	}
	rawOffAgain, _ := json.Marshal(resOffAgain)
	if !bytes.Equal(rawOff, rawOffAgain) {
		t.Fatalf("toggling off after on drifted from initial off-mode bytes")
	}
}

func TestPageWithW2WireApplicability(t *testing.T) {
	ClearPagePoolCache()
	now := "2026-08-15"
	eBacked := synthWireEntry(
		"e-w2-orchard",
		"Prune espalier apple shoots in late summer",
		entry.ScopeProject, "orchard-alpha",
		[]entry.Evidence{{
			Source:    entry.SrcAgent,
			Ref:       "agent/orchard-alpha-w2",
			Day:       "2026-08-10",
			Workspace: "orchard-alpha",
			Space:     "botanical",
		}},
	)
	st := &store.State{Entries: map[string]*entry.Entry{eBacked.ID: eBacked}}
	w2 := &W2Surface{
		AsOf: now,
		Entries: []Entry{
			{ID: "w2:selfcard:overview", Text: "Botanical workshop steward", Status: "active", Standing: true, Rank: 1000},
			{ID: eBacked.ID, Text: eBacked.Text, Status: "active", Standing: true, Rank: 980},
		},
	}

	resOff, _, err := HubPageWith(st, nil, nil, Params{
		Contribution:      "memory",
		Limit:             50,
		AsOfDay:           now,
		W2:                w2,
		WireApplicability: false,
	})
	if err != nil {
		t.Fatalf("W2 off: %v", err)
	}
	for _, ent := range resOff.Entries {
		if ent.Where != nil || ent.Who != nil || ent.When != nil {
			t.Fatalf("W2 off must emit nil applicability blocks: %+v", ent)
		}
	}

	var audit WireApplicabilityAudit
	resOn, _, err := HubPageWith(st, nil, nil, Params{
		Contribution:      "memory",
		Limit:             50,
		AsOfDay:           now,
		W2:                w2,
		WireApplicability: true,
		WireAudit:         &audit,
	})
	if err != nil {
		t.Fatalf("W2 on: %v", err)
	}
	byID := map[string]Entry{}
	for _, ent := range resOn.Entries {
		byID[ent.ID] = ent
	}
	if ent := byID["w2:selfcard:overview"]; ent.Where != nil || ent.Who != nil || ent.When != nil {
		t.Errorf("pure synthetic W2 selfcard must omit applicability blocks, got %+v", ent)
	}
	if ent := byID[eBacked.ID]; ent.Where == nil || ent.Where.Mode != settle.WireModeLimited {
		t.Errorf("backed W2 entry %s must carry limited where, got %+v", eBacked.ID, ent)
	}
	if audit.NoBacking != 1 || audit.Attached != 1 {
		t.Errorf("W2 audit = %+v, want NoBacking=1 Attached=1", audit)
	}
}

func TestWireApplicabilityAuditCloneAndMerge(t *testing.T) {
	a := &WireApplicabilityAudit{
		Evaluated:             3,
		Attached:              2,
		NoSend:                1,
		DegradedEntries:       1,
		GroupsOver16:          1,
		SystemMappingMismatch: 1,
		DegradedReasons:       map[string]int{WireDegradeInvalidPlaceID: 1},
		UnreadableClaims:      map[string]int{entry.ClaimsUnreadableSeen: 1},
		Inexact:               map[string]int{settle.FoldInexactExternalInner: 2},
		Violations:            map[string]int{settle.FoldViolationUserExclusions: 1},
	}
	cp := a.Clone()
	cp.Inexact[settle.FoldInexactExternalInner] = 99
	cp.DegradedReasons[WireDegradeInvalidPlaceID] = 88
	if a.Inexact[settle.FoldInexactExternalInner] != 2 || a.DegradedReasons[WireDegradeInvalidPlaceID] != 1 {
		t.Fatalf("Clone must deep-copy maps; original mutated: %+v", a)
	}

	var merged WireApplicabilityAudit
	merged.Merge(a)
	merged.Merge(a)
	if merged.Evaluated != 6 || merged.Attached != 4 || merged.NoSend != 2 ||
		merged.DegradedEntries != 2 || merged.GroupsOver16 != 2 || merged.SystemMappingMismatch != 2 ||
		merged.DegradedReasons[WireDegradeInvalidPlaceID] != 2 ||
		merged.TotalInexact() != 4 || merged.TotalViolations() != 2 || merged.TotalUnreadable() != 2 {
		t.Errorf("merged audit mismatch: %+v", merged)
	}
}
