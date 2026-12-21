# code-mode

Cross-runtime read-only Code Mode extension for Persona.

`code-mode` exposes two standard read-only MCP tools—`codemode_search` and `codemode_exec`—so any MCP-capable runtime (Claude Code, Codex, Antigravity, etc.) can execute bounded JavaScript inside a constrained in-process `goja` VM, query authorized Persona read APIs concurrently, filter/deduplicate/aggregate locally, and return compact valid JSON (<= 8 KiB) without losing recall to MCP proxy truncation.

## Scope & Security Boundaries

- **Zero Persona Core changes**: pure standalone external extension (`on_call`, single Go binary with embedded pure-Go `goja` JS runtime).
- **Off by default**: both `mcp_tools/codemode_search` and `mcp_tools/codemode_exec` are listed in `off_by_default`, and `agents` is explicitly `false` (assistant conversations only; not exposed to coding agents).
- **Minimal read-only permissions**: `permissions.hub` requests only `["kb.read", "todos.read"]`. No write scopes, no network egress, no filesystem access, no shell/process execution.
- **Constrained in-process VM per call**: every `codemode_exec` creates a brand-new `goja` runtime with no filesystem, network, environment variables, OS process, dynamic `import`/`require`, or Go error/struct exposure (`args` is frozen and non-writable; Hub errors are sanitized to plain JS `Error` objects with `{code, message}`). Note that this is in-process JS capability isolation with bounded export/depth/size limits rather than OS-level hard memory/cgroup isolation.
- **Execution guardrails**:
  - Cooperative in-process timeout: default `25s`, max `60s` via `vm.Interrupt` + `context.WithTimeout` (active through Promise resolution and result export; note that `goja` native Go built-ins cannot be preempted mid-call by `Interrupt`, so this is cooperative cancellation rather than an OS-level hard wall-clock/cgroup cutoff).
  - Hub API call budget: default `32`, hard cap `32` calls per execution; `batch(...)` / `parallel(...)` accepts at most `32` tasks and runs on a fixed `6`-worker pool that stops pulling remaining tasks once budget is exhausted or context is cancelled.
  - Bounded JS export: depth <= `16`, <= `2000` elements/keys per container, <= `10000` total nodes, <= `256 KiB` per string, <= `1 MiB` total export bytes, with cycle and NaN/Infinity rejection.
  - Output size cap: default `8192` bytes (hard cap `8 KiB`, min `512 B`); oversized results and error envelopes are structurally trimmed by actual encoded JSON bytes into valid JSON with `stats.truncated: true` and original counts preserved.

## Available Sandbox APIs

- `kb.search({query, messages?, limit?})` — search knowledge base lines (`kb.search` RPC)
- `kb.get({kind, id, recent_chars?})` — read one KB entity and recent messages (`kb.get` RPC)
- `kb.list({kind, tag?, limit?, offset?, since?, body_state?, include_untitled?})` — list KB entities of a kind (`kb.list` RPC)
- `kb.recent({since, until?, kinds?, limit?, offset?, by_modified?})` — read recent KB updates across kinds (`kb.recent` RPC)
- `kb.day({id, day})` — read one chat's messages for a `YYYY-MM-DD` day (`kb.day` RPC)
- `kb.owner()` — read owner name, aliases, and handles (`kb.owner` RPC)
- `todos.list({limit?, cursor?, closed_limit?}?)` — list to-dos (`GET /api/v1/todos`)
- `todos.get({id})` (or `todos.get(id)`) — read one to-do and its detail metadata (`GET /api/v1/todos/{id}`)
- `batch(tasks)` / `parallel(tasks)` — run an array of `{api, params}` descriptors concurrently (max 6 in-flight) with per-item `{ok, data|error}` isolation

## Development & Verification

```sh
go -C extensions/code-mode mod tidy
go -C extensions/code-mode test -race -run 'TestCodemode|TestExttestMCPConformance' -count=1 .
gofmt -l extensions/code-mode
python3 scripts/check-layout.py
python3 scripts/manifest.py check
./scripts/package.sh code-mode
```

Local installation after packaging:

```sh
personad extension install file:$(pwd)/dist/code-mode-0.1.0.tar.gz
```
