# Quick Pick (`extensions/quickpick`)

Proactive quick-decision deck extension for Persona. Persona proactively packages high-confidence, low-friction action proposals into a minimal three-way decision deck (**Approve** with a 5-second undo window, **Skip**, or **Defer & Chat**), while continuously calibrating per-category taste weights and cooldowns.

## Features

- **Minimal three-way decision flow**: Approve (`undo_wait` -> `queued` -> `running` -> `done`), Skip (`rejected`), or Defer (`deferred` with optional follow-up note), plus Undo and Requeue.
- **Safety boundaries**: Rejects `high` risk proposals from entering Quick Pick, enforces `expires_at` auto-expiry, guarantees idempotent `decision_id` handling, and records append-only audit logs in `data_dir/audit.jsonl`.
- **Adaptive taste calibration**: Tracks per-category approval/skip ratios and triggers a configurable cooldown after consecutive skips.
- **Assistant & event hooks**: Exposes `quickpick_propose` and `quickpick_taste_summary` connector tools, listens to `inbox.changed` and `agent.changed`, and serves `/api/v1/quickpick/*` alongside declarative `nav_page` and `overview_card` UI views.

## Development & Tests

```bash
go -C extensions/quickpick test -race ./...
go -C extensions/quickpick build ./...
```

See [SPEC.md](SPEC.md) for the full design and API contract.
