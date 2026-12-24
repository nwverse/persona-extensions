package curate

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/entry"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/store"
)

func TestSplitConsolidationRebuildsRecallForEachHalf(t *testing.T) {
	st, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	day := "2026-12-20"
	st.Lock()
	first := synthTieredAction(entry.Workflow, "review",
		"synthetic first action text about the garden gate",
		"check the gate", "record the result", "garden",
		"chats/garden-split-1", day, entry.Candidate)
	first.Origin = entry.SelfReport // eligible as a candidate for the second action
	second := synthTieredAction(entry.Workflow, "review",
		"synthetic second action text about the library shelf",
		"check the shelf", "record the result", "library",
		"chats/library-split-2", day, entry.Candidate)
	obsolete := synthTieredClass(entry.Workflow, "review",
		"Synthetic obsolete library rule", "old situation", "old choice", "library",
		entry.Stable, "2026-08-01", 3)
	st.S.Entries[first.ID] = first
	st.S.Entries[second.ID] = second
	st.S.Entries[obsolete.ID] = obsolete
	st.Unlock()

	cfg := Defaults()
	c := &Curator{St: st, Cfg: cfg, Loc: time.UTC, Workers: 1,
		Now:  func() time.Time { return time.Date(2026, 12, 20, 18, 0, 0, 0, time.UTC) },
		Logf: func(string, ...any) {}, Live: &Live{}}
	run := &store.Run{ID: "synthetic-split", Kind: "daily", Period: day, Counts: map[string]int{}}

	var requests []string
	m := stubModelFunc(func(_ context.Context, req model.Request) (model.Response, error) {
		var in struct {
			Items []struct {
				ID string `json:"id"`
			} `json:"items"`
			Entries []struct {
				ID    string `json:"id"`
				Grain string `json:"grain"`
				Text  string `json:"text"`
			} `json:"entries"`
		}
		if err := json.Unmarshal([]byte(req.User), &in); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, req.User)
		if len(in.Items) == 2 {
			return model.Response{}, &model.UnreadableOutputError{Message: "synthetic split"}
		}
		if len(requests) == 2 {
			target := ""
			for _, e := range in.Entries {
				if e.Text == obsolete.Text {
					target = e.ID
				}
			}
			if target == "" {
				t.Fatal("first half was not shown the obsolete class")
			}
			body := `{"decisions":[{"item":"a1","action":"replaces","entry":"` + target +
				`","reason":"synthetic replacement"}]}`
			return model.Response{Text: body}, nil
		}
		return model.Response{Text: `{"decisions":[]}`}, nil
	})
	j := &consJudge{c: c, m: m, run: run, lockStore: false}
	actions := []*entry.Entry{first, second}
	plan := buildStreamingRecallPlan(st.S, actions, recallTop)
	defer plan.Close()
	if err := j.judgeIDsStreaming(context.Background(), entry.Workflow,
		[]string{first.ID, second.ID}, nil, nil, plan, false); err != nil {
		t.Fatalf("split consolidation: %v", err)
	}
	if len(requests) != 3 {
		t.Fatalf("model requests = %d, want initial split plus two halves", len(requests))
	}
	var secondHalf struct {
		Entries []struct {
			Grain string `json:"grain"`
			Text  string `json:"text"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(requests[2]), &secondHalf); err != nil {
		t.Fatal(err)
	}
	sawNewClass := false
	for _, e := range secondHalf.Entries {
		if e.Text == obsolete.Text {
			t.Fatal("second half still saw the class invalidated by the first half")
		}
		if e.Grain == string(entry.Class) && strings.Contains(e.Text, first.Text) {
			sawNewClass = true
		}
	}
	if !sawNewClass {
		t.Fatal("second half did not see the class created by the first half")
	}
}
