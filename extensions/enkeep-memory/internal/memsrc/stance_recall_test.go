package memsrc

import (
	"encoding/json"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func sampleStanceViews() []entry.StanceExportView {
	return []entry.StanceExportView{
		{
			ID:       "dp-1111111111",
			Layer:    WireLayerDomainPrinciple,
			Domain:   WireDomainWork,
			Topic:    "storage isolation",
			Text:     "storage isolation：Keep experimental layers in separate state files｜依据：Zero blast radius｜边界：Shared atomic invariants（引自 docs/arch-01）",
			Subjects: []string{"storage isolation", "project:atlas-core", "track:work", "layer:domain_principle"},
			Rank:     920,
			Status:   "active",
			Where: &entry.StanceWhereView{
				Mode: "limited",
				Places: []entry.StancePlaceRef{
					{Kind: "project", ID: "atlas-core"},
				},
			},
			ValidFrom:       "2026-12-10",
			SourceRef:       "docs/arch-01",
			UpdatedAt:       "2026-12-11T10:00:00Z",
			SpeakerVerified: true,
			Confidence:      "high",
			RecordStatus:    "active",
		},
		{
			ID:         "st-2222222222",
			Layer:      WireLayerStance,
			Domain:     WireDomainWork,
			Topic:      "deployment topology",
			Text:       "deployment topology：Run two active regions once traffic crosses the SLA threshold（引自 docs/rfc-02）",
			Subjects:   []string{"deployment topology", "multi-region", "project:nova-api", "track:work", "layer:stance"},
			Rank:       930,
			Status:     "active",
			Supersedes: "st-old0000000",
			Where: &entry.StanceWhereView{
				Mode: "limited",
				Places: []entry.StancePlaceRef{
					{Kind: "project", ID: "nova-api"},
				},
			},
			ValidFrom:       "2026-12-12",
			SourceRef:       "docs/rfc-02",
			UpdatedAt:       "2026-12-12T10:00:00Z",
			SpeakerVerified: true,
			Confidence:      "high",
			RecordStatus:    "active",
		},
		// Superseded older stance intentionally passed to verify defensive filtering.
		{
			ID:              "st-old0000000",
			Layer:           WireLayerStance,
			Domain:          WireDomainWork,
			Topic:           "deployment topology",
			Text:            "deployment topology：Run single regional cluster（引自 docs/rfc-01）",
			Subjects:        []string{"deployment topology", "project:nova-api", "track:work", "layer:stance"},
			Rank:            890,
			Status:          "active",
			ValidFrom:       "2026-12-01",
			SourceRef:       "docs/rfc-01",
			UpdatedAt:       "2026-12-01T10:00:00Z",
			SpeakerVerified: true,
			Confidence:      "medium",
			RecordStatus:    "active",
		},
		// Unverified recap stance: speaker_verified MUST serialize explicitly as false.
		{
			ID:       "st-3333333333",
			Layer:    WireLayerStance,
			Domain:   WireDomainLife,
			Topic:    "travel gear",
			Text:     "[未核实说话人·参考] travel gear：Prefer carry-on backpacks over checked luggage（引自 recordings/rec-09）",
			Subjects: []string{"travel gear", "carry-on", "track:life", "layer:stance"},
			Rank:     860,
			Status:   "active",
			Where: &entry.StanceWhereView{
				Mode: "any",
			},
			ValidFrom:       "2026-12-13",
			SourceRef:       "recordings/rec-09",
			UpdatedAt:       "2026-12-13T09:00:00Z",
			SpeakerVerified: false,
			Confidence:      "tentative",
			RecordStatus:    "tentative_unverified",
		},
	}
}

func TestStanceRecall_NeverStandingAndFiltersCorrectly(t *testing.T) {
	ClearPagePoolCache()
	st := &store.State{
		Entries: map[string]*entry.Entry{
			"rule-1": {
				ID:     "rule-1",
				Facet:  entry.Interaction,
				Grain:  entry.Class,
				Status: entry.Stable,
				Text:   "Keep technical summaries concise and cite exact paths",
				Last:   "2026-12-15",
			},
		},
	}

	extras := []Extra{{Stances: sampleStanceViews()}}

	// 1) Check across standing profiles (legacy and nucleus4k) that stances NEVER stand
	//    and never consume standing budget, while active stances are in the recall pool.
	for _, prof := range []string{"legacy", "nucleus4k"} {
		res, _, err := PageWith(st, nil, extras, Params{
			Limit:           50,
			ResidentBytes:   4096,
			StandingProfile: prof,
		})
		if err != nil {
			t.Fatalf("PageWith(%s) err: %v", prof, err)
		}
		foundIDs := map[string]Entry{}
		for _, e := range res.Entries {
			foundIDs[e.ID] = e
			if e.Layer == WireLayerStance || e.Layer == WireLayerDomainPrinciple {
				if e.Standing {
					t.Errorf("profile=%s stance entry %s wrongly marked standing=true", prof, e.ID)
				}
				if e.Status != "active" {
					t.Errorf("profile=%s stance entry %s status=%q, want active", prof, e.ID, e.Status)
				}
				if e.Rank < 860 || e.Rank > 940 {
					t.Errorf("profile=%s stance entry %s rank=%d out of [860,940]", prof, e.ID, e.Rank)
				}
				if e.SpeakerVerified == nil {
					t.Errorf("profile=%s stance entry %s has nil SpeakerVerified", prof, e.ID)
				}
				// Verify exactEntryJSONLen matches real json.Marshal length byte-for-byte!
				b, merr := json.Marshal(e)
				if merr != nil {
					t.Fatalf("marshal %s: %v", e.ID, merr)
				}
				if got, want := exactEntryJSONLen(e), len(b); got != want {
					t.Errorf("exactEntryJSONLen(%s) = %d, want %d (json=%s)", e.ID, got, want, string(b))
				}
			}
		}
		// Superseded old ID must NOT be emitted.
		if _, ok := foundIDs["st-old0000000"]; ok {
			t.Errorf("profile=%s superseded stance st-old0000000 leaked into recall pool", prof)
		}
		for _, wantID := range []string{"dp-1111111111", "st-2222222222", "st-3333333333"} {
			if _, ok := foundIDs[wantID]; !ok {
				t.Errorf("profile=%s missing expected stance entry %s", prof, wantID)
			}
		}
		// Verify speaker_verified=false serializes explicitly in JSON.
		unv := foundIDs["st-3333333333"]
		if unv.SpeakerVerified == nil || *unv.SpeakerVerified {
			t.Errorf("unverified stance SpeakerVerified = %v, want false pointer", unv.SpeakerVerified)
		}
		rawUnv, _ := json.Marshal(unv)
		if !containsJSONSubstring(string(rawUnv), `"speaker_verified":false`) {
			t.Errorf("expected explicit speaker_verified:false in wire JSON, got %s", string(rawUnv))
		}
		// Verify supersedes serializes on st-2222222222.
		sup := foundIDs["st-2222222222"]
		if sup.Supersedes != "st-old0000000" {
			t.Errorf("supersedes = %q, want st-old0000000", sup.Supersedes)
		}
	}

	// 2) Filter by Layers: ["stance"].
	resStance, _, err := PageWith(st, nil, extras, Params{
		Limit:           50,
		ResidentBytes:   4096,
		StandingProfile: "nucleus4k",
		Layers:          []string{WireLayerStance},
	})
	if err != nil {
		t.Fatalf("Layers=[stance] err: %v", err)
	}
	if len(resStance.Entries) != 2 {
		t.Fatalf("Layers=[stance] len=%d, want 2: %+v", len(resStance.Entries), resStance.Entries)
	}
	for _, e := range resStance.Entries {
		if e.Layer != WireLayerStance {
			t.Errorf("unexpected layer %q in Layers=[stance] result", e.Layer)
		}
	}

	// 3) Filter by Layers: ["domain_principle"] + Projects: ["atlas-core"].
	resProj, _, err := PageWith(st, nil, extras, Params{
		Limit:           50,
		ResidentBytes:   4096,
		StandingProfile: "nucleus4k",
		Layers:          []string{WireLayerDomainPrinciple},
		Projects:        []string{"atlas-core"},
	})
	if err != nil {
		t.Fatalf("Projects filter err: %v", err)
	}
	if len(resProj.Entries) != 1 || resProj.Entries[0].ID != "dp-1111111111" {
		t.Fatalf("Projects=[atlas-core] got %+v, want [dp-1111111111]", resProj.Entries)
	}

	// 4) Filter by Domain: "life" + Query: "carry-on".
	resLife, _, err := PageWith(st, nil, extras, Params{
		Limit:           50,
		ResidentBytes:   4096,
		StandingProfile: "nucleus4k",
		Layers:          []string{WireLayerStance},
		Domain:          WireDomainLife,
		Query:           "carry-on",
	})
	if err != nil {
		t.Fatalf("Domain+Query filter err: %v", err)
	}
	if len(resLife.Entries) != 1 || resLife.Entries[0].ID != "st-3333333333" {
		t.Fatalf("Domain=life Query=carry-on got %+v, want [st-3333333333]", resLife.Entries)
	}

	// 5) Zero-impact baseline when no stances are provided.
	resBase, _, err := PageWith(st, nil, nil, Params{
		Limit:           50,
		ResidentBytes:   4096,
		StandingProfile: "nucleus4k",
		Layers:          []string{WireLayerStance, WireLayerDomainPrinciple},
	})
	if err != nil {
		t.Fatalf("baseline page err: %v", err)
	}
	if len(resBase.Entries) != 0 {
		t.Errorf("baseline without stances returned %d stance entries", len(resBase.Entries))
	}
}

func containsJSONSubstring(hay, needle string) bool {
	return len(hay) >= len(needle) && func() bool {
		for i := 0; i+len(needle) <= len(hay); i++ {
			if hay[i:i+len(needle)] == needle {
				return true
			}
		}
		return false
	}()
}
