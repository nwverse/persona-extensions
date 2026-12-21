package main

import (
	"slices"
	"strings"
)

// SearchRequest is the input for codemode_search.
type SearchRequest struct {
	Query string   `json:"query,omitempty"`
	Names []string `json:"names,omitempty"`
}

// APISpec describes one read-only API exposed inside codemode_exec.
type APISpec struct {
	Name        string            `json:"name"`
	Scope       string            `json:"scope"`
	Signature   string            `json:"signature"`
	Description string            `json:"description"`
	Params      map[string]string `json:"params,omitempty"`
	Returns     string            `json:"returns"`
	Example     string            `json:"example"`
}

// BudgetLimits documents the hard guardrails enforced by codemode_exec.
type BudgetLimits struct {
	DefaultTimeoutMS      int `json:"default_timeout_ms"`
	MaxTimeoutMS          int `json:"max_timeout_ms"`
	DefaultMaxCalls       int `json:"default_max_calls"`
	MaxCallsCap           int `json:"max_calls_cap"`
	MaxConcurrency        int `json:"max_concurrency"`
	DefaultMaxOutputBytes int `json:"default_max_output_bytes"`
	MaxOutputBytesCap     int `json:"max_output_bytes_cap"`
}

// SearchResponse is the JSON payload returned by codemode_search.
type SearchResponse struct {
	SchemaVersion int          `json:"schema_version"`
	Sandbox       string       `json:"sandbox"`
	Limits        BudgetLimits `json:"limits"`
	APIs          []APISpec    `json:"apis"`
	Notes         []string     `json:"notes"`
}

var apiCatalog = []APISpec{
	{
		Name:        "kb.search",
		Scope:       "kb.read",
		Signature:   "kb.search({ query, messages?, limit? })",
		Description: "Search knowledge base lines matching query (messages included unless messages is false).",
		Params: map[string]string{
			"query":    "string (required, non-blank)",
			"messages": "boolean (optional, default true)",
			"limit":    "integer (optional, 0 uses hub default 40)",
		},
		Returns: "{ hits: [{ path, line }] }",
		Example: `const res = kb.search({ query: "release", limit: 30 });`,
	},
	{
		Name:        "kb.get",
		Scope:       "kb.read",
		Signature:   "kb.get({ kind, id, recent_chars? })",
		Description: "Fetch one knowledge base entity by kind and id, with optional recent messages.",
		Params: map[string]string{
			"kind":         "string (required, e.g. 'projects', 'topics', 'people', 'chats', 'docs')",
			"id":           "string (required)",
			"recent_chars": "integer (optional, 0 omits recent text)",
		},
		Returns: "{ detail: { kind, id, path, meta, summary, log, recent, links, ... } }",
		Example: `const doc = kb.get({ kind: "projects", id: "alpha", recent_chars: 0 });`,
	},
	{
		Name:        "kb.list",
		Scope:       "kb.read",
		Signature:   "kb.list({ kind, tag?, limit?, offset?, since?, body_state?, include_untitled? })",
		Description: "List ranked knowledge base entities of one kind, paginated via next_offset.",
		Params: map[string]string{
			"kind":             "string (required)",
			"tag":              "string (optional)",
			"limit":            "integer (optional, 0 uses hub default 30)",
			"offset":           "integer (optional)",
			"since":            "RFC 3339 string (optional)",
			"body_state":       "string[] (optional)",
			"include_untitled": "boolean (optional)",
		},
		Returns: "{ items: [...], tags: [...], total, next_offset? }",
		Example: `const page = kb.list({ kind: "projects", limit: 20 });`,
	},
	{
		Name:        "kb.recent",
		Scope:       "kb.read",
		Signature:   "kb.recent({ since, until?, kinds?, limit?, offset?, by_modified? })",
		Description: "Read recent knowledge base updates across kinds in [since, until), newest first.",
		Params: map[string]string{
			"since":       "RFC 3339 string (required)",
			"until":       "RFC 3339 string (optional, default now)",
			"kinds":       "string[] (optional)",
			"limit":       "integer (optional, 0 uses hub default 50)",
			"offset":      "integer (optional)",
			"by_modified": "boolean (optional)",
		},
		Returns: "{ items: [...], total, next_offset? }",
		Example: `const feed = kb.recent({ since: "2026-01-01T00:00:00Z", limit: 20 });`,
	},
	{
		Name:        "kb.day",
		Scope:       "kb.read",
		Signature:   "kb.day({ id, day })",
		Description: "Read one chat's messages for a single YYYY-MM-DD day.",
		Params: map[string]string{
			"id":  "string (required, chat id)",
			"day": "string (required, YYYY-MM-DD)",
		},
		Returns: "{ day, messages: [{ n, text, ... }], prev, next, sent_origin }",
		Example: `const day = kb.day({ id: "chat-1", day: "2026-01-15" });`,
	},
	{
		Name:        "kb.owner",
		Scope:       "kb.read",
		Signature:   "kb.owner()",
		Description: "Read the owner's name, aliases, and cross-source handles.",
		Returns:     "{ name, aliases: [...], handles: [...] }",
		Example:     `const owner = kb.owner();`,
	},
	{
		Name:        "todos.list",
		Scope:       "todos.read",
		Signature:   "todos.list({ limit?, cursor?, closed_limit? }?)",
		Description: "List to-dos visible to this extension, with counts and optional pagination.",
		Params: map[string]string{
			"limit":        "integer (optional, enables paged mode)",
			"cursor":       "string (optional, pagination cursor)",
			"closed_limit": "integer (optional, bounds closed rows)",
		},
		Returns: "{ todos: [...], counts: {...}, partial?, next_cursor?, has_more? }",
		Example: `const list = todos.list({ limit: 50, closed_limit: 10 });`,
	},
	{
		Name:        "todos.get",
		Scope:       "todos.read",
		Signature:   "todos.get({ id }) or todos.get(id)",
		Description: "Fetch one to-do and its optional detail metadata (rounds, recap, results).",
		Params: map[string]string{
			"id": "string (required)",
		},
		Returns: "{ todo: {...}, rounds?, rounds_total?, recap?, results? }",
		Example: `const detail = todos.get({ id: "todo_123" });`,
	},
	{
		Name:        "batch",
		Scope:       "runtime",
		Signature:   "batch([{ api, params? }, ...])  (alias: parallel(...))",
		Description: "Run multiple read-only API calls concurrently in Go (capped at 6 in-flight). Each item resolves to { ok: true, api, data } or { ok: false, api, error } without aborting other items.",
		Params: map[string]string{
			"tasks": "Array<{ api: string, params?: object }> (required)",
		},
		Returns: "Array<{ ok: boolean, api: string, data?: any, error?: string }>",
		Example: `const out = batch([{ api: "kb.search", params: { query: "ops" } }, { api: "todos.list", params: { limit: 20 } }]);`,
	},
}

func searchCatalog(req SearchRequest) SearchResponse {
	query := strings.ToLower(strings.TrimSpace(req.Query))
	nameSet := make(map[string]struct{}, len(req.Names))
	for _, n := range req.Names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" {
			nameSet[n] = struct{}{}
		}
	}

	matched := make([]APISpec, 0, len(apiCatalog))
	for _, api := range apiCatalog {
		if len(nameSet) > 0 {
			nameLower := strings.ToLower(api.Name)
			_, exact := nameSet[nameLower]
			if !exact && !(nameLower == "batch" && hasKey(nameSet, "parallel")) {
				continue
			}
		}
		if query != "" {
			haystack := strings.ToLower(api.Name + " " + api.Scope + " " + api.Signature + " " + api.Description)
			if query == "parallel" && api.Name == "batch" {
				// allow searching for the parallel alias
			} else if !strings.Contains(haystack, query) {
				continue
			}
		}
		matched = append(matched, api)
	}

	return SearchResponse{
		SchemaVersion: 1,
		Sandbox:       "in-process constrained goja ES runtime (fresh VM per call; no fs, network, shell, env, or imports; bounded export depth/size)",
		Limits: BudgetLimits{
			DefaultTimeoutMS:      int(DefaultTimeout.Milliseconds()),
			MaxTimeoutMS:          int(MaxTimeout.Milliseconds()),
			DefaultMaxCalls:       DefaultMaxCalls,
			MaxCallsCap:           MaxCallsCap,
			MaxConcurrency:        MaxConcurrency,
			DefaultMaxOutputBytes: DefaultMaxOutputBytes,
			MaxOutputBytesCap:     MaxOutputBytesCap,
		},
		APIs: matched,
		Notes: []string{
			"Write a JS function body and return a compact object via `return { ... }`.",
			"Use `batch([...])` or `parallel([...])` (up to 32 tasks, fixed 6-worker pool) for concurrent reads; single-item failures return `{ ok: false, code, error }`.",
			"Keep returned JSON compact (<= 8 KiB); oversized results are structurally trimmed into valid JSON with `stats.truncated: true`.",
		},
	}
}

func hasKey(m map[string]struct{}, k string) bool {
	_, ok := m[k]
	return ok
}

func isKnownAPI(name string) bool {
	return slices.Contains([]string{
		"kb.search",
		"kb.get",
		"kb.list",
		"kb.recent",
		"kb.day",
		"kb.owner",
		"todos.list",
		"todos.get",
	}, name)
}
