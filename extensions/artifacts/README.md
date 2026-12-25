# Artifacts

[简体中文](README.zh-CN.md)

**Artifacts** is an optional Persona extension that collects user-facing deliverables produced across your Persona conversations and dispatched Agents—documents, spreadsheets, presentations, PDFs, images, web pages, media, and archives—while filtering out source code edits, test files, logs, and temporary scripts.

It installs optionally and leaves Persona unchanged when not installed. Original files on disk are never modified or deleted.

## What it provides

- **Artifacts page (`nav_page`)**: Cross-session library of deliverables available on desktop and mobile.
- **Web side panel (`side_panel`)**: Right-hand panel on the web that defaults to the most recently active conversation with deliverables and lets you switch conversations with the top dropdown.
- **Calm, deliverables-first layout**:
  - Source appears only as a quiet subtitle (`From: <task name>`) for dispatched Agents; deliverables produced directly by Persona omit the source line.
  - Lists with 8 or fewer items stay uncluttered without search or category tabs. Longer lists reveal search and type filters (`All`, `Docs`, `Tables`, `Images`, `Web`, `Other`) and automatically fold items older than 7 days by month.
  - Pin important deliverables or remove noisy items from the list via the `⋯` menu; preferences are stored in the extension's own Hub storage and sync across devices without touching original files.
- **Safe local preview**: Preview local Markdown, text, CSV/TSV tables, and raster images (PNG, JPEG, WebP, GIF) directly in the panel. For PDFs, Office files, HTML pages, archives, or files on another computer, Artifacts shows the computer name, path on the original computer, and a working **Copy path** button—never a broken button.
- **Source navigation**: Jump directly to the originating Agent session (`persona://session/...`) or linked task (`persona://task/...`) when available.

## Permissions

Every requested permission is read-only (plus the extension's own preference storage):

| Permission | Scope / Key | Why it is needed |
| --- | --- | --- |
| `assistant.read` | Hub RPC | List recent Persona conversations and read assistant replies to collect Persona-produced deliverables and link dispatched tasks. |
| `todos.read` | Hub HTTP | Read registered deliverable files on recent tasks and map each Persona conversation to its dispatched Agent sessions using human-readable task titles. |
| `agents.read` | Hub HTTP | List recent Agent sessions and inspect recent turns for closeout artifacts, explicit file-delivery calls, and produced deliverable paths. |
| `machines.read` | Hub HTTP | Resolve friendly computer names for remote deliverables and distinguish files on the Hub machine from files on other computers. |
| `storage` | Key `prefs` | Persist pinned and removed-from-list artifact IDs in the extension's own Hub storage (synced across devices; original files untouched). |

## Refresh budget and caching

Artifacts never scans your entire history on refresh:

- **In-memory cache**: Results are cached for 45 seconds (`0` Hub requests on cache hit). Subscribed events (`agent.finished`, `todo.changed`) immediately invalidate the cache and push `ui.invalidate` to open views.
- **Bounded cold refresh**:
  - `1` request for computers (`GET /api/v1/machines`)
  - `1` request for recent tasks (`GET /api/v1/todos?limit=25&closed_limit=15`)
  - `1` RPC for recent Persona conversations (`assistant.conversations`, limit 12) + at most `8` RPCs for their recent messages (`assistant.messages`, limit 40)
  - `1` request for active Agent sessions (`GET /api/v1/sessions`) + at most `12` requests for their latest 2 turns (`GET /api/v1/sessions/{mid}/{sid}/items?turns=2&lazy_images=1`)
  - **Upper bound**: at most **24 requests** per cold refresh (typically 5–12 on everyday workloads).

## Local preview security boundaries

Because the extension process runs on the Hub machine, local file reading is strictly locked down:

- **Catalog-ID lookup only**: UI state and actions carry opaque artifact IDs (`art_<hash>`). Arbitrary file paths supplied by a client are never accepted.
- **Symlink resolution before validation**: Paths are resolved with `filepath.EvalSymlinks`, and all security checks run on both the original and resolved paths.
- **Blocked locations and names**: Hidden dot-prefixed segments (`.persona`, `.ssh`, `.aws`, `.git`, `.env`, etc.), credential/key filenames (`hub.json`, `operator.json`, `.env*`, `*secret*`, `*token*`, `*credential*`, `*.pem`, `*.key`, `id_rsa*`, etc.), system roots (`/etc`, `/proc`, `/sys`, `/dev`), non-regular files, and non-deliverable extensions are always refused.
- **Size bounds**: Local text/CSV reads are capped at 2 MiB (Markdown excerpts capped at 24 KiB; tables capped at 12 columns × 80 rows), and raster image reads are capped at 4 MiB with magic-byte validation.

## Current limitations (V1)

- **No automatic follow of active chat**: Persona Core does not yet pass the currently open conversation ID to `side_panel`, so the side panel defaults to the most recently active conversation with deliverables and provides a top dropdown to switch conversations.
- **No chat-header button**: Extensions cannot register a header badge button inside the chat toolbar yet; open Artifacts from the main navigation or the web side panel / command palette.
- **No cross-computer file preview or native file download**: Extension Hub scopes do not expose remote file downloads (`GET /api/v1/machines/{mid}/file`) or `persona://file/...` actions yet. Remote files and unsupported formats (PDF, HTML, Office documents) display their location on the original computer with a **Copy path** action.
- **Files created purely via shell commands without being mentioned**: Deliverables written silently by shell scripts and never mentioned in the assistant reply, closeout, or task artifacts are not discovered without inspecting every workspace's git status.
