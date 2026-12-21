package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

type mockBackend struct {
	delay time.Duration

	mu       sync.Mutex
	inFlight int
	maxSeen  int
	calls    atomic.Int64

	failQueries map[string]error
	failTodos   map[string]error
	kbHits      map[string][]wire.KBHit
	kbDetails   map[string]wire.KBDetail
	todos       []ext.Todo
}

func (m *mockBackend) track(ctx context.Context) error {
	m.calls.Add(1)
	m.mu.Lock()
	m.inFlight++
	if m.inFlight > m.maxSeen {
		m.maxSeen = m.inFlight
	}
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.inFlight--
		m.mu.Unlock()
	}()
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (m *mockBackend) KBSearch(ctx context.Context, p wire.KBSearchParams) (wire.KBSearchResult, error) {
	if err := m.track(ctx); err != nil {
		return wire.KBSearchResult{}, err
	}
	if err, ok := m.failQueries[p.Query]; ok {
		return wire.KBSearchResult{}, err
	}
	hits := m.kbHits[p.Query]
	if p.Limit > 0 && len(hits) > p.Limit {
		hits = hits[:p.Limit]
	}
	return wire.KBSearchResult{Hits: hits}, nil
}

func (m *mockBackend) KBGet(ctx context.Context, p wire.KBGetParams) (wire.KBGetResult, error) {
	if err := m.track(ctx); err != nil {
		return wire.KBGetResult{}, err
	}
	key := p.Kind + "/" + p.ID
	d, ok := m.kbDetails[key]
	if !ok {
		return wire.KBGetResult{}, fmt.Errorf("kb entity %s not found", key)
	}
	return wire.KBGetResult{Detail: d}, nil
}

func (m *mockBackend) KBList(ctx context.Context, p wire.KBListParams) (wire.KBListResult, error) {
	if err := m.track(ctx); err != nil {
		return wire.KBListResult{}, err
	}
	return wire.KBListResult{
		Items: []wire.KBEntry{{Kind: p.Kind, ID: "alpha", Name: "Project Alpha"}},
		Tags:  []string{"roadmap"},
		Total: 1,
	}, nil
}

func (m *mockBackend) KBRecent(ctx context.Context, _ wire.KBRecentParams) (wire.KBRecentResult, error) {
	if err := m.track(ctx); err != nil {
		return wire.KBRecentResult{}, err
	}
	return wire.KBRecentResult{
		Items: []wire.KBEntry{{Kind: "docs", ID: "d1", Name: "Weekly Notes"}},
		Total: 1,
	}, nil
}

func (m *mockBackend) KBDay(ctx context.Context, p wire.KBDayParams) (wire.KBDayResult, error) {
	if err := m.track(ctx); err != nil {
		return wire.KBDayResult{}, err
	}
	return wire.KBDayResult{
		Day:      p.Day,
		Messages: []wire.KBDayMessage{{N: 1, Text: "Synthetic status update"}},
	}, nil
}

func (m *mockBackend) KBOwner(ctx context.Context) (wire.KBOwner, error) {
	if err := m.track(ctx); err != nil {
		return wire.KBOwner{}, err
	}
	return wire.KBOwner{Name: "Example Owner", Aliases: []string{"owner"}}, nil
}

func (m *mockBackend) ListTodos(ctx context.Context, opts ext.ListTodosOptions) (ext.TodoListResult, error) {
	if err := m.track(ctx); err != nil {
		return ext.TodoListResult{}, err
	}
	list := m.todos
	if opts.Limit > 0 && len(list) > opts.Limit {
		list = list[:opts.Limit]
	}
	return ext.TodoListResult{Todos: list}, nil
}

func (m *mockBackend) GetTodo(ctx context.Context, id string) (ext.TodoDetail, error) {
	if err := m.track(ctx); err != nil {
		return ext.TodoDetail{}, err
	}
	if err, ok := m.failTodos[id]; ok {
		return ext.TodoDetail{}, err
	}
	for _, td := range m.todos {
		if td.ID == id {
			return ext.TodoDetail{Todo: td}, nil
		}
	}
	return ext.TodoDetail{}, fmt.Errorf("todo %s not found", id)
}

func callTool(t *testing.T, tools *codeModeTools, name string, args any) wire.MCPToolCallResult {
	t.Helper()
	rawArgs, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	rawParams, err := json.Marshal(wire.MCPToolCallParams{
		Contribution: wire.MCPToolName(name),
		Args:         wire.MCPToolArguments(rawArgs),
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := tools.call(context.Background(), rawParams)
	if err != nil {
		t.Fatalf("%s failed: %v", name, err)
	}
	res, ok := out.(wire.MCPToolCallResult)
	if !ok {
		t.Fatalf("unexpected result type %T", out)
	}
	return res
}

func TestCodemodeSearchCatalog(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	// Full catalog
	fullRes := callTool(t, tools, ToolSearch, map[string]any{})
	var full SearchResponse
	if err := json.Unmarshal([]byte(fullRes.Text), &full); err != nil {
		t.Fatalf("decode full catalog: %v", err)
	}
	if full.SchemaVersion != 1 || len(full.APIs) < 9 {
		t.Fatalf("unexpected catalog: version=%d apis=%d", full.SchemaVersion, len(full.APIs))
	}
	if full.Limits.MaxCallsCap != 32 || full.Limits.MaxConcurrency != 6 || full.Limits.MaxOutputBytesCap != 8192 {
		t.Fatalf("unexpected limits: %+v", full.Limits)
	}

	// Query filter for todos
	todoRes := callTool(t, tools, ToolSearch, map[string]any{"query": "todos"})
	var filtered SearchResponse
	if err := json.Unmarshal([]byte(todoRes.Text), &filtered); err != nil {
		t.Fatalf("decode filtered catalog: %v", err)
	}
	if len(filtered.APIs) != 2 {
		t.Fatalf("want 2 todos APIs, got %d", len(filtered.APIs))
	}

	// Names filter including parallel alias
	namedRes := callTool(t, tools, ToolSearch, map[string]any{"names": []string{"kb.search", "parallel"}})
	var named SearchResponse
	if err := json.Unmarshal([]byte(namedRes.Text), &named); err != nil {
		t.Fatalf("decode named catalog: %v", err)
	}
	if len(named.APIs) != 2 {
		t.Fatalf("want 2 named APIs, got %d", len(named.APIs))
	}
}

func TestCodemodeExecConcurrentAggregation(t *testing.T) {
	now := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	mb := &mockBackend{
		delay: 25 * time.Millisecond,
		kbHits: map[string][]wire.KBHit{
			"alpha": {
				{Path: "projects/alpha/summary.md", Line: "Alpha milestone 1 ready"},
				{Path: "projects/shared/roadmap.md", Line: "Shared roadmap mentions alpha"},
			},
			"beta": {
				{Path: "projects/shared/roadmap.md", Line: "Shared roadmap mentions beta"},
				{Path: "projects/beta/summary.md", Line: "Beta rollout scheduled"},
			},
			"gamma": {
				{Path: "projects/gamma/notes.md", Line: "Gamma review complete"},
			},
		},
		todos: []ext.Todo{
			{ID: "todo_1", Title: "Ship release notes", Priority: "P1", CreatedAt: now, UpdatedAt: now},
			{ID: "todo_2", Title: "Archive old branch", Priority: "P2", DoneAt: &now, CreatedAt: now, UpdatedAt: now},
			{ID: "todo_3", Title: "Verify rollout metrics", Priority: "P0", CreatedAt: now, UpdatedAt: now},
		},
	}
	tools := &codeModeTools{backend: mb}

	// Launch 10 concurrent tasks in one batch so concurrency cap (6) is exercised.
	code := `
const queries = args.queries;
const tasks = [];
for (let i = 0; i < queries.length; i++) {
  tasks.push({ api: "kb.search", params: { query: queries[i], limit: 10 } });
}
tasks.push({ api: "todos.list", params: { limit: 20 } });
const results = await parallel(tasks);

const seen = new Set();
const paths = [];
for (let i = 0; i < queries.length; i++) {
  if (!results[i].ok) continue;
  for (const h of (results[i].data.hits || [])) {
    if (!seen.has(h.path)) {
      seen.add(h.path);
      paths.push(h.path);
    }
  }
}

const todoRes = results[queries.length];
const openTodos = todoRes.ok
  ? (todoRes.data.todos || []).filter(t => !t.done_at).map(t => ({ id: t.id, title: t.title, priority: t.priority }))
  : [];

return {
  unique_paths: paths.sort(),
  open_todos: openTodos
};
`
	res := callTool(t, tools, ToolExec, map[string]any{
		"code": code,
		"args": map[string]any{
			"queries": []string{"alpha", "beta", "gamma", "alpha", "beta", "gamma", "alpha", "beta", "gamma"},
		},
	})

	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
		t.Fatalf("invalid JSON response: %v (%s)", err, res.Text)
	}
	if !env.OK {
		t.Fatalf("expected ok=true, got error=%q", env.Error)
	}
	if env.Stats.Calls != 10 || env.Stats.FailedCalls != 0 || env.Stats.Truncated {
		t.Fatalf("unexpected stats: %+v", env.Stats)
	}
	mb.mu.Lock()
	maxSeen := mb.maxSeen
	mb.mu.Unlock()
	if maxSeen < 2 || maxSeen > MaxConcurrency {
		t.Fatalf("expected concurrency in [2, %d], observed peak %d", MaxConcurrency, maxSeen)
	}

	resultMap, ok := env.Result.(map[string]any)
	if !ok {
		t.Fatalf("expected object result, got %T", env.Result)
	}
	paths := resultMap["unique_paths"].([]any)
	if len(paths) != 4 {
		t.Fatalf("want 4 deduplicated KB paths, got %v", paths)
	}
	openTodos := resultMap["open_todos"].([]any)
	if len(openTodos) != 2 {
		t.Fatalf("want 2 open todos, got %v", openTodos)
	}
}

func TestCodemodeExecSingleCallFailureIsolation(t *testing.T) {
	now := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	mb := &mockBackend{
		failQueries: map[string]error{"broken": errors.New("upstream index temporarily unavailable")},
		failTodos:   map[string]error{"todo_missing": errors.New("not found")},
		kbHits: map[string][]wire.KBHit{
			"healthy": {{Path: "docs/ok.md", Line: "Healthy hit"}},
		},
		todos: []ext.Todo{
			{ID: "todo_ok", Title: "Healthy task", CreatedAt: now, UpdatedAt: now},
		},
	}
	tools := &codeModeTools{backend: mb}

	code := `
const out = batch([
  { api: "kb.search", params: { query: "healthy" } },
  { api: "kb.search", params: { query: "broken" } },
  { api: "todos.get", params: { id: "todo_missing" } },
  { api: "todos.get", params: { id: "todo_ok" } }
]);
return {
  succeeded: out.filter(x => x.ok).map(x => x.api),
  failed: out.filter(x => !x.ok).map(x => ({ api: x.api, error: x.error }))
};
`
	res := callTool(t, tools, ToolExec, map[string]any{"code": code})
	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !env.OK {
		t.Fatalf("batch failure should be isolated, got ok=false err=%q", env.Error)
	}
	if env.Stats.Calls != 4 || env.Stats.FailedCalls != 2 || len(env.Errors) != 2 {
		t.Fatalf("expected 4 calls / 2 failures, got stats=%+v errors=%+v", env.Stats, env.Errors)
	}
	m := env.Result.(map[string]any)
	if len(m["succeeded"].([]any)) != 2 || len(m["failed"].([]any)) != 2 {
		t.Fatalf("unexpected partial results: %+v", m)
	}
}

func TestCodemodeExecCallBudgetEnforced(t *testing.T) {
	mb := &mockBackend{
		kbHits: map[string][]wire.KBHit{
			"q": {{Path: "docs/a.md", Line: "line"}},
		},
	}
	tools := &codeModeTools{backend: mb}

	// Request 6 calls in a batch with max_calls=3.
	code := `
const tasks = [];
for (let i = 0; i < 6; i++) {
  tasks.push({ api: "kb.search", params: { query: "q" } });
}
const out = batch(tasks);
return {
  ok_count: out.filter(x => x.ok).length,
  budget_errors: out.filter(x => !x.ok && x.error.indexOf("budget exceeded") >= 0).length
};
`
	res := callTool(t, tools, ToolExec, map[string]any{
		"code":      code,
		"max_calls": 3,
	})
	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !env.OK {
		t.Fatalf("expected ok=true with isolated budget errors, got err=%q", env.Error)
	}
	if mb.calls.Load() != 3 {
		t.Fatalf("backend must never be called more than max_calls (3), got %d", mb.calls.Load())
	}
	m := env.Result.(map[string]any)
	if int(m["ok_count"].(float64)) != 3 || int(m["budget_errors"].(float64)) != 3 {
		t.Fatalf("expected 3 ok and 3 budget errors, got %+v", m)
	}
}

func TestCodemodeExecTimeoutInterrupt(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}
	start := time.Now()
	res := callTool(t, tools, ToolExec, map[string]any{
		"code":       "while (true) {}",
		"timeout_ms": 150,
	})
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("infinite loop did not interrupt promptly: elapsed=%v", elapsed)
	}
	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if env.OK {
		t.Fatalf("expected ok=false on timeout, got %+v", env)
	}
	if !strings.Contains(env.Error, "timed out") {
		t.Fatalf("expected timeout error message, got %q", env.Error)
	}
}

func TestCodemodeExecOutputTruncationValidJSON(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	cases := []struct {
		name     string
		code     string
		maxBytes int
	}{
		{
			name: "large_array_default_8kib",
			code: `
const items = [];
for (let i = 0; i < 400; i++) {
  items.push({ id: "item_" + i, title: "Synthetic document entry number " + i, summary: "x".repeat(80) });
}
return items;
`,
			maxBytes: 8192,
		},
		{
			name: "large_object_custom_2kib",
			code: `
const rows = [];
for (let i = 0; i < 120; i++) {
  rows.push({ id: "r" + i, note: "Synthetic payload text ".repeat(5) });
}
return { rows, blob: "A".repeat(4000) };
`,
			maxBytes: 2048,
		},
		{
			name:     "large_string_small_512b",
			code:     `return "SyntheticText_".repeat(500);`,
			maxBytes: 512,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, tools, ToolExec, map[string]any{
				"code":             tc.code,
				"max_output_bytes": tc.maxBytes,
			})
			raw := []byte(res.Text)
			if len(raw) > tc.maxBytes {
				t.Fatalf("output %d bytes exceeds cap %d bytes", len(raw), tc.maxBytes)
			}
			if !json.Valid(raw) {
				t.Fatalf("truncated output is not valid JSON: %s", res.Text)
			}
			var env ExecResponse
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatalf("unmarshal truncated output: %v", err)
			}
			if !env.OK || !env.Stats.Truncated {
				t.Fatalf("expected ok=true and truncated=true, got %+v", env.Stats)
			}
			if env.Stats.OriginalOutputBytes <= tc.maxBytes {
				t.Fatalf("expected original_output_bytes > %d, got %d", tc.maxBytes, env.Stats.OriginalOutputBytes)
			}
			if env.Stats.OutputBytes != len(raw) {
				t.Fatalf("stats.output_bytes=%d does not match len(raw)=%d", env.Stats.OutputBytes, len(raw))
			}
		})
	}
}

func TestCodemodeExecSandboxIsolation(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	// Verify dangerous host globals are absent and no state leaks between runs.
	code1 := `
globalThis.leaked_secret = "should_not_persist";
return {
  require: typeof require,
  process: typeof process,
  fs: typeof fs,
  fetch: typeof fetch,
  xhr: typeof XMLHttpRequest,
  ws: typeof WebSocket,
  os: typeof os
};
`
	res1 := callTool(t, tools, ToolExec, map[string]any{"code": code1})
	var env1 ExecResponse
	if err := json.Unmarshal([]byte(res1.Text), &env1); err != nil {
		t.Fatal(err)
	}
	if !env1.OK {
		t.Fatalf("isolation probe failed: %q", env1.Error)
	}
	m := env1.Result.(map[string]any)
	for k, v := range m {
		if v != "undefined" {
			t.Fatalf("sandbox leaked global %q: typeof=%v", k, v)
		}
	}

	// Second call must run in a brand-new VM without leaked_secret.
	res2 := callTool(t, tools, ToolExec, map[string]any{
		"code": `return { leaked: typeof globalThis.leaked_secret };`,
	})
	var env2 ExecResponse
	if err := json.Unmarshal([]byte(res2.Text), &env2); err != nil {
		t.Fatal(err)
	}
	if env2.Result.(map[string]any)["leaked"] != "undefined" {
		t.Fatalf("state leaked across VM runs: %+v", env2.Result)
	}
}

func TestCodemodeManifestAndUnknownContribution(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}
	rawParams, _ := json.Marshal(wire.MCPToolCallParams{Contribution: "codemode_unknown"})
	_, err := tools.call(context.Background(), rawParams)
	var coded *ext.Error
	if !errors.As(err, &coded) || coded.Code != wire.ErrorCodeNoContribution {
		t.Fatalf("want no_contribution error, got %v", err)
	}

	var m struct {
		ID           string   `json:"id"`
		OffByDefault []string `json:"off_by_default"`
		Permissions  struct {
			Hub []string `json:"hub"`
		} `json:"permissions"`
		Contributes struct {
			MCPTools []struct {
				ID     string `json:"id"`
				Access string `json:"access"`
				Agents bool   `json:"agents"`
			} `json:"mcp_tools"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(authorManifest, &m); err != nil {
		t.Fatalf("unmarshal authorManifest: %v", err)
	}
	if m.ID != "code-mode" {
		t.Fatalf("id = %q, want code-mode", m.ID)
	}
	if len(m.Permissions.Hub) != 2 || m.Permissions.Hub[0] != "kb.read" || m.Permissions.Hub[1] != "todos.read" {
		t.Fatalf("unexpected hub scopes: %v", m.Permissions.Hub)
	}
	if len(m.OffByDefault) != 2 {
		t.Fatalf("expected both mcp_tools off_by_default, got %v", m.OffByDefault)
	}
	for _, tool := range m.Contributes.MCPTools {
		if tool.Access != "read" || tool.Agents {
			t.Fatalf("tool %s must be access=read and agents=false, got access=%s agents=%v", tool.ID, tool.Access, tool.Agents)
		}
	}
}

func TestExttestMCPConformance(t *testing.T) {
	exttest.CheckMCPTools(t, manifest, exttest.Serve(t, program()))
}
