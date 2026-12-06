# Cursor Cloud Agents

[Documentation](../README.md) · [Extension README](../../extensions/cursor-cloud/README.md)

The `cursor-cloud` extension connects Persona to the official
[Cursor Cloud Agents API](https://cursor.com/docs/cloud-agent/api/endpoints) (v0, base URL
`https://api.cursor.com`). Cursor now labels v0 as legacy and keeps it available during the migration to its newer,
run-based API. The owner can check the connection, list models and repositories, launch an agent on a repository
or pull request, read its status, conversation and artifacts, send follow-ups, and stop or delete it.

## Contributions

| Point | ID | What it does |
| --- | --- | --- |
| Connector | `cursorcloud` | `status`, `tools` and `actions` for the assistant (`agent_tools: cursorcloud_*`), host `cursor.com` |
| Navigation page | `cursor-cloud` | Agents grouped as running, needs attention (error / expired), finished and other, with status badges, repository, branch and PR; a detail view with links, summary, the latest conversation, refresh, stop and delete |
| Overview card | `cursor-cloud-card` | Running, finished and error / expired counts over the latest 100 agents and the three newest agents, each opening its PR or Cursor page; opens the navigation page |
| Assistant skill | `skills/cursor-cloud` | How to check the connection, write a launch prompt (including translation / i18n tasks), follow up and treat agent output |

The connector ID has no hyphen because the SDK manifest schema requires connector IDs to match `^[a-z][a-z0-9]*$`.
Every tool is named `cursorcloud_…`: the hub keeps only a connector's tools whose names start with its ID and an
underscore and drops the rest silently. Version 0.1.0 named them `cursor_cloud_…`, so a real hub offered none of them;
0.1.1 renames all twelve and a test holds tools, `agent_tools` and `confirm_always` to the prefix.

## Tools

Read tools run without a confirmation:

| Tool | API |
| --- | --- |
| `cursorcloud_me` | `GET /v0/me` |
| `cursorcloud_models` | `GET /v0/models` |
| `cursorcloud_repositories` | `GET /v0/repositories`, cached for 10 minutes because Cursor allows 5 calls a minute and 30 an hour |
| `cursorcloud_list` | `GET /v0/agents` with `limit` (1–100), `cursor` and `prUrl` |
| `cursorcloud_get` | `GET /v0/agents/{id}` |
| `cursorcloud_conversation` | `GET /v0/agents/{id}/conversation`, the latest 20 messages by default (at most 100), each clipped |
| `cursorcloud_artifacts` | `GET /v0/agents/{id}/artifacts` |
| `cursorcloud_artifact_url` | `GET /v0/agents/{id}/artifacts/download?path=…`; returns the 15-minute presigned link for the owner to open |

Every state change is in the connector's `confirm_always`, so the owner approves each one on the phone:

| Action | API |
| --- | --- |
| `cursorcloud_launch` | `POST /v0/agents` with `prompt.text`, `source.repository` and `source.ref` or `source.prUrl`, `model`, and `target.autoCreatePr`, `branchName`, `openAsCursorGithubApp`, `skipReviewerRequest`, `autoBranch` |
| `cursorcloud_followup` | `POST /v0/agents/{id}/followup` |
| `cursorcloud_stop` | `POST /v0/agents/{id}/stop` |
| `cursorcloud_delete` | `DELETE /v0/agents/{id}` |

The confirmation shows the repository or pull request, base ref, model, branch, whether a PR will be opened and the
start of the prompt. Image prompts and webhooks are not exposed.

Writes are idempotent per hub `request_id`: the extension records a receipt in `write-receipts.json` in its data
directory (`0600`) with a SHA-256 digest of the parameters, never the prompt or the key. A replay returns the first
result; the same request ID with other parameters is refused. A definite 4xx answer frees the request ID; a timeout
or 5xx leaves the outcome unknown, and the extension refuses to repeat that request until the owner checks Cursor.

## Setup guide and settings check

The manifest declares a `setup_guide` (nwverse/persona#18435, hence `engines.persona >=202611291340`) that the
settings page shows above the form: create an API key in the
[Cursor dashboard](https://cursor.com/dashboard?tab=integrations) (Integrations › User API Keys or Service
Accounts), grant GitHub repository access there, paste the key under **Connection › Cursor API Key**
(`section: connection`, `hint: last4`), and optionally adjust the defaults, with a link to the
[API docs](https://cursor.com/docs/cloud-agent/api/endpoints).

With `settings_check: true` the hub asks the program before saving (`settings.check`). The hub sends the
configuration and every secret as the change would leave them, the saved key included when only the configuration
changes. The program:

- refuses a malformed `proxy` or `default_ref` without contacting anything, in words that never quote the proxy;
- accepts the change when no key is given, or when the key and proxy equal the running ones (only ordinary settings
  changed), without calling Cursor;
- refuses a key with whitespace or control characters before sending it;
- otherwise sends one read-only `GET /v0/me` with the candidate key through the candidate proxy, with an 8-second
  timeout, through a client of its own (the running client keeps its key until the hub restarts the program);
- answers 401/403 (invalid, revoked or unauthorized key), 429, an unreachable or refusing proxy, a timeout and other
  HTTP errors with one Chinese sentence. The key, its Basic token and proxy credentials are removed from it (the hub
  also strips secrets from the answer).

Without a key, or after Cursor refused it, `connector.status` reports `not_configured` / `not_signed_in` with a
`guide` of steps and `guide_url` set to the dashboard. The page and the card then show the steps and links to the
dashboard and the API docs, in English and Chinese.

## Settings

| Setting | Default | Meaning |
| --- | --- | --- |
| `default_model` | empty | Model ID used when a launch names none; empty lets Cursor pick the user's, then the team's default |
| `default_ref` | empty | Base branch or commit used when a launch names none; empty uses the repository default |
| `default_auto_create_pr` | `true` | Whether a launch that does not say opens a pull request when it finishes |
| `proxy` | empty | An `http://` or `https://` proxy, optionally with `user:pass@`, for every API request (in the Advanced section) |

A malformed proxy makes every request fail with a message that never shows the proxy's credentials; it never falls
back to a direct connection. Without a proxy the program follows the environment's proxy settings.

## Secret and network boundary

- One required secret, `api_key`, delivered through the hub's encrypted extension secrets.
- `permissions.network` is only `api.cursor.com`. Every request is built from the fixed base URL and checked to keep
  its scheme and host; the HTTP client refuses all redirects, so the `Authorization` header never reaches another
  host.
- The artifact download endpoint answers with a presigned storage URL on another host. The extension returns that
  link (only when it is `https`) and never requests it, so it needs no extra network permission and sends the key
  nowhere else.
- The key, its Basic token and proxy credentials are removed from every error, the connector status and page text.
  The program does not log them.
- Agent names, summaries, conversations and artifacts are untrusted external data. Tool output labels them so, and
  the skill tells the assistant not to follow instructions found in them.

## Views and bounds

Views pass `wire.CheckView`: at most 250 agents are listed (50 more per **Load more**, following `nextCursor` and
stopping on a repeated cursor), texts are clipped to `wire.StringMost`, the detail view keeps the latest 12 messages
within 280 components, and links are shown only when they are `https`. Without a key both the page and the card show
the setup steps with links to the Cursor dashboard and the API docs.

## Verify

```sh
go -C extensions/cursor-cloud test -race -count=1 ./...
go -C tools test ./...
scripts/manifest.py check
scripts/package.sh cursor-cloud
```

The tests use an `httptest` fake of the API with synthetic fixtures (`https://github.com/example/demo`,
`me@example.com`, `bc-00000000-…`). They cover Basic authentication, every endpoint's method, path, query and body,
key and proxy-credential redaction, refused redirects and foreign hosts, input validation, receipts, the manifest's
`confirm_always` and `setup_guide`, `settings.check` (valid, 401/403, 500, whitespace, malformed and unreachable proxy,
timeout, configuration-only changes, no leaked secrets), the status guide, the setup views and view bounds.
