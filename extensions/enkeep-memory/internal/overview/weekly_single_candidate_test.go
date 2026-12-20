package overview

import (
	"context"
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/extensions/enkeep-memory/internal/model"
)

type captureModel struct {
	reqs []model.Request
}

func (m *captureModel) Complete(_ context.Context, r model.Request) (model.Response, error) {
	m.reqs = append(m.reqs, r)
	return model.Response{Text: `{"ok":true}`}, nil
}

func TestRunnerCallSingleCandidateAndNonClaudePassthrough(t *testing.T) {
	m := &captureModel{}
	r := &Runner{
		M:     m,
		Long:  "gemini-2.5-pro",
		Short: "gemini-2.5-flash",
		Lang:  "en",
	}
	run := &Run{}
	var out struct {
		OK bool `json:"ok"`
	}

	if err := r.call(context.Background(), run, "synth", model.Medium, "sys", nil, map[string]string{"k": "v"}, 1024, &out); err != nil {
		t.Fatalf("medium call: %v", err)
	}
	if err := r.call(context.Background(), run, "counter", model.Small, "sys", nil, map[string]string{"k": "v"}, 1024, &out); err != nil {
		t.Fatalf("small call: %v", err)
	}

	if len(m.reqs) != 2 {
		t.Fatalf("calls = %d, want 2", len(m.reqs))
	}
	if !slices.Equal(m.reqs[0].Models, []string{"gemini-2.5-pro"}) {
		t.Fatalf("medium call models = %v, want single [gemini-2.5-pro]", m.reqs[0].Models)
	}
	if !slices.Equal(m.reqs[1].Models, []string{"gemini-2.5-flash"}) {
		t.Fatalf("small call models = %v, want single [gemini-2.5-flash]", m.reqs[1].Models)
	}
}

func TestRunnerCallEmptyModelsStayEmpty(t *testing.T) {
	m := &captureModel{}
	r := &Runner{
		M:    m,
		Lang: "en",
	}
	run := &Run{}
	var out struct {
		OK bool `json:"ok"`
	}

	if err := r.call(context.Background(), run, "synth", model.Medium, "sys", nil, map[string]string{"k": "v"}, 1024, &out); err != nil {
		t.Fatalf("medium call with empty models: %v", err)
	}
	if err := r.call(context.Background(), run, "counter", model.Small, "sys", nil, map[string]string{"k": "v"}, 1024, &out); err != nil {
		t.Fatalf("small call with empty models: %v", err)
	}

	if len(m.reqs) != 2 {
		t.Fatalf("calls = %d, want 2", len(m.reqs))
	}
	if len(m.reqs[0].Models) != 0 || len(m.reqs[1].Models) != 0 {
		t.Fatalf("empty tier models must stay empty, got medium=%v small=%v", m.reqs[0].Models, m.reqs[1].Models)
	}
}
