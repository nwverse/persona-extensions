---
name: code-mode
description: Read-only bounded JavaScript aggregation over Persona knowledge base (kb.*) and to-dos (todos.*). Use when a task needs multi-query searches, batch reads, deduplication, or structured summaries where ordinary MCP tool responses would be large or truncated. Keep small 1-2 call lookups on ordinary tools.
---

# Code Mode (Read-Only Aggregation)

Use `codemode_search` and `codemode_exec` when you need to query multiple knowledge-base entries or to-dos, join/filter/deduplicate results locally, and return a compact JSON summary without blowing up context or losing recall to MCP proxy truncation.

## When to use vs. ordinary tools

- **Use Code Mode** for:
  - Searching 3+ keywords across the knowledge base and deduplicating hits by path.
  - Multi-stage reads (e.g. `todos.list()` -> filter active/overdue -> `batch` `todos.get()`).
  - Daily/weekly briefings, cross-source progress summaries, or any read whose raw output would exceed a few kilobytes.
- **Keep ordinary tools** for:
  - Single small lookups (1–2 calls with small output).
  - Any write, send, approval, or local filesystem/shell task (Code Mode is strictly read-only and has no filesystem, network, or shell access).

## Workflow

1. Call `codemode_search` (empty object `{}` or with `query` / `names`) if you need exact method signatures, parameter names, or budget limits.
2. Call `codemode_exec` with a concise JavaScript function body that:
   - Uses `batch([...])` (or `parallel([...])`) to run independent Hub reads concurrently (Go worker pool capped at 6 in-flight calls).
   - Checks `item.ok` on each batch entry so a single failed lookup does not abort the rest.
   - Projects only the fields needed for your answer and returns a compact object via `return { ... }`.
3. Inspect `stats.truncated` and `errors` in the JSON response: if `truncated` is `true`, narrow your projection or filter further.

## Quick example

```javascript
const searches = batch([
  { api: "kb.search", params: { query: "release", limit: 30 } },
  { api: "kb.search", params: { query: "roadmap", limit: 30 } },
  { api: "todos.list", params: { limit: 50 } }
]);

const seen = new Set();
const hits = [];
for (const res of searches.slice(0, 2)) {
  if (!res.ok) continue;
  for (const h of (res.data.hits || [])) {
    if (!seen.has(h.path)) {
      seen.add(h.path);
      hits.push({ path: h.path, line: h.line.slice(0, 120) });
    }
  }
}

const openTodos = searches[2].ok
  ? (searches[2].data.todos || [])
      .filter(t => !t.done_at && !t.cancelled_at)
      .map(t => ({ id: t.id, title: t.title, priority: t.priority || "", due_date: t.due_date || "" }))
  : [];

return {
  unique_kb_paths: hits.length,
  top_hits: hits.slice(0, 15),
  open_todos_count: openTodos.length,
  open_todos: openTodos.slice(0, 15)
};
```
