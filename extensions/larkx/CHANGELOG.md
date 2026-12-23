# larkx changelog

## 0.9.0 - 2026-12-23

- Add optional `require_mention` boolean (default `false`) to `agent_trusted_rules` so a trusted-sender rule can require both a structured `@me` mention (real Feishu AT element for the signed-in account; `@all` and plain text never count) and an allowed trigger prefix (such as `@owner /agent task`) to invoke the full `/agent` assistant. Plain prefix-only messages without `@me` do not trigger (and skip on-demand `chat_info` lookups for `dm`/`group` rules), while plain `@me` messages without an allowed prefix continue falling back to `guest_dm_*` when enabled.
- Enforce mutual exclusion between `allow_mention: true` and `require_mention: true` during configuration validation and deduplication, keep `require_mention` active regardless of the global `agent_mention` mention-only toggle, and add `zh-Hans`, `en`, and `ja` localization entries.

## 0.8.0 - 2026-12-23

- Add structured `agent_trusted_rules` (Persona ObjectList schema, up to 64 rules, default empty) so trusted non-owner senders can trigger the full `/agent` assistant with:
  - Configurable `scope`: `chat` (exact `chat_id`), `dm` (all 1:1 direct chats), `group` (all group and topic chats), or `all` (both direct and group chats), with fail-closed conversation type verification.
  - Per-rule `prefixes` (optional delimited string; empty defaults to `/agent`; supports one or more prefixes separated by commas, semicolons, spaces, or newlines with strict validation forbidding whitespace, control characters, colons, leading `@`, reserved commands such as `/stop`, `/help`, `/new`, `/main`, `/status`, and AI reply-suffix conflicts).
  - Opt-in `allow_mention` boolean (default `false` so routine `@me` mentions in group or global scopes do not trigger the full assistant; messages combining a structured `@me` with an allowed prefix such as `@me /agent ...` still trigger by prefix).
- Evaluate multiple rules matching the same `(sender_id, chat_id)` by union (longest matching prefix wins, then route match, then most specific scope), strictly filter system, bot, recalled, deleted, old, historical, hook, and reply-suffix messages, and inject an actual-requester notice (sender name, `sender_id`, matched trust scope, original text, and structured mentions) into the assistant's context.
- Preserve existing owner `/agent`, self-mention, `agent_command_threads`, `routes.json`, `command_hooks`, and `guest_dm_*` behavior: matching trusted requests take the full `/agent` path (and never fire owner command hooks), while non-matching DMs (including `@me` when `allow_mention` is `false`) fall back cleanly to `guest_dm_*`.
- Persist triggered trusted request records in `larkx.db` (`trusted_requests`) so `channel.send` authorizes answers to triggered trusted requests (including across restarts) while rejecting untriggered or recalled non-owner messages, and use the signed-in owner account for command acknowledgements.
- Add `en`, `zh-Hans`, and `ja` localization entries for `agent_trusted_rules`.
