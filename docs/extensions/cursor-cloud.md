# Cursor Cloud Agents

[Documentation](../README.md) · [Extension README](../../extensions/cursor-cloud/README.md)

The `cursor-cloud` extension connects Persona to the official
[Cursor Cloud Agents API v1](https://cursor.com/docs/cloud-agent/api/endpoints) (base URL `https://api.cursor.com`,
contract: the [OpenAPI 3.0.3 specification](https://cursor.com/docs/cloud-agents-openapi.yaml)). The owner can check
the connection, list models and repositories, launch an agent on a repository or pull request, read the agent and its
latest run, the run's conversation and the artifacts, send follow-ups, cancel a run and delete an agent.

Version 0.2.0 moved from the legacy v0 API to v1 and dropped v0 completely: no request goes to `/v0/*` any more.
v1 separates a durable **agent** (`ACTIVE` or `ARCHIVED`, id `bc-<uuid>`) from its **runs** (id `run-<uuid>`): every
prompt, the first one included, creates a run, and execution status (`CREATING`, `RUNNING`,
`WAITING_FOR_BACKGROUND_WORK`, `FINISHED`, `ERROR`, `CANCELLED`, `EXPIRED`), duration, the final reply, the pushed
branches and PR links live on the run. Streaming and cancellation are scoped to a run.

## Contributions

| Point | ID | What it does |
| --- | --- | --- |
| Connector | `cursorcloud` | `status`, `tools` and `actions` for the assistant (`agent_tools: cursorcloud_*`), host `cursor.com` |
| Navigation page | `cursor-cloud` | Agents grouped as active (updated in the last 24 hours / earlier), archived and other; the newest five active agents show their latest run status; a detail view with the agent, its latest run, the final reply, the run's conversation, links, refresh, stop and delete |
| Overview card | `cursor-cloud-card` | Active and archived counts over the latest 100 agents, how many of the newest three are running, and those three, each opening its Cursor page; opens the navigation page |
| Assistant skill | `skills/cursor-cloud` | How to check the connection, write a launch prompt (including translation / i18n tasks), choose the branch behaviour, follow up and treat agent output |

The connector ID has no hyphen because the SDK manifest schema requires connector IDs to match `^[a-z][a-z0-9]*$`.
Every tool is named `cursorcloud_…`: the hub keeps only a connector's tools whose names start with its ID and an
underscore and drops the rest silently. Version 0.1.0 named them `cursor_cloud_…`, so a real hub offered none of them;
0.1.1 renamed all twelve and a test holds tools, `agent_tools` and `confirm_always` to the prefix.

## Tools

Read tools run without a confirmation:

| Tool | API |
| --- | --- |
| `cursorcloud_me` | `GET /v1/me`: `apiKeyName`, `createdAt`, and for a user key `userId`, `userEmail`, `userFirstName`, `userLastName` |
| `cursorcloud_models` | `GET /v1/models`: each item's `id`, `displayName`, `description`, `aliases` and `variants` (`displayName`, `params`, `isDefault`) |
| `cursorcloud_repositories` | `GET /v1/repositories` (`items[].url`), cached for 10 minutes because Cursor allows 5 calls a minute and 30 an hour |
| `cursorcloud_list` | `GET /v1/agents` with `limit` (1–100), `cursor` and `prUrl`; shows each `AgentSummary` (`id`, `name`, `status`, `env`, `url`, `createdAt`, `updatedAt`, `latestRunId`) and `nextCursor` |
| `cursorcloud_get` | `GET /v1/agents/{id}`, then `GET /v1/agents/{id}/runs/{latestRunId}`; a failed run read is reported next to the agent instead of failing the call |
| `cursorcloud_conversation` | `GET /v1/agents/{id}/runs/{runId}/stream` for `run_id` or the agent's `latestRunId` (one `GET /v1/agents/{id}` first); see below |
| `cursorcloud_artifacts` | `GET /v1/agents/{id}/artifacts` (`items[].path`, relative such as `artifacts/screenshot.png`) |
| `cursorcloud_artifact_url` | `GET /v1/agents/{id}/artifacts/download?path=…`; returns the 15-minute presigned link for the owner to open |

Every state change is in the connector's `confirm_always`, so the owner approves each one on the phone:

| Action | API |
| --- | --- |
| `cursorcloud_launch` | `POST /v1/agents` (`CreateAgentRequest`); answers `{agent, run}` |
| `cursorcloud_followup` | `POST /v1/agents/{id}/runs` with `{prompt: {text}}`; answers `{run}` |
| `cursorcloud_stop` | `POST /v1/agents/{id}/runs/{runId}/cancel` for `run_id` or the agent's `latestRunId` (read with `GET /v1/agents/{id}`) |
| `cursorcloud_delete` | `DELETE /v1/agents/{id}` |

### Launch request

`cursorcloud_launch` sends only `CreateAgentRequest` fields:

| Tool argument | Request field |
| --- | --- |
| `prompt` | `prompt.text` |
| `model` (or the `default_model` setting) | `model: {id}`; omitted when empty or `default`, so Cursor uses the configured default |
| `repository` + `ref` (or `default_ref`) | `repos: [{url, startingRef}]` |
| `pr_url` | `repos: [{url, prUrl}]`, with `url` derived from the PR link (`https://github.com/<owner>/<repo>/pull/<n>` → `https://github.com/<owner>/<repo>`), because v1 requires `url` on the same entry |
| `name` | `name` (1–100 characters) |
| `auto_create_pr` (or `default_auto_create_pr`, default `true`) | `autoCreatePR` |
| `work_on_current_branch` | `workOnCurrentBranch`: push to `startingRef` (a `ref` is then required) or, with `pr_url`, to the PR's head branch, instead of a new `cursor/…` branch |
| `skip_reviewer_request` | `skipReviewerRequest`, only together with a pull request |

The v0 options without a v1 field (`branch_name`, `auto_branch`, `open_as_cursor_github_app`) are gone; the tool's
schema refuses them. Images, `env`, `envVars`, MCP servers, custom subagents, `mode` and webhooks are not exposed.
The confirmation shows the repository and/or pull request, the starting ref, the model, where the agent pushes,
whether a PR will be opened and the start of the prompt. The answer gives the agent ID, the run ID and status and the
**Open in Cursor** link.

A follow-up starts a new run on the same conversation. Cursor refuses it with `409 agent_busy` while a run is active
and `409 agent_archived` for an archived agent; cancelling an ended run answers `409 run_not_cancellable`. The tools
explain these codes in plain words, and an agent without a run answers that there is nothing to cancel without
sending a cancel request.

Writes are idempotent per hub `request_id`: the extension records a receipt in `write-receipts.json` in its data
directory (`0600`) with a SHA-256 digest of the parameters, never the prompt or the key. A replay returns the first
result; the same request ID with other parameters is refused. A definite 4xx answer frees the request ID; a timeout
or 5xx leaves the outcome unknown, and the extension refuses to repeat that request until the owner checks Cursor.

### Run conversation stream

`cursorcloud_conversation` and the detail page read the **run** stream, `GET /v1/agents/{id}/runs/{runId}/stream`
(`text/event-stream`). The agent-wide `GET /v1/agents/{id}/stream` stays open across runs and never closes on its own,
so it is never used. The reader:

- folds `assistant` deltas into messages, keeps one line per `tool_call` (`callId`, `name`, `status`), records
  `status`, keeps `error` events, and skips `thinking`, `heartbeat` and `interaction_update`;
- stops at `result` (keeping its `status`, `text` and `git`) or `done`;
- otherwise stops at the first of: end of stream, 8 seconds in total, 2 seconds without a byte, 4,000 events or
  2 MiB (the page uses 4 seconds, 1.5 seconds, 2,000 events and 1 MiB), and closes the connection;
- never waits for the HTTP client's 60-second timeout: the total and idle budgets run on their own context.

The answer shows the latest `limit` messages (default 20, at most 100, each clipped), the run status, and whether the
run is still going or the read was cut short (time, idle, events, size, or the stream closed before `done`). A
`410 stream_expired` falls back to `GET /v1/agents/{id}/runs/{runId}` and its final reply.

## Setup guide and settings check

The manifest declares a `setup_guide` (nwverse/persona#18435, hence `engines.persona >=202611291340`) that the
settings page shows above the form: create a user API key in the
[Cursor dashboard](https://cursor.com/dashboard?tab=integrations) under API Keys (a fine-grained key needs the Cloud
Agents API permission and the repositories to work on) or use a team service account key, grant GitHub repository
access there, paste the key under **Connection › Cursor API Key** (`section: connection`, `hint: last4`), and
optionally adjust the defaults, with a link to the [API docs](https://cursor.com/docs/cloud-agent/api/endpoints).

With `settings_check: true` the hub asks the program before saving (`settings.check`). The hub sends the
configuration and every secret as the change would leave them, the saved key included when only the configuration
changes. The program:

- refuses a malformed `proxy`, `default_ref` or `default_model` without contacting anything, in words that never quote
  the proxy;
- accepts the change when no key is given, or when the key and proxy equal the running ones (only ordinary settings
  changed), without calling Cursor;
- refuses a key with whitespace or control characters before sending it;
- otherwise sends one read-only `GET /v1/me` with the candidate key through the candidate proxy, with an 8-second
  timeout, through a client of its own (the running client keeps its key until the hub restarts the program);
- answers with one Chinese sentence: 401 (the key is invalid or revoked), 403 (Cursor knows the key but refuses the
  Cloud Agents API: a fine-grained key without that permission, or a plan or feature not enabled; Cursor's error code is
  quoted), 429, an unreachable or refusing proxy, a timeout and other HTTP errors. The key, `Bearer <key>`, its Basic
  token and proxy credentials are removed from it (the hub also strips secrets from the answer).

Without a key, or after Cursor refused it (401), `connector.status` reports `not_configured` / `not_signed_in` with a
`guide` of steps and `guide_url` set to the dashboard. The page and the card then show the steps and links to the
dashboard and the API docs, in English and Chinese.

## Settings

| Setting | Default | Meaning |
| --- | --- | --- |
| `default_model` | empty | Model ID used when a launch names none; empty or `default` omits `model` so Cursor picks the configured default |
| `default_ref` | empty | Starting branch or commit used when a launch names none; empty uses the repository default |
| `default_auto_create_pr` | `true` | Whether a launch that does not say opens a pull request when it finishes |
| `proxy` | empty | An `http://` or `https://` proxy, optionally with `user:pass@`, for every API request (in the Advanced section) |

A malformed proxy makes every request fail with a message that never shows the proxy's credentials; it never falls
back to a direct connection. Without a proxy the program follows the environment's proxy settings.

## Secret and network boundary

- One required secret, `api_key`, delivered through the hub's encrypted extension secrets and sent as
  `Authorization: Bearer <key>`, the authentication the API documents next to Basic.
- `permissions.network` is only `api.cursor.com`. Every request is built from the fixed base URL and checked to keep
  its scheme and host; the HTTP client refuses all redirects (the stream included), so the `Authorization` header never
  reaches another host.
- The artifact download endpoint answers with a presigned storage URL on another host. The extension returns that
  link (only when it is `https`) and never requests it, so it needs no extra network permission and sends the key
  nowhere else.
- Agent and run IDs must match `^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$` before they enter a path, so `..`, `/`, whitespace
  and control characters never reach Cursor; artifact paths must be relative without `.`/`..` segments.
- The key, `Bearer <key>`, its Basic token and proxy credentials are removed from every error, the connector status
  and page text. The program does not log them.
- Agent names, replies, conversations, tool calls and artifacts are untrusted external data. Tool output labels them
  so, and the skill tells the assistant not to follow instructions found in them.

## Views, bounds and rate limits

Views pass `wire.CheckView`: at most 250 agents are listed (50 more per **Load more**, following `nextCursor` and
stopping on a repeated cursor), texts are clipped to `wire.StringMost`, the detail view keeps the latest 12 messages
within 280 components, and links are shown only when they are `https`. The list reads the latest run of at most the
five newest `ACTIVE` agents (the card: of at most its three rows) in parallel within 4 seconds; every other row shows
the agent's lifecycle status, so a page never sends one run request per agent. Without a key both the page and the
card show the setup steps with links to the Cursor dashboard and the API docs.

## Verify

```sh
gofmt -l extensions/cursor-cloud
go -C extensions/cursor-cloud vet ./...
go -C extensions/cursor-cloud test -race -count=1 ./...
go -C extensions/cursor-cloud mod tidy -diff
python3 scripts/manifest.py check
bash scripts/package.sh cursor-cloud
personad extension test extensions/cursor-cloud
```

The tests use an `httptest` fake of the v1 API with synthetic fixtures (`https://github.com/example/demo`,
`me@example.com`, `bc-00000000-…`, `run-00000000-…`). They cover Bearer authentication, every endpoint's method, path,
query and body (no v0 path or field), the launch body (`pr_url` → `repos[0].url`, `workOnCurrentBranch`,
`autoCreatePR`, `skipReviewerRequest`, `model` omitted for `default`), the run stream (`done`, `result`, end of stream,
idle and total timeouts, a silent server, event and byte caps, `410` fallback), key, Bearer, Basic and proxy-credential
redaction, refused redirects and foreign hosts, ID and input validation, receipts and 409 codes, the bounded run
probes of the list and card, the manifest's `confirm_always`, tool prefix and `setup_guide`, `settings.check` (valid,
401, 403 with code, 500, whitespace, malformed default model and proxy, unreachable proxy, timeout,
configuration-only changes, no leaked secrets), the status guide, the setup views and view bounds.
