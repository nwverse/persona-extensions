# Hindsight Memory

Hindsight Memory connects Persona to a self-managed [Hindsight](https://github.com/hindsightai/hindsight) service. The adapter is an opt-in memory source and a candidate implementation of the six memory engine operations. It uses the Go extension runtime and Hindsight's HTTP API (verified against 1.3.3).

## Configuration

Install the extension and configure it in the host settings form.

- **Endpoint** is the service origin. HTTPS and numeric loopback HTTP are supported. An empty endpoint leaves the extension disabled.
- **Enable memory processing** explicitly permits queries and processing at that endpoint. The host must also grant the configured network destination. The access check uses the authenticated bank list without writing data.
- **API key** is a host-managed secret. It is passed only as a bearer header to the configured origin. Supply it when the service requires authentication.
- **Owner namespace** is an opaque, stable installation-specific identifier. Choose a distinct value for each owner. The bank prefix defaults to `persona` and the legacy dataset defaults to `default`.
- **Enable experimental writes** permits the host-only mutation RPCs. It defaults to off. For automatic archive delivery, the Persona manager must pin this installation as the primary writer, set `write: true`, grant the main archive space (`""`) and `assistant_only` write visibility, and use the same `owner_id` as the extension.
- **Operation timeout** bounds each operation attempt (120 seconds by default). A timed-out write has a pending receipt and can be resumed. Interactive `memory.entries` reads have a separate 1.5 s adapter ceiling; the host may impose a shorter deadline.

Use dedicated banks and one authorized writer per dataset. The bank ID is derived from the configured prefix and the owner, space and dataset coordinates. Scope and visibility are separate strict tag filters inside each bank. The privileged host must supply coordinates from its authenticated scene and data-processing grant. Scope-less reads are refused. Unrelated service records, untagged records, and observations without verifiable source lineage are excluded from the adapter's recall.

## Process protocol

The manifest uses the `memory_sources` contribution with implicit `memory.entries` and the optional `retain` method for archive delivery. Every semantic read requires a nonempty query. The query-less pool refresh returns an empty page, with a dataset acknowledgement when the host requested v2.

A query addressed to the main space (`space` empty or `"main"`) is an authorized main-space read in either wire shape the trusted host sends: the published v1 scene frame built from the authenticated conversation, or the private v2 envelope (`contract_version: 2` plus the configured `dataset_id`, acknowledged in the answer). With no project it recalls the `global/main` pool; with bound projects it merges `global/main` with each matching project scope. A v2 dataset that does not match the configured dataset is denied. A non-main privacy space keeps the explicit-project boundary and never widens to `global/main` (it is a separate bank partition, and candidate lineage re-checks the exact scope). Plain v1 frames are only accepted because the extension runs behind the trusted host's process RPC; every result still passes the strict scope/visibility tag filters and the local document-lineage check, so a provider returning out-of-scope records cannot leak them. An unsupported domain/layer yields no entries. Pages are bounded and their cursors check that the result has not changed.

Since version `0.1.10`, only v2 main-space queries with `include_assistant_only: true` can recall both `shared_with_workers` and `assistant_only` records within their authorized scopes. All other queries are limited to `shared_with_workers`.

The lifecycle methods run on the trusted host's process RPC and require `contribution: "memory"` and `contract_version: 2`. The manager dispatches archive material through the declared `memory.retain` method after checking its grants. Archived material is `assistant_only`. The other lifecycle methods remain local candidates for the upstream Memory Engine protocol. The core request types are defined in `learning.go`, `read.go`, `purge.go` and `state.go`.

Every candidate request includes `owner_id`, `space_id` (`main` for the main space), and `dataset_id`. Read requests also carry a nonempty `scope` array of `{kind, id}` coordinates and a nonempty `visibility` array. Write requests specify the approved source or target, scope and visibility, and an operation ID. Supported scope kinds are `global`, `direction`, `project`, `task`, and `personal`. Visibility values are `owner_only`, `assistant_only`, and `shared_with_workers`.

| RPC | Behavior |
| --- | --- |
| `memory.retain` | Upsert a source segment with a positive monotonic `source_revision`. The document ID is derived from `source_id` and optional `segment`, independent of revision. The adapter persists a provider UUID for each attempt before submitting an asynchronous replacement, polls it, and verifies the document hash and metadata before committing a receipt. Retrying an unresolved submission reuses its UUID. A confirmed failure lets a retry submit a new attempt. A conflicting or older revision is rejected. |
| `memory.recall` | Apply strict compound scope and visibility filters and verify returned document metadata and observation parents against the local authorization/lineage ledger. When all of an observation's source facts are also authorized results, return their full text once at the first linked rank. Return provenance and a version for each candidate. An unavailable provider yields an empty degraded response. |
| `memory.reflect` | Create or fully refresh a scoped mental model with explicit strict tags, no scheduled refresh, and no retrieval from other mental models. The model definition is fixed for its identity, and revisions use compare-and-set. Changes to source data invalidate the previously recorded model generation. |
| `memory.inspect` | Read a specific authorized document, source fact, observation, or mental model, with source references and revisions; supported document/model history is opt-in. A tracked document without a verified copy, such as a failed write, returns `conflict`. `forbidden` means that the ledger holds nothing to purge. |
| `memory.mutate` | Edit or invalidate a source fact using its inspected revision and an idempotent operation ID. The remote state is read back before the new receipt is committed. |
| `memory.purge` | Fence the bank, drain its jobs, persist reverse lineage, delete the target document, explicitly delete affected mental models, and verify absence from memory detail/list, observation history, strict recall, model detail/history and tracked operation records. |
| `memory.receipt` | Read the stored completed or pending receipt for an authorized operation. Retry the original request to resume a pending operation. |

A retention request carries text and the source's explicit classification (`categories`, which can be an empty list for general information). A source's scope, visibility and classification are fixed for its document identity. The host coordinates a purge and new authorized identity for changed disclosure boundaries. Revision fences and tombstones survive a process restart. Each bank has an atomically persisted, locked ledger in the host's extension data directory. The ledger holds identifiers, versions, digests, lineage and receipts; source text and API keys are not stored there. The adapter refuses to open an existing bank as a new writer when the ledger is missing and sends `memory.changed` when an operation is fenced or committed, so the host can invalidate its cached entries.

Recall and `memory.entries` continue to use committed records while a normal retain is pending. The retain intent and any provider records from that attempt stay excluded until document readback commits the ledger record. A pending purge, rebuild fence, or unverified ledger state blocks the reply.

As of version `0.1.11`, a subsequent retain or purge can reconcile a pending retain. Completion requires the provider operation and document readback. A missing or failed operation releases the pending fence. Failed attempts remain tracked for deletion, and reads use committed documents only. Operations still running or with an uncertain outcome keep the writer fence in place without hiding unrelated committed reads.

As of version `0.1.12`, a purge reads only the records this adapter manages, so its cost no longer depends on other data in the bank. A retry of a pending purge may carry a higher `source_revision`.

As of version `0.1.13`, retain releases the ledger lock before bank creation, asynchronous submission, operation polling and document readback. Concurrent reads can query Hindsight without observing `bank_pending`; only committed document records are projected, while purge fences remain strict.

## Deletion and recovery boundary

Hindsight 1.3.3 can retain mental-model text and its history after the source document has been deleted. The adapter keeps the affected model identities and explicitly deletes each model, requiring both the detail and history readbacks to return HTTP 404. A refresh alone is insufficient. It also verifies source facts and derived observations, erases tracked terminal provider operations, and records a source tombstone so old writes cannot revive the document.

An incomplete deletion returns `pending`. Unknown model or observation lineage, or an unconfirmed model submission, requires a bank rebuild and keeps the bank fenced. The host must retain its original sources, coordinate removal of the affected bank, and reconstruct only still-authorized data in a new dataset. The adapter does not autonomously destroy an entire bank or grant primary engine admission. The receipt covers the checked API-visible document, fact, observation, model and operation surfaces; provider audit history, service backups and physical deletion require separate retention and compliance evidence. Existing Hindsight banks without the adapter's ledger are not imported by this version.

Disabling the extension stops requests. Keep the extension data directory and provider data until the host has coordinated deletion or an independently verified migration. Changing endpoint or dataset selects another ledger and bank namespace.

## Tests

Run the focused mock tests from the repository root.

```sh
go -C extensions/hindsight-memory test -count=1 -run '^(TestHindsightBankAndScopeIsolation|TestHindsightRetainRevisionAndResume|TestHindsightPurgeReadbackAndRetry|TestHindsightTimeout|TestHindsightRPCAndConfig)$' .
```

The real integration test is skipped unless `HINDSIGHT_TEST_URL` is set. It requires a loopback Hindsight 1.3.3 service with functional extraction, embeddings, observation consolidation and reflection. Each run creates random synthetic banks and deletes them with readback, including on failure.

```sh
HINDSIGHT_TEST_URL=http://127.0.0.1:18888 \
  go -C extensions/hindsight-memory test -count=1 -timeout=18m -run '^TestHindsightLiveLifecycle$' -v .
```

The remaining repository-wide checks are left to CI.
