package exitline

import (
	"testing"
	"unsafe"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/settle"
)

func TestEstimateResolvedReadingBytes_SizeofCalibrationAndBudget(t *testing.T) {
	empty := ResolvedReading{}
	emptyBytes := estimateResolvedReadingBytes(empty)
	if emptyBytes < resolvedReadingBaseBytes {
		t.Fatalf("empty estimate = %d, want >= %d", emptyBytes, resolvedReadingBaseBytes)
	}

	oneGroup := ResolvedReading{
		Reading: settle.ClaimsReading{
			ID: "synth-est-1",
			Groups: []settle.ClaimGroupReading{{
				Group: entry.ClaimGroup{
					ID:  "g-1",
					Sit: "when watering greenhouse herbs",
					P:   []entry.ClaimCoord{{S: entry.SrcAssistant, Ws: "orchard-north"}},
					U:   []entry.ClaimUnit{{R: "chats/synth-1", X: []entry.ClaimUnitCoord{{I: 0, D: "2026-12-14:0"}}}},
				},
				App: settle.Applicability{
					Place: settle.PlaceApplicability{
						Value:     settle.TriLimited,
						LimitedTo: []settle.Place{{System: settle.SystemPersona, Project: "orchard-north"}},
						UsedAt:    []settle.Place{{System: settle.SystemPersona, Space: "main", Project: "orchard-north"}},
					},
					Citations: []settle.Citation{{
						System: settle.SystemPersona,
						Day:    "2026-12-14",
						Ref:    "chats/synth-1",
						Place:  settle.Place{System: settle.SystemPersona, Project: "orchard-north"},
					}},
					Time: settle.TimeApplicability{
						Value: settle.TriLimited,
						Vt:    &entry.ValidTime{F: "2026-12-01", T: "2026-12-31"},
					},
				},
			}},
		},
	}

	groupStructSize := int(unsafe.Sizeof(settle.ClaimGroupReading{}))
	oneBytes := estimateResolvedReadingBytes(oneGroup)
	if oneBytes < resolvedReadingBaseBytes+groupStructSize {
		t.Fatalf("1-group estimate = %d, want >= base(%d)+sizeof(ClaimGroupReading)(%d)",
			oneBytes, resolvedReadingBaseBytes, groupStructSize)
	}

	twoGroups := oneGroup
	twoGroups.Reading.Groups = append([]settle.ClaimGroupReading(nil), oneGroup.Reading.Groups[0], oneGroup.Reading.Groups[0])
	twoBytes := estimateResolvedReadingBytes(twoGroups)
	if twoBytes <= oneBytes || twoBytes-oneBytes < groupStructSize {
		t.Fatalf("2-group estimate = %d vs 1-group = %d, delta < sizeof(ClaimGroupReading)(%d)",
			twoBytes, oneBytes, groupStructSize)
	}

	// Verify default container cache reading budget remains 4 MiB and respects the calibrated estimator.
	rc := NewContainerClaimsReadCache(0)
	if rc.readings.maxBytes != defaultClaimsReadCacheMaxReadingBytes {
		t.Fatalf("readings.maxBytes = %d, want %d", rc.readings.maxBytes, defaultClaimsReadCacheMaxReadingBytes)
	}
}
