package memsrc

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

// TestH1_ScopeProjectExportAndSlotReservation verifies Opus P0-5 / G1:
//   - Ordinary ScopeProject entries and project-scoped ledger rules emit normalized "scope:project:<slug>"
//     (matching Hub normalizeRecallProject) while preserving the bare project name subject.
//   - collectBoundedSubjects reserves 1 slot for "scope:project:<slug>" so 16+ other entity subjects never crowd it out.
func TestH1_ScopeProjectExportAndSlotReservation(t *testing.T) {
	// 1. Direct collectBoundedSubjects reservation test with 18 entity subjects + 1 scope:project tag.
	crowded := make([]string, 0, 18)
	for i := 0; i < 18; i++ {
		crowded = append(crowded, fmt.Sprintf("entity-name-%02d", i))
	}
	got := collectBoundedSubjects(crowded, []string{"scope:project:Alpha-Service"})
	if len(got) != MaxSubjects {
		t.Fatalf("collectBoundedSubjects len = %d, want %d: %v", len(got), MaxSubjects, got)
	}
	if !slices.Contains(got, "scope:project:alpha-service") {
		t.Fatalf("collectBoundedSubjects dropped reserved scope:project tag: %v", got)
	}
	for _, s := range got {
		if len(s) > MaxSubject {
			t.Fatalf("subject %q exceeded %d bytes", s, MaxSubject)
		}
	}

	// 2. Ordinary Entry with ScopeProject ("Project:Demo-App" and crowded aliases) preserves bare name & scope tag.
	st := &store.State{
		Entries: map[string]*entry.Entry{},
		Contacts: map[string]*entry.Contact{
			"person:p1": {
				Person:  "person:p1",
				Name:    "Alex Lin",
				Aliases: []string{"al1", "al2", "al3", "al4", "al5", "al6", "al7", "al8", "al9", "al10", "al11", "al12", "al13", "al14", "al15"},
			},
		},
	}
	crowdedEntry := &entry.Entry{
		ID:     "i-proj-crowd",
		Facet:  entry.Interaction,
		Status: entry.Stable,
		Text:   "Always run integration tests before tagging releases in Demo-App.",
		Person: "person:p1",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "project:Demo-App"}},
		Last:   "2026-11-20",
		Tagged: true,
	}
	subjsCrowded := Subjects(st, crowdedEntry)
	if len(subjsCrowded) != MaxSubjects {
		t.Fatalf("crowded entry subjects len = %d, want %d: %v", len(subjsCrowded), MaxSubjects, subjsCrowded)
	}
	if !slices.Contains(subjsCrowded, "scope:project:demo-app") {
		t.Fatalf("crowded entry missing reserved scope:project:demo-app: %v", subjsCrowded)
	}

	normalEntry := &entry.Entry{
		ID:     "i-proj-norm",
		Facet:  entry.Workflow,
		Status: entry.Stable,
		Text:   "Use trunk-based flow in Orbital-Kit.",
		Scopes: []entry.Scope{{Kind: entry.ScopeProject, Name: "  Orbital-Kit  "}},
		Last:   "2026-11-20",
		Tagged: true,
	}
	subjsNorm := Subjects(st, normalEntry)
	if !slices.Contains(subjsNorm, "Orbital-Kit") || !slices.Contains(subjsNorm, "scope:project:orbital-kit") {
		t.Fatalf("normal entry must keep bare name and normalized scope:project:<slug>, got %v", subjsNorm)
	}

	// 3. Ledger rule with Scope="project:Phoenix-API" and 16 pre-existing subjects still exports scope:project:phoenix-api.
	st.Entries[normalEntry.ID] = normalEntry
	lrSubjs := make([]string, 0, 16)
	for i := 0; i < 16; i++ {
		lrSubjs = append(lrSubjs, fmt.Sprintf("topic-tag-%02d", i))
	}
	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{
				ID:             "lr-proj-crowd",
				Kind:           entry.LedgerKindRule,
				Scope:          "project:Phoenix-API",
				Text:           "Run schema diff before deploying Phoenix-API.",
				Status:         entry.LedgerStatusActive,
				Subjects:       lrSubjs,
				LastEvidenceAt: "2026-11-20",
			},
			{
				ID:             "lr-proj-norm",
				Kind:           entry.LedgerKindRule,
				Scope:          "project:Nova-Core",
				Text:           "Verify migrations before Nova-Core rollout.",
				Status:         entry.LedgerStatusActive,
				LastEvidenceAt: "2026-11-20",
			},
		},
	}}
	res, _, err := PageWith(st, nil, extras, Params{Contribution: "memory", Limit: 50, AsOfDay: "2026-11-21"})
	if err != nil {
		t.Fatalf("PageWith: %v", err)
	}
	byID := map[string]Entry{}
	for _, x := range res.Entries {
		byID[x.ID] = x
	}
	lc := byID["lr-proj-crowd"]
	if len(lc.Subjects) != MaxSubjects || !slices.Contains(lc.Subjects, "scope:project:phoenix-api") {
		t.Fatalf("crowded ledger rule subjects = %v (want len=%d containing scope:project:phoenix-api)", lc.Subjects, MaxSubjects)
	}
	ln := byID["lr-proj-norm"]
	if !slices.Contains(ln.Subjects, "Nova-Core") || !slices.Contains(ln.Subjects, "scope:project:nova-core") {
		t.Fatalf("normal ledger rule subjects = %v (want both bare Nova-Core and scope:project:nova-core)", ln.Subjects)
	}
}

// TestD5_SingleOwnershipAndWireCompatibility verifies Opus D5 & HC-1 wire compatibility:
//   - LedgerRule owns triggers; ordinary Entry with LedgerRef or covered by LedgerRule NEVER emits triggers on wire.
//   - Ordinary Entry without ledger ownership emits its bounded <=280 B WireTriggerSpec (stripping local Basis/Source/EstRate).
//   - Entries without triggers omit the "triggers" JSON key completely.
//   - A legacy Hub wire struct (lacking Triggers) unmarshals new wire JSON with 100% backward compatibility.
func TestD5_SingleOwnershipAndWireCompatibility(t *testing.T) {
	validSpec := &entry.TriggerSpec{
		V:        1,
		Priority: 780,
		Basis:    "deadbeef1234",
		Source:   entry.TriggerSourceModel,
		EstRate:  0.0012,
		Clauses:  []entry.TriggerClause{{All: []string{"canary", "rollout"}}},
	}
	st := &store.State{
		Entries: map[string]*entry.Entry{
			// 1. Entry with explicit LedgerRef + stale Triggers -> MUST NOT export triggers on wire.
			"i-linked-ref": {
				ID:        "i-linked-ref",
				Facet:     entry.Interaction,
				Status:    entry.Stable,
				Text:      "Check canary metrics before rollout.",
				LedgerRef: "lr-owner-1",
				Triggers:  validSpec.Clone(),
				Last:      "2026-11-20",
				Tagged:    true,
			},
			// 2. Entry covered via LedgerItem.CoveredIDs (even without LedgerRef) -> MUST NOT export triggers on wire.
			"i-covered-only": {
				ID:       "i-covered-only",
				Facet:    entry.Workflow,
				Status:   entry.Stable,
				Text:     "Record rollout evidence in ticket.",
				Triggers: validSpec.Clone(),
				Last:     "2026-11-20",
				Tagged:   true,
			},
			// 3. Unowned non-standing entry with valid triggers -> MUST export compact wire triggers.
			"i-unowned-trig": {
				ID:       "i-unowned-trig",
				Facet:    entry.Judgement,
				Status:   entry.Stable,
				Text:     "Prefer schema migration dryrun before production cutover.",
				Triggers: validSpec.Clone(),
				Last:     "2026-11-20",
				Tagged:   true,
			},
			// 4. Unowned entry without triggers -> MUST NOT emit "triggers" JSON key.
			"i-no-trig": {
				ID:     "i-no-trig",
				Facet:  entry.World,
				Status: entry.Stable,
				Text:   "Staging cluster runs in us-west.",
				Last:   "2026-11-20",
				Tagged: true,
			},
		},
	}
	extras := []Extra{{
		LedgerItems: []entry.ResidentLedgerItem{
			{
				ID:                   "lr-owner-1",
				Kind:                 entry.LedgerKindRule,
				Scope:                "global",
				Text:                 "Always verify canary telemetry before production rollout.",
				Status:               entry.LedgerStatusActive,
				StandingDisqualified: true, // keep non-standing so it carries wire triggers
				CoveredIDs:           []string{"i-linked-ref", "i-covered-only"},
				Triggers:             validSpec.Clone(),
				LastEvidenceAt:       "2026-11-20",
			},
		},
	}}

	res, _, err := PageWith(st, nil, extras, Params{Contribution: "memory", Limit: 50, AsOfDay: "2026-11-21"})
	if err != nil {
		t.Fatalf("PageWith: %v", err)
	}
	byID := map[string]Entry{}
	for _, x := range res.Entries {
		byID[x.ID] = x
	}

	// Single ownership assertions: LedgerRule has triggers; neither linked nor covered Entry has triggers.
	if byID["lr-owner-1"].Triggers == nil {
		t.Fatalf("expected ledger rule lr-owner-1 to export triggers, got nil")
	}
	if byID["i-linked-ref"].Triggers != nil {
		t.Fatalf("D5 violation: entry with LedgerRef must NEVER export triggers: %+v", byID["i-linked-ref"].Triggers)
	}
	if byID["i-covered-only"].Triggers != nil {
		t.Fatalf("D5 violation: entry covered by LedgerRule must NEVER export triggers: %+v", byID["i-covered-only"].Triggers)
	}
	if byID["i-unowned-trig"].Triggers == nil {
		t.Fatalf("expected unowned non-standing entry i-unowned-trig to export triggers")
	}

	// Verify wire JSON format & size <= 280 B and absence of "triggers" key when empty.
	rawWithTrig, err := json.Marshal(byID["i-unowned-trig"])
	if err != nil {
		t.Fatalf("marshal with triggers: %v", err)
	}
	trigOnlyRaw, _ := json.Marshal(byID["i-unowned-trig"].Triggers)
	if len(trigOnlyRaw) > entry.MaxTriggerWireBytes {
		t.Fatalf("wire triggers exceeded %d bytes: %d", entry.MaxTriggerWireBytes, len(trigOnlyRaw))
	}
	for _, localKey := range []string{`"basis"`, `"source"`, `"est_rate"`, `"demoted"`} {
		if strings.Contains(string(trigOnlyRaw), localKey) {
			t.Fatalf("local-only metadata %s leaked into wire triggers: %s", localKey, string(trigOnlyRaw))
		}
	}

	rawNoTrig, err := json.Marshal(byID["i-no-trig"])
	if err != nil {
		t.Fatalf("marshal without triggers: %v", err)
	}
	if strings.Contains(string(rawNoTrig), `"triggers"`) {
		t.Fatalf("entry without triggers must omit 'triggers' JSON key: %s", string(rawNoTrig))
	}

	// Backward compatibility: legacy Hub wire struct (without Triggers field) unmarshals new wire page cleanly.
	type legacyHubEntry struct {
		ID          string   `json:"id"`
		Text        string   `json:"text"`
		Facet       string   `json:"facet,omitempty"`
		Status      string   `json:"status"`
		OriginSpace string   `json:"origin_space,omitempty"`
		Categories  []string `json:"categories,omitempty"`
		Standing    bool     `json:"standing,omitempty"`
		Rank        int      `json:"rank,omitempty"`
		Subjects    []string `json:"subjects,omitempty"`
	}
	type legacyHubPage struct {
		Entries []legacyHubEntry `json:"entries"`
		Tagged  bool             `json:"tagged"`
		HasMore bool             `json:"has_more"`
		After   string           `json:"after,omitempty"`
	}
	fullWire, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal Result: %v", err)
	}
	var legacy legacyHubPage
	if err := json.Unmarshal(fullWire, &legacy); err != nil {
		t.Fatalf("legacy Hub unmarshal failed on new wire payload: %v", err)
	}
	if len(legacy.Entries) != len(res.Entries) || !legacy.Tagged {
		t.Fatalf("legacy Hub decoded count=%d tagged=%v, want count=%d tagged=true", len(legacy.Entries), legacy.Tagged, len(res.Entries))
	}
	var legacyOne legacyHubEntry
	if err := json.Unmarshal(rawWithTrig, &legacyOne); err != nil || legacyOne.ID != "i-unowned-trig" {
		t.Fatalf("legacy single-entry unmarshal failed: err=%v got=%+v", err, legacyOne)
	}
}
