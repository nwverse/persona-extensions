# Artifacts

[简体中文](README.zh-CN.md)

**Artifacts** is an optional Persona extension that collects user-facing deliverables produced across your Persona conversations and dispatched Agents—documents, spreadsheets, presentations, PDFs, images, web pages, media, and archives—while filtering out source code edits, test files, logs, and temporary scripts. Images named like page-test captures (`desktop`, `mobile`, `tablet` or `laptop`, then a 3–4 digit width, such as `desktop-1440-home.png`) are not listed either, even when a task registers them as evidence.

It installs optionally and leaves Persona unchanged when not installed. Original files on disk are never modified or deleted.

## What it provides

- **Artifacts page (`nav_page`)**: Cross-session library of deliverables available on desktop and mobile.
- **Panel beside a conversation (`side_panel`, web)**: Opens from the header of a Persona conversation or an Agent session and shows what was made there. A Persona conversation includes the files of the Agents it dispatched. It follows you as you move between conversations, and the drop-down at the top switches to **All conversations**. The entry ships hidden: turn on **Extension panels** in Settings › Interface Layout, in the toolbar or in the ⋯ menu.
- **Calm, deliverables-first layout**:
  - Source appears only as a quiet subtitle (`From: <task name>`) for dispatched Agents; deliverables produced directly by Persona omit the source line.
  - Lists with 8 or fewer items stay uncluttered without search or category tabs. Longer lists reveal search and type filters (`All`, `Docs`, `Tables`, `Images`, `Web`, `Other`) and automatically fold items older than 7 days by month.
  - Three or more images of one task or session fold into one row, "<source> · N images", dated as the newest; it opens to all of them. Pinned images stay in Pinned, and the Images tab and a search list every image.
  - Pin important deliverables or remove noisy items from the list via the `⋯` menu. Removing an item hides it across routine re-scans and only lets it reappear if the file is updated again later (or when you click **Restore all**). Preferences sync across devices via the extension's own Hub storage without touching original files.
- **Persistent incremental index for long conversations**:
  - Discovered artifact metadata (never file contents) is incrementally stored in the extension's own Hub storage (`index` key), so older deliverables stay visible after scrolling past the latest 40 messages or after an extension restart.
  - Capped at 280 metadata entries (and bounded below the 64 KiB storage limit); oldest unpinned entries are evicted first, while pinned deliverables are never evicted.
  - If a local file has been moved or deleted from disk, its row quietly notes that the file was removed instead of failing.
  - One page shows at most 50 thumbnails and 100 rows with a `⋯` menu (hub limits); later rows open to a detail view with the same actions.
- **Safe local preview**: Preview local Markdown, text, CSV/TSV tables, and raster images (PNG, JPEG, WebP, GIF) directly in the panel. For PDFs, Office files, HTML pages, archives, or files on another computer, Artifacts shows the computer name, path on the original computer, and a working **Copy path** button—never a broken button.
- **Source navigation**: Jump directly to the originating Agent session (`persona://session/...`) or linked task (`persona://task/...`) on Web, iOS, and Android when available.

## Requirements

- A Persona build that opens side panels from a conversation (`contributes.ui[].conversation`). Older hubs refuse this manifest.
- Local previews need the extension program to read files on the hub's machine. The official market runs extensions with the sandbox off. A package installed from a local file starts sandboxed, and the sandbox hides the home directory. Artifacts then still lists everything, never marks a file as removed, and explains in the detail view why there is no preview. To turn previews on, switch the sandbox off for this extension on the hub's machine, or on the admin page under **Extensions › Artifacts › Network and isolation**:

  ```sh
  personad extension sandbox artifacts off
  ```

  With the sandbox off the program can read whatever the hub's system user can. Artifacts itself reads only listed deliverables that pass the path policy below, and never writes to them. `personad extension sandbox artifacts on` turns the sandbox back on; the list, pins and removed items stay the same.

## Permissions

Every requested permission is read-only (plus the extension's own preference and metadata storage):

| Permission | Scope / Key | Why it is needed |
| --- | --- | --- |
| `assistant.read` | Hub RPC | List recent Persona conversations and read assistant replies to collect Persona-produced deliverables and link dispatched tasks. |
| `todos.read` | Hub HTTP | Read registered deliverable files on recent tasks and map each Persona conversation to its dispatched Agent sessions using human-readable task titles. |
| `agents.read` | Hub HTTP | List active and archived Agent sessions and inspect recent turns for closeout artifacts, explicit file-delivery calls, and produced deliverable paths. |
| `machines.read` | Hub HTTP | Resolve friendly computer names for remote deliverables and distinguish files on the Hub machine from files on other computers. |
| `storage` | Keys `prefs`, `index` | Persist pinned/removed preferences (`prefs`) and incremental deliverable metadata without file contents (`index`) in the extension's own Hub storage. |

## Refresh budget, first-run backfill, and caching

Artifacts never scans your entire history on every refresh:

- **In-memory cache**: Results are cached for 45 seconds (`0` Hub requests on cache hit). Subscribed events (`agent.finished`, `todo.changed`) immediately invalidate the cache and push `ui.invalidate` to open views.
- **One-time first-run backfill**: On first use (before `backfilled_at` is recorded in `index`), Artifacts performs one bounded historical sweep across up to `16` recent Persona conversations (up to `100` messages each), `40` open + `40` closed tasks, and up to `20` active/archived Agent sessions (`3` turns each) — at most **41 lightweight requests** once.
- **One conversation**: The panel beside a conversation reads only that conversation (its latest 100 messages, up to 200 open and 200 closed tasks) and the 12 most recent sessions it dispatched — at most **18 requests**, six at a time, cached for 45 seconds. Behind the page it then goes back to the oldest Agent over every task (up to 4,000), 40 sessions at a time and up to 320 per pass, skipping those already read. Until that is done, or while a session cannot be read (its computer is offline), the panel says files may be missing. It is shown whole even when the index only has room for newer files.
- **Known files first**: A page opens on what is already known and reads the hub behind it; it redraws when that is done. A conversation nothing is known of waits up to 3 seconds, then says it is still looking.
- **Routine incremental refresh**:
  - `1` request for computers (`GET /api/v1/machines`)
  - `1` request for recent tasks (`GET /api/v1/todos?limit=25&closed_limit=15`)
  - `1` RPC for recent Persona conversations (`assistant.conversations`, limit 12) + at most `8` RPCs for their recent messages (`assistant.messages`, limit 40)
  - `1` request for active Agent sessions (`GET /api/v1/sessions`) + at most `12` requests for their latest 2 turns (`GET /api/v1/sessions/{mid}/{sid}/items?turns=2&lazy_images=1`)
  - **Upper bound**: at most **24 requests** per incremental refresh (typically 5–12), merged on top of the persisted metadata index so earlier deliverables remain intact.

## Unified path policy and local preview security

Both artifact discovery and local file preview share the exact same hidden-directory and credential policy:

- **Catalog-ID lookup only**: UI state and actions carry opaque artifact IDs (`art_<hash>`). Arbitrary file paths supplied by a client are never accepted.
- **Home-alias deduplication**: Symlinked home paths (such as `/home/<user>` and `/data00/home/<user>`, plus `~/`) normalize to one canonical path and deduplicate into a single entry. The sandbox cannot resolve that symlink, so there `/<mount>/home/<user>` is taken for `/home/<user>` until a run without the sandbox has recorded the real path.
- **Symlink resolution before validation**: Local preview resolves `filepath.EvalSymlinks` and enforces the full policy on both the original path and the resolved real path.
- **Default-deny hidden directories with explicit deliverable allowlist**:
  - All dot-prefixed segments are blocked by default.
  - Only Persona's explicit deliverable folders are allowed: ordinary files and `.scratch/` under `<home>/.persona/assistant/`, `<home>/.persona/scratch/`, and project-level `<non-hidden-dir>/.scratch/`.
  - Any other hidden directory inside those folders, any other location under `~/.persona/` (`hub.json`, `operator.json`, `data/`, etc.), any credential/key filename (`.env*`, `*secret*`, `*token*`, `*credential*`, `*.pem`, `*.key`, `id_rsa*`), system roots (`/etc`, `/proc`, `/sys`, `/dev`), non-regular files, and non-deliverable extensions remain strictly blocked.
- **Size bounds**: Local text/CSV reads are capped at 2 MiB (text excerpts capped at 19,900 characters; tables capped at 8 columns × 80 rows), and raster image reads are capped at 4 MiB with magic-byte validation.

## Current limitations (V1)

- **No cross-computer file preview or native file download**: Extension Hub scopes do not expose remote file downloads (`GET /api/v1/machines/{mid}/file`) or `persona://file/...` actions yet. Remote files and unsupported formats (PDF, HTML, Office documents) display their location on the original computer with a **Copy path** action.
- **Files created purely via shell commands without being mentioned**: Deliverables written silently by shell scripts and never mentioned in the assistant reply, closeout, or task artifacts are not discovered without inspecting every workspace's git status.
