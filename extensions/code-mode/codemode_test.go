package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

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

func TestCodemodeExecExportGetterPanicAndTimeoutRecovered(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	// 1. Getter throwing during export must be recovered into a valid failure JSON
	// with a fixed pure-Go message (zero JS re-entry during recover).
	res1 := callTool(t, tools, ToolExec, map[string]any{
		"code": `return { get boom() { throw new Error("getter exploded"); } };`,
	})
	var env1 ExecResponse
	if err := json.Unmarshal([]byte(res1.Text), &env1); err != nil {
		t.Fatalf("invalid JSON after getter throw: %v (%s)", err, res1.Text)
	}
	if env1.OK || env1.Error != "script threw an exception" {
		t.Fatalf("expected fixed pure-Go exception recovery message, got %+v", env1)
	}

	// 2. Getter infinite loop during export must be interrupted by the watchdog.
	start := time.Now()
	res2 := callTool(t, tools, ToolExec, map[string]any{
		"code":       `return { get hang() { while (true) {} } };`,
		"timeout_ms": 150,
	})
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("export getter infinite loop was not interrupted promptly: %v", elapsed)
	}
	var env2 ExecResponse
	if err := json.Unmarshal([]byte(res2.Text), &env2); err != nil {
		t.Fatalf("invalid JSON after export timeout: %v (%s)", err, res2.Text)
	}
	if env2.OK || !strings.Contains(env2.Error, "timed out") {
		t.Fatalf("expected export timeout error, got %+v", env2)
	}

	// 3. Subsequent healthy call in the same process must continue working.
	res3 := callTool(t, tools, ToolExec, map[string]any{
		"code": `return { status: "healthy" };`,
	})
	var env3 ExecResponse
	if err := json.Unmarshal([]byte(res3.Text), &env3); err != nil || !env3.OK {
		t.Fatalf("subsequent call failed after recovery: err=%v env=%+v", err, env3)
	}
}

func TestCodemodeExecExportBounds(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	cases := []struct {
		name    string
		code    string
		wantSub string
	}{
		{
			name:    "sparse_huge_array",
			code:    `return new Array(1000000);`,
			wantSub: "exceeds maximum",
		},
		{
			name:    "deep_nesting",
			code:    `let o = { v: 1 }; for (let i = 0; i < 25; i++) { o = { child: o }; } return o;`,
			wantSub: "maximum depth",
		},
		{
			name:    "circular_reference",
			code:    `const o = { name: "loop" }; o.self = o; return o;`,
			wantSub: "circular reference",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, tools, ToolExec, map[string]any{"code": tc.code})
			var env ExecResponse
			if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
				t.Fatalf("invalid JSON: %v (%s)", err, res.Text)
			}
			if env.OK || !strings.Contains(env.Error, tc.wantSub) {
				t.Fatalf("want ok=false containing %q, got %+v", tc.wantSub, env)
			}
		})
	}
}

func TestCodemodeExecBatchLimitAndWorkerPoolBudget(t *testing.T) {
	mb := &mockBackend{
		delay: 10 * time.Millisecond,
		kbHits: map[string][]wire.KBHit{
			"q": {{Path: "docs/a.md", Line: "hit"}},
		},
	}
	tools := &codeModeTools{backend: mb}

	// Over MaxBatchTasks (32) must be rejected before hitting the backend, and
	// JS catch receives the sanitized batch_limit_exceeded code and message.
	resOver := callTool(t, tools, ToolExec, map[string]any{
		"code": `
const tasks = [];
for (let i = 0; i < 40; i++) tasks.push({ api: "kb.search", params: { query: "q" } });
try {
  batch(tasks);
  return { caught: false };
} catch (e) {
  return { caught: true, code: e.code, message: e.message };
}
`,
	})
	var envOver ExecResponse
	if err := json.Unmarshal([]byte(resOver.Text), &envOver); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !envOver.OK {
		t.Fatalf("expected caught batch limit error, got %+v", envOver)
	}
	overMap := envOver.Result.(map[string]any)
	if overMap["caught"] != true || overMap["code"] != "batch_limit_exceeded" || !strings.Contains(overMap["message"].(string), "exceeds maximum") {
		t.Fatalf("expected batch_limit_exceeded error, got %+v", overMap)
	}
	if mb.calls.Load() != 0 {
		t.Fatalf("backend should not be called when batch exceeds limit, got %d", mb.calls.Load())
	}

	// Within MaxBatchTasks (20) but max_calls=4: fixed worker pool stops pulling.
	resBudget := callTool(t, tools, ToolExec, map[string]any{
		"code": `
const tasks = [];
for (let i = 0; i < 20; i++) tasks.push({ api: "kb.search", params: { query: "q" } });
const out = batch(tasks);
return {
  total: out.length,
  ok_count: out.filter(x => x.ok).length,
  budget_count: out.filter(x => !x.ok && x.code === "budget_exceeded").length
};
`,
		"max_calls": 4,
	})
	var envBudget ExecResponse
	if err := json.Unmarshal([]byte(resBudget.Text), &envBudget); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !envBudget.OK {
		t.Fatalf("expected ok=true, got %+v", envBudget)
	}
	if mb.calls.Load() != 4 {
		t.Fatalf("want exactly 4 backend calls, got %d", mb.calls.Load())
	}
	m := envBudget.Result.(map[string]any)
	if int(m["total"].(float64)) != 20 || int(m["ok_count"].(float64)) != 4 || int(m["budget_count"].(float64)) != 16 {
		t.Fatalf("unexpected batch budget summary: %+v", m)
	}
}

func TestCodemodeExecGoErrorSanitizedAndArgsFrozen(t *testing.T) {
	httpErr := &ext.HubHTTPError{
		StatusCode: 500,
		Method:     http.MethodGet,
		Path:       "/api/v1/todos/secret_id",
		Code:       "upstream_unavailable",
		Message:    "todo store busy",
		Header:     http.Header{"X-Internal-Trace": {"trace-secret-999"}},
		Body:       []byte(`{"debug":"internal host diagnostic body"}`),
	}
	mb := &mockBackend{
		failTodos: map[string]error{"todo_err": httpErr},
	}
	tools := &codeModeTools{backend: mb}

	// Direct call must throw a plain JS Error with sanitized code/message and no Go internals.
	code := `
let caught = null;
try {
  todos.get({ id: "todo_err" });
} catch (e) {
  caught = {
    is_error: e instanceof Error,
    code: e.code || "",
    message: e.message || "",
    own_keys: Object.getOwnPropertyNames(e).sort(),
    has_header: ("Header" in e) || ("Body" in e) || ("value" in e)
  };
}
let argsReadonly = false;
try { args = { hacked: true }; } catch (e) { argsReadonly = true; }
let nestedFrozen = false;
try { args.nested.flag = false; } catch (e) { nestedFrozen = true; }
return { caught, argsReadonly, nestedFrozen };
`
	res := callTool(t, tools, ToolExec, map[string]any{
		"code": code,
		"args": map[string]any{"nested": map[string]any{"flag": true}},
	})
	if strings.Contains(res.Text, "trace-secret-999") || strings.Contains(res.Text, "internal host diagnostic body") {
		t.Fatalf("response leaked internal HTTP diagnostics: %s", res.Text)
	}
	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !env.OK {
		t.Fatalf("expected ok=true, got %+v", env)
	}
	m := env.Result.(map[string]any)
	caught := m["caught"].(map[string]any)
	if caught["is_error"] != true || caught["code"] != "upstream_unavailable" || caught["message"] != "todo store busy" {
		t.Fatalf("unexpected sanitized JS error: %+v", caught)
	}
	if caught["has_header"] != false {
		t.Fatalf("JS error exposed Go struct fields: %+v", caught)
	}
	if m["argsReadonly"] != true || m["nestedFrozen"] != true {
		t.Fatalf("args must be non-writable and deep-frozen: %+v", m)
	}
}

func TestCodemodeExec512ByteBudgetEscapingAndKeyCollision(t *testing.T) {
	// 1. 120 ASCII '<' chars, control chars + quotes/backslashes, and multi-byte UTF-8 under 512 B budget.
	errorCases := []struct {
		name string
		err  string
	}{
		{"angle_brackets_120", strings.Repeat("<", 120)},
		{"control_and_quotes", strings.Repeat("\x00\"\\", 150)},
		{"cjk_long_error", strings.Repeat("错误详情超长测试", 80)},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := marshalBounded(ExecResponse{
				OK:    false,
				Error: tc.err,
				Stats: ExecStats{Calls: 1, FailedCalls: 1, MaxCalls: 32},
			}, 512)
			if err != nil {
				t.Fatalf("marshalBounded failed: %v", err)
			}
			if len(b) > 512 {
				t.Fatalf("encoded length %d exceeds 512 byte budget: %s", len(b), string(b))
			}
			if !json.Valid(b) || !utf8.Valid(b) {
				t.Fatalf("output must be valid JSON and UTF-8: %s", string(b))
			}
			var decoded ExecResponse
			if err := json.Unmarshal(b, &decoded); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if decoded.Stats.OutputBytes != len(b) {
				t.Fatalf("stats.output_bytes=%d != len(b)=%d", decoded.Stats.OutputBytes, len(b))
			}
		})
	}

	// 2. Object with a field named "keys" must not collide with top-level object key count.
	b, err := marshalBounded(ExecResponse{
		OK: true,
		Result: map[string]any{
			"keys":  []string{"k1", "k2", "k3", "k4", "k5"},
			"other": strings.Repeat("Z", 3000),
		},
		Stats: ExecStats{MaxCalls: 32},
	}, 512)
	if err != nil {
		t.Fatalf("marshalBounded failed: %v", err)
	}
	if len(b) > 512 || !json.Valid(b) {
		t.Fatalf("invalid or oversized JSON (%d bytes): %s", len(b), string(b))
	}
	var decoded ExecResponse
	if err := json.Unmarshal(b, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !decoded.Stats.Truncated {
		t.Fatalf("expected truncated=true, got %+v", decoded.Stats)
	}
	if decoded.Stats.OriginalKeyCount != 2 {
		t.Fatalf("expected original_key_count=2, got %d", decoded.Stats.OriginalKeyCount)
	}
	if decoded.Stats.OriginalCounts["keys"] != 5 {
		t.Fatalf("expected original_counts['keys']=5, got %+v", decoded.Stats.OriginalCounts)
	}
}

func TestCodemodeExecHostileThrowAndRejectionSafe(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	cases := []struct {
		name string
		code string
	}{
		{
			name: "hostile_toString_and_message_throw",
			code: `throw { get message() { throw new Error("nested msg"); }, toString() { throw new Error("nested str"); } };`,
		},
		{
			name: "hostile_export_getter_throws_hostile_object",
			code: `return { get boom() { throw { get message() { throw new Error("nested"); }, toString() { throw new Error("nested"); } }; } };`,
		},
		{
			name: "sparse_array_rejection_bounded",
			code: `throw new Array(100000000);`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, tools, ToolExec, map[string]any{"code": tc.code})
			if !json.Valid([]byte(res.Text)) {
				t.Fatalf("invalid JSON response: %s", res.Text)
			}
			var env ExecResponse
			if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if env.OK || env.Error == "" {
				t.Fatalf("expected ok=false with safe error message, got %+v", env)
			}
		})
	}

	// Verify the same process remains healthy after hostile exception recovery.
	healthy := callTool(t, tools, ToolExec, map[string]any{"code": `return { ok: 1 };`})
	var env ExecResponse
	if err := json.Unmarshal([]byte(healthy.Text), &env); err != nil || !env.OK {
		t.Fatalf("process unhealthy after hostile throw recovery: err=%v env=%+v", err, env)
	}
}

func TestCodemodeExecUnknownTransportErrorNoURLLeak(t *testing.T) {
	transportErr := &url.Error{
		Op:  "Get",
		URL: "http://198.51.100.42:18660/api/v1/todos?token=synth-secret",
		Err: errors.New("dial tcp 198.51.100.42:18660: connection refused"),
	}
	mb := &mockBackend{
		failTodos:   map[string]error{"todo_net": transportErr},
		failQueries: map[string]error{"net": transportErr},
	}
	tools := &codeModeTools{backend: mb}

	code := `
let directErr = null;
try {
  todos.get({ id: "todo_net" });
} catch (e) {
  directErr = { code: e.code || "", message: e.message || "" };
}
const b = batch([{ api: "kb.search", params: { query: "net" } }]);
return { directErr, batchErr: b[0] };
`
	res := callTool(t, tools, ToolExec, map[string]any{"code": code})
	for _, forbidden := range []string{"198.51.100.42", "18660", "/api/v1/todos", "synth-secret", "connection refused"} {
		if strings.Contains(res.Text, forbidden) {
			t.Fatalf("response leaked transport detail %q: %s", forbidden, res.Text)
		}
	}
	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil || !env.OK {
		t.Fatalf("unexpected response: err=%v env=%+v", err, env)
	}
	m := env.Result.(map[string]any)
	d := m["directErr"].(map[string]any)
	if d["code"] != "hub_transport_error" || d["message"] != "hub request failed" {
		t.Fatalf("unexpected direct transport error: %+v", d)
	}
	b := m["batchErr"].(map[string]any)
	if b["ok"] != false || b["code"] != "hub_transport_error" || b["error"] != "hub request failed" {
		t.Fatalf("unexpected batch transport error: %+v", b)
	}
}

func TestCodemodeExecExportBuiltinsDateMapSetUint8Array(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	res := callTool(t, tools, ToolExec, map[string]any{
		"code": `
return {
  when: new Date("2026-01-15T10:00:00Z"),
  counts: new Map([["open", 3]]),
  tags: new Set(["example"]),
  scores: new Uint8Array([2, 4])
};
`,
	})
	var env ExecResponse
	if err := json.Unmarshal([]byte(res.Text), &env); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, res.Text)
	}
	if !env.OK {
		t.Fatalf("expected ok=true, got %+v", env)
	}
	m := env.Result.(map[string]any)
	whenStr, ok := m["when"].(string)
	if !ok || !strings.HasPrefix(whenStr, "2026-01-15") {
		t.Fatalf("expected RFC3339 date string, got %#v", m["when"])
	}
	if m["scores"] != "AgQ=" {
		t.Fatalf("expected Uint8Array base64 'AgQ=', got %#v", m["scores"])
	}
	tags, ok := m["tags"].([]any)
	if !ok || len(tags) != 1 || tags[0] != "example" {
		t.Fatalf("expected Set ['example'], got %#v", m["tags"])
	}
	counts, ok := m["counts"].([]any)
	if !ok || len(counts) != 1 {
		t.Fatalf("expected Map [['open', 3]], got %#v", m["counts"])
	}
	pair := counts[0].([]any)
	if pair[0] != "open" || int(pair[1].(float64)) != 3 {
		t.Fatalf("unexpected Map entry: %#v", pair)
	}

	// Oversized Uint8Array must be rejected by export budget.
	resBig := callTool(t, tools, ToolExec, map[string]any{
		"code": `return new Uint8Array(300000);`,
	})
	var envBig ExecResponse
	if err := json.Unmarshal([]byte(resBig.Text), &envBig); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if envBig.OK || !strings.Contains(envBig.Error, "exceeds maximum") {
		t.Fatalf("expected oversized Uint8Array rejection, got %+v", envBig)
	}
}

func TestCodemodeExecRecoverZeroGetterCallsAndLongStringRejection(t *testing.T) {
	mb := &mockBackend{
		kbHits: map[string][]wire.KBHit{"probe": {{Path: "a", Line: "b"}}},
	}
	tools := &codeModeTools{backend: mb}

	// 1. Export getter throws an object whose `message` and `toString` call kb.search:
	// recover() must NEVER invoke any JS accessor (getterCalls == 0).
	res1 := callTool(t, tools, ToolExec, map[string]any{
		"code": `
const hostile = {
  get message() { kb.search({ query: "probe" }); return "should-never-run"; },
  toString() { kb.search({ query: "probe" }); return "should-never-run"; }
};
return { get boom() { throw hostile; } };
`,
	})
	var env1 ExecResponse
	if err := json.Unmarshal([]byte(res1.Text), &env1); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if env1.OK || env1.Error != "script threw an exception" {
		t.Fatalf("expected fixed recover message, got %+v", env1)
	}
	if mb.calls.Load() != 0 {
		t.Fatalf("recover() invoked user JS accessor: getterCalls=%d, want 0", mb.calls.Load())
	}

	// 2. Promise rejection with hostile object: safeRejectionMessage must NEVER call message/toString (getterCalls == 0).
	res2 := callTool(t, tools, ToolExec, map[string]any{
		"code": `
throw {
  get message() { kb.search({ query: "probe" }); return "should-never-run"; },
  toString() { kb.search({ query: "probe" }); return "should-never-run"; }
};
`,
	})
	var env2 ExecResponse
	if err := json.Unmarshal([]byte(res2.Text), &env2); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if env2.OK || !strings.Contains(env2.Error, "promise rejected") {
		t.Fatalf("expected fixed promise rejected summary, got %+v", env2)
	}
	if mb.calls.Load() != 0 {
		t.Fatalf("safeRejectionMessage invoked user JS accessor: getterCalls=%d, want 0", mb.calls.Load())
	}

	// 3. Long primitive string rejection (> 512 UTF-16 code units) must return bounded summary.
	res3 := callTool(t, tools, ToolExec, map[string]any{
		"code": `throw "L".repeat(2000);`,
	})
	var env3 ExecResponse
	if err := json.Unmarshal([]byte(res3.Text), &env3); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if env3.OK || !strings.Contains(env3.Error, "exceeds 512") {
		t.Fatalf("expected bounded long-string rejection summary, got %+v", env3)
	}
}

func TestCodemodeExecFakeDateProtoAndShadowedBuiltins(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	// 1. Object.create(Date.prototype) must NOT hit native Date Export(); it must
	// serialize as a bounded plain object.
	resFakeDate := callTool(t, tools, ToolExec, map[string]any{
		"code": `
const fake = Object.create(Date.prototype);
fake.label = "not-a-native-date";
return fake;
`,
	})
	var envDate ExecResponse
	if err := json.Unmarshal([]byte(resFakeDate.Text), &envDate); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !envDate.OK {
		t.Fatalf("expected ok=true for fake Date prototype object, got %+v", envDate)
	}
	dateMap, ok := envDate.Result.(map[string]any)
	if !ok || dateMap["label"] != "not-a-native-date" {
		t.Fatalf("expected plain object {label:'not-a-native-date'}, got %#v", envDate.Result)
	}

	// 2. Shadowed instance forEach / size / length on Set, Map, and Uint8Array must be ignored
	// in favor of pristine pre-cached built-ins.
	resShadow := callTool(t, tools, ToolExec, map[string]any{
		"code": `
const s = new Set(["a", "b"]);
Object.defineProperty(s, "forEach", { value: () => { throw new Error("shadowed"); } });
Object.defineProperty(s, "size", { value: 999999 });

const m = new Map([["k", 1]]);
Object.defineProperty(m, "forEach", { value: () => { throw new Error("shadowed"); } });
Object.defineProperty(m, "size", { value: 999999 });

const u = new Uint8Array([2, 4]);
Object.defineProperty(u, "length", { value: 999999 });
Object.defineProperty(u, "byteLength", { value: 999999 });

return { s, m, u };
`,
	})
	var envShadow ExecResponse
	if err := json.Unmarshal([]byte(resShadow.Text), &envShadow); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if !envShadow.OK {
		t.Fatalf("expected shadowed built-ins to export cleanly via pristine methods, got %+v", envShadow)
	}
	sm := envShadow.Result.(map[string]any)
	if sm["u"] != "AgQ=" {
		t.Fatalf("expected Uint8Array 'AgQ=', got %#v", sm["u"])
	}
	if len(sm["s"].([]any)) != 2 || len(sm["m"].([]any)) != 1 {
		t.Fatalf("unexpected Set/Map export with shadowed properties: %+v", sm)
	}

	// 3. Uint8Array with raw byteLen=200000 (< 256 KiB) whose base64 expands to 266668 B (> 256 KiB)
	// must be rejected before allocation/encoding.
	resBase64Cap := callTool(t, tools, ToolExec, map[string]any{
		"code": `return new Uint8Array(200000);`,
	})
	var envCap ExecResponse
	if err := json.Unmarshal([]byte(resBase64Cap.Text), &envCap); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if envCap.OK || !strings.Contains(envCap.Error, "base64 length exceeds maximum") {
		t.Fatalf("expected base64 length cap rejection for 200000-byte Uint8Array, got %+v", envCap)
	}
}

func TestCodemodeExecSymbolBigIntRejectionAndBuiltinSubclasses(t *testing.T) {
	tools := &codeModeTools{backend: &mockBackend{}}

	// 1. Symbol and BigInt rejections must return fixed safe summaries without calling String().
	resSym := callTool(t, tools, ToolExec, map[string]any{"code": `throw Symbol("secret");`})
	var envSym ExecResponse
	if err := json.Unmarshal([]byte(resSym.Text), &envSym); err != nil {
		t.Fatalf("invalid JSON for symbol rejection: %v", err)
	}
	if envSym.OK || !strings.Contains(envSym.Error, "promise rejected (symbol)") {
		t.Fatalf("expected fixed symbol rejection summary, got %+v", envSym)
	}

	resBigInt := callTool(t, tools, ToolExec, map[string]any{"code": `throw (1n << 10000n);`})
	var envBigInt ExecResponse
	if err := json.Unmarshal([]byte(resBigInt.Text), &envBigInt); err != nil {
		t.Fatalf("invalid JSON for bigint rejection: %v", err)
	}
	if envBigInt.OK || !strings.Contains(envBigInt.Error, "promise rejected (bigint)") {
		t.Fatalf("expected fixed bigint rejection summary, got %+v", envBigInt)
	}

	// 2. Subclasses of Set and Map must export cleanly via prototype-chain lookup.
	resSub := callTool(t, tools, ToolExec, map[string]any{
		"code": `
class MySet extends Set {}
class MyMap extends Map {}
return {
  s: new MySet(["x", "y"]),
  m: new MyMap([["k", 42]])
};
`,
	})
	var envSub ExecResponse
	if err := json.Unmarshal([]byte(resSub.Text), &envSub); err != nil {
		t.Fatalf("invalid JSON for subclasses: %v", err)
	}
	if !envSub.OK {
		t.Fatalf("expected ok=true for Set/Map subclasses, got %+v", envSub)
	}
	subMap := envSub.Result.(map[string]any)
	if len(subMap["s"].([]any)) != 2 || len(subMap["m"].([]any)) != 1 {
		t.Fatalf("unexpected subclass export: %+v", subMap)
	}
}
