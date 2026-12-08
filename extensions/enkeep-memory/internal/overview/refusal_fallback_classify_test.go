package overview

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// TestOverviewSynthRefusedThenFormatSkipsFacetAndContinues verifies end-to-end through model.Hub +
// Route that when overview's two-candidate chain [Long, Short] fails with refused+format on one
// facet, overview increments synth_refused, skips that facet, and continues to the remaining facet.
func TestOverviewSynthRefusedThenFormatSkipsFacetAndContinues(t *testing.T) {
	j1 := action("j1", entry.Judgement, "orchard", entry.SrcAssistant, "2026-11-09", "test soil drainage before planting pears")
	j2 := action("j2", entry.Judgement, "orchard", entry.SrcAsk, "2026-11-11", "check soil drainage before orchard rows")
	j3 := action("j3", entry.Judgement, "greenhouse", entry.SrcAgent, "2026-11-17", "verify drainage gravel in raised beds")
	j4 := action("j4", entry.Judgement, "greenhouse", entry.SrcAssistant, "2026-11-19", "measure bed drainage after heavy rain")
	jc1 := class("jc1", entry.Judgement, "check soil drainage first", j1, j2)
	jc2 := class("jc2", entry.Judgement, "verify raised-bed drainage", j3)
	jc3 := class("jc3", entry.Judgement, "measure rain drainage", j4)

	w1 := action("w1", entry.Workflow, "kiln", entry.SrcAssistant, "2026-11-09", "preheat brick kiln before stoneware glaze")
	w2 := action("w2", entry.Workflow, "kiln", entry.SrcAsk, "2026-11-11", "warm brick kiln slowly before firing")
	w3 := action("w3", entry.Workflow, "bakery", entry.SrcAgent, "2026-11-17", "preheat stone deck before sourdough loaves")
	w4 := action("w4", entry.Workflow, "bakery", entry.SrcAssistant, "2026-11-19", "check deck thermometer before baking rye")
	wc1 := class("wc1", entry.Workflow, "preheat kiln gradually", w1, w2)
	wc2 := class("wc2", entry.Workflow, "preheat hearth stone", w3)
	wc3 := class("wc3", entry.Workflow, "verify oven deck heat", w4)

	st := state(j1, j2, j3, j4, jc1, jc2, jc3, w1, w2, w3, w4, wc1, wc2, wc3)

	rt := &model.Route{
		Long:  "synth-unused-long",
		Short: "synth-unused-short",
		Stats: model.OpenStats(t.TempDir(), now),
		Now:   func() time.Time { return now },
	}
	type wireAttempt struct {
		Model   string  `json:"model"`
		Code    string  `json:"code"`
		Message string  `json:"message"`
		Seconds float64 `json:"seconds"`
	}
	var synthFacets []string
	var synthChains [][]string
	hub := model.Hub{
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
			if p.Label == "overview_synth" {
				var in synthInput
				_ = json.Unmarshal([]byte(userText), &in)
				synthFacets = append(synthFacets, in.Facet)
				synthChains = append(synthChains, slices.Clone(p.Models))
				if in.Facet == string(entry.Judgement) {
					data, _ := json.Marshal(struct {
						Attempts []wireAttempt `json:"attempts"`
					}{
						Attempts: []wireAttempt{
							{
								Model:   p.Models[0],
								Code:    wire.ModelErrorCodeModelRefused,
								Message: "model.complete: declined",
								Seconds: 1,
							},
							{
								Model:   p.Models[1],
								Code:    wire.ModelErrorCodeInvalidOutput,
								Message: "model.complete: the reply has no JSON value (the reply was cut off at max_tokens)",
								Seconds: 2,
							},
						},
					})
					return &ext.Error{
						Code:    "model_candidates_failed",
						Message: "model.complete: every candidate failed",
						Data:    data,
					}
				}
			}
			reply := `{}`
			switch p.Label {
			case "overview_synth":
				reply = `{"patterns":[]}`
			case "overview_counter":
				reply = `{"verdicts":[]}`
			case "overview_merge":
				reply = `{"groups":[]}`
			case "overview_profile_core":
				reply = `{}`
			case "overview_reconcile":
				reply = `{}`
			}
			res := struct {
				wire.ModelCompleteResult
				Candidate string `json:"candidate,omitempty"`
			}{
				ModelCompleteResult: wire.ModelCompleteResult{
					Text:       reply,
					JSON:       json.RawMessage(reply),
					Model:      p.Models[0],
					StopReason: "end_turn",
				},
				Candidate: p.Models[0],
			}
			rb, _ := json.Marshal(res)
			return json.Unmarshal(rb, out)
		},
	}

	r := &Runner{
		M:     hub,
		Long:  "synth-long",
		Short: "synth-short",
		Lang:  "en",
		Now:   func() time.Time { return now },
	}
	s := newState()
	run, err := r.Weekly(context.Background(), st, s, "2026-W47", "")
	if err != nil {
		t.Fatalf("overview.Weekly aborted on refused+format judgement facet: %v", err)
	}
	if run.Counts["synth_refused"] != 1 {
		t.Fatalf("synth_refused = %d, want 1", run.Counts["synth_refused"])
	}
	if !slices.Contains(synthFacets, string(entry.Judgement)) || !slices.Contains(synthFacets, string(entry.Workflow)) {
		t.Fatalf("synthFacets = %v, want both judgement and workflow", synthFacets)
	}
	for i, ch := range synthChains {
		if !slices.Equal(ch, []string{"synth-long", "synth-short"}) {
			t.Fatalf("synth call[%d] chain = %v, want [synth-long synth-short]", i, ch)
		}
	}
}
