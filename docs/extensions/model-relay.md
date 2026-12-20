# Model Relay

Model Relay is a public Persona extension that streams model API traffic from Persona devices to a configured upstream model API. It is a thin, fail-closed reverse proxy: the upstream key stays encrypted in the hub, only the routes you allow are exposed, and device access is restricted to full-role callers.

## What it relays

By default it exposes the Anthropic Messages API surface:

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/v1/messages` | Streaming or unary message generation |
| `POST` | `/v1/messages/count_tokens` | Token counting |
| `GET` | `/v1/models` | Model listing (no request body) |

When `enable_openai_routes` is on, it additionally exposes:

| Method | Path | Purpose |
| --- | --- | --- |
| `POST` | `/v1/chat/completions` | OpenAI Chat Completions |
| `POST` | `/v1/responses` | OpenAI Responses |

Every other path returns `404`. A wrong method on an allowed path returns `405`. Path traversal sequences and encoded separators (`%2f`, `%5c`) are rejected with `400`.

## Configuration

Configure the extension on its status page or in the extension settings.

| Setting | Required | Default | Description |
| --- | --- | --- | --- |
| `upstream_base_url` | yes | none | Upstream API base URL, for example `https://api.example.com`. A trailing `/v1` is accepted and normalized. The URL must use `http` or `https`, include a host, and contain no user credentials. |
| `upstream_api_key` (secret) | yes | none | The upstream API key. It is encrypted and stored by the hub and is never shown to clients or logged. |
| `auth_mode` | no | `x-api-key` | How the key is sent upstream: `x-api-key` or `bearer` (`Authorization: Bearer …`). |
| `allowed_devices` | no | empty | Comma- or newline-separated Persona device IDs. Empty allows every authenticated full-role caller. Add `master` to also allow master-token calls while an allowlist is set. |
| `enable_openai_routes` | no | `false` | Also relay the OpenAI-compatible routes. |
| `upstream_timeout_seconds` | no | `300` | Time to wait for upstream response headers, from 10 to 600 seconds. Streaming body time is not bounded by this value. |

The relay answers `503` until the base URL and secret are both configured and valid.

### Base URL path handling

The configured base URL and the API path are joined without duplicating a version segment:

- `https://api.example.com` + `/v1/messages` → `https://api.example.com/v1/messages`
- `https://api.example.com/v1` + `/v1/messages` → `https://api.example.com/v1/messages`
- `https://gateway.example.com/models/v1` + `/v1/models` → `https://gateway.example.com/models/v1/models`

## Connecting a remote client

The hub forwards extension HTTP traffic at:

```text
<your-hub-url>/api/v1/extensions/model-relay
```

Use a full-role Persona device token as the bearer credential. The hub sets the `X-Persona-Role` and `X-Persona-Device` headers on the forwarded request; clients do not set those headers themselves.

For an Anthropic SDK or CLI, point the base URL at the relay and provide the device token:

```bash
export ANTHROPIC_BASE_URL="https://<your-hub-url>/api/v1/extensions/model-relay"
export ANTHROPIC_AUTH_TOKEN="<persona-device-token>"
```

A direct `curl` check:

```bash
curl "$ANTHROPIC_BASE_URL/v1/messages" \
  -H "Authorization: Bearer <persona-device-token>" \
  -H "anthropic-version: 2023-06-01" \
  -H "content-type: application/json" \
  -d '{"model":"<upstream-model>","max_tokens":64,"messages":[{"role":"user","content":"ping"}]}'
```

If `auth_mode` is `bearer`, the extension replaces the inbound credential with `Authorization: Bearer <upstream-key>`; inbound `Authorization` and `X-Api-Key` headers are always stripped before forwarding.

## Device allowlist

Set `allowed_devices` to the IDs of the Persona devices that may call the relay. Device IDs are the `X-Persona-Device` values the hub assigns to device tokens; the status page does not list IDs, so copy them from the hub's device settings.

- Empty allowlist: any caller with the full role is accepted.
- Non-empty allowlist: only listed device IDs are accepted. Calls carrying no device id are treated as `master`; such calls are accepted only when `master` is explicitly listed.
- Denied requests return `403` and never reach the upstream.

## Streaming

The proxy flushes immediately (`FlushInterval: -1`) and enables full-duplex response writes, so server-sent events from the upstream are forwarded chunk by chunk. `Accept-Encoding: identity` is forced on the upstream request and upstream compression is disabled to avoid buffered streams.

## Security boundaries

- Only requests with exactly one `X-Persona-Role: full` header are accepted. Other roles and malformed role headers receive `403`.
- Inbound `Authorization`, `X-Api-Key`, `Cookie`, `Proxy-Authorization`, `Forwarded`, every `X-Forwarded-*` header and every `X-Persona-*` header are removed before the request reaches the upstream.
- Upstream `Set-Cookie` and `Location` response headers are removed. Upstream `3xx` responses are replaced with `502 Bad Gateway`; redirects are neither followed nor forwarded.
- The upstream key is injected only at the upstream boundary according to `auth_mode`. It is never written to logs, error bodies, counters or the status page.
- The status page shows the sanitized upstream host, configuration state, route families, allowlist size and in-memory counters since process start.
- The extension uses only public model API protocols. It makes no network calls except to the configured upstream URL.

## Local development and tests

```bash
go -C extensions/model-relay test -race -count=1 ./...
```

The tests use an in-process `httptest` upstream and cover SSE chunk delivery, both auth modes, header stripping, base URL normalization, the OpenAI switch, role and device decisions, redirect rejection, traversal handling and the rendered status view.
