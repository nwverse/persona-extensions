# Per-Group Claims Rollback and Recovery Runbook

## Background

`Entry.Claims` (`json:"claims,omitempty"`) stores per-group sighting sets inside `state.json`, and v2 event records in `events.jsonl` / `events-archive/` record `cl_obs`, `cl_forget`, and `cl_set` patches.

Because `encoding/json` ignores unknown fields on unmarshal, rolling back to a binary built before `Entry.Claims` existed is safe at runtime: the older binary loads `state.json` normally and continues serving existing readers unchanged. However, the first time the older binary saves `state.json`, the unknown `"claims"` field is omitted from the rewritten `state.json` (while historical `cl_*` records remain in `events.jsonl` and `events-archive/`).

## Event Log Retention Window

`events.jsonl` is **not** retained indefinitely:

- Active `events.jsonl` rotates automatically when it exceeds **16 MiB** or crosses a calendar month boundary into `events-archive/events-YYYY-MM-NNN.jsonl.gz` (with sidecar `.meta.json`).
- `Store.PruneEventArchives` deletes the oldest archived segments once the archive exceeds **12 months** of age or **256 MiB** total compressed size.

Because of this bounded retention window, an entry whose baseline `Entry.Claims` or `cl_set` event aged out of `events-archive/` cannot be replayed losslessly from events alone.

## Automatic Startup Recovery

When a claims-aware binary starts in read-write mode (`!readOnly`), startup runs `curate.RecoverClaimsFromEvents(st)` before publishing the first snapshot:

1. **Fast zero-I/O exit**: Because `store.Save` serializes every hot entry through the same binary, an older binary rewriting `state.json` strips `Claims` from every hot entry. Startup checks `curate.NeedsClaimsRollbackRecovery(st.S)` in memory first: if `state.json` is empty or at least one hot entry already carries `Claims != nil`, recovery exits immediately without reading `events.jsonl` or `events-archive/`. Recovery also exits immediately if no event log exists.
2. **Legacy preservation**: Entries that have `Claims == nil` and never recorded any `Entry.Claims` or `cl_*` event remain `Claims == nil` (unchanged legacy state).
3. **Lossless replay**: For entries that have `Claims == nil` in `state.json` but recorded claims in archived or active events, recovery streams `events-archive/` (oldest first) plus `events.jsonl` in O(1) memory, replays from the latest full `Entry.Claims` or `cl_set` baseline through subsequent `cl_obs`/`cl_forget`/`cl_set` patches, and validates `rebuilt.ReadableFor(e.Evidence)`.
4. **Conservative fallback**:
   - If the baseline was pruned by archive rotation (`archive_truncated`), or if the older binary added/removed evidence rows during rollback (causing `seen_mismatch`), recovery freezes a conservative legacy group via `entry.LegacyClaims(e, entry.ClaimBirthChannel(e))` (`refrozen`) and logs the count.
   - If `entry.LegacyClaims` rejects an entry because its legacy validity date is outside the key date domain, `Claims` remains `nil` (`refused`) so future readers fall back to entry-level fields.
5. **Persistence**: When `rebuilt > 0` or `refrozen > 0`, `state.json` is saved immediately and the summary (`rebuilt`, `refrozen`, `refused`, `archive_truncated`) is logged.

## Operator Checklist

### Before Rolling Back to an Older Binary
1. Stop the extension cleanly so `state.json` and `events.jsonl` are flushed.
2. Take a timestamped backup copy of `state.json`, `events.jsonl`, and `events-archive/`.
3. Deploy and start the older binary. Existing readers are unaffected.

### When Upgrading Back to a Claims-Aware Binary
1. Stop the extension cleanly.
2. Start the claims-aware binary and check startup logs for:
   ```text
   enkeep-memory: claims rollback recovery: rebuilt=<N> refrozen=<M> refused=<K> archive_truncated=<T>
   ```
3. If `rebuilt > 0` and `refrozen == 0`, all per-group claims were restored losslessly.
4. If `refrozen > 0` or `archive_truncated > 0`:
   - Entries counted in `refrozen` hold conservative `ss=legacy` groups (matching pre-claims read behavior without widening).
   - If finer per-group fidelity is needed for specific days, queue targeted day re-reads (`enkeep_rerun`), which execute the authoritative forget-then-insert day re-read contract.
5. To verify memory footprint on a read-only copy of a snapshot before enabling new lanes, run:
   ```text
   enkeep-memory memprof -state-dir <read-only-copy-dir> -mode claims
   ```

## Known Limitations

- **Bounded archive retention**: Event archives older than 12 months or exceeding 256 MiB compressed are pruned; recovery past that window falls back to conservative legacy freezing (`refrozen`).
- **Mid-rollback evidence edits**: Evidence rows added or removed by an older binary cause `seen_mismatch` against replayed claims, triggering conservative legacy freezing (`refrozen`).
- **Out-of-domain legacy dates**: Entries whose legacy `ValidFrom`/`ValidTo`/`Vt` strings are not valid `YYYY`, `YYYY-MM`, or `YYYY-MM-DD` dates cannot be frozen (`refused`) and stay on entry-level fallback.
