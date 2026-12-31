# Artifacts

[简体中文](README.zh-CN.md)

**Artifacts** is an optional Persona extension: a panel beside a conversation with the files that conversation made—documents, spreadsheets, presentations, PDFs, images, web pages, media and archives—without source edits, test files, logs and temporary scripts. Images named like page-test captures (`desktop`, `mobile`, `tablet` or `laptop`, then a 3–4 digit width, such as `desktop-1440-home.png`) are not listed either.

Persona is unchanged when it is not installed. It never modifies or deletes a file.

## What it lists

Each conversation lists only what it made itself. The panel opens from the header of a Persona conversation or an Agent session and follows you as you move between them.

| Beside | Listed |
| --- | --- |
| A Persona conversation | Files its own tools wrote and its replies mention or hand over. A file an Agent made is not listed, also when Persona gives you a link to it. |
| An Agent session | Files the session hands over (a `file:` line, or a tool that sends a file), and files its replies mention that it also wrote itself. |
| A conversation without files, or no conversation | An empty state. Files of other conversations are never shown instead. |

- “Wrote” means that one of the conversation's own tool calls wrote the file: a tool that writes files, or a command that produces it. A file it only read, listed, checked, edited after an Agent, copied from elsewhere or named in a message to an Agent is not its own. A file written but never mentioned is not listed.
- What a dispatched Agent made is in that Agent's session, not in the Persona conversation that sent it out.
- Files of one name in a list show the folder that tells them apart.
- Lists of more than 8 files have a search box, and files older than 7 days fold by month.
- The `⋯` menu pins a file, copies its path or removes it from the list. A removed file comes back when the conversation hands it over again later, or with **Restore all**, which restores the files of this conversation. Pins and removals belong to the file, so a file listed in two conversations is pinned or removed in both.
- Markdown, text, CSV/TSV and pictures (PNG, JPEG, WebP, GIF) on the hub's computer preview in the panel. In a Markdown preview only https links work; links within the document or to other files show as text. Everything else, such as web pages, PDF and Office files, and any file on another computer, opens in Persona's own file viewer in the same panel, where it can be made wide and Back returns to the list. A web page is drawn there in its sandbox, with scripts and the network off until you turn them on. The app reads such a file with your own access; the extension gets nothing of it.
- A local file that was moved or deleted stays listed and says so.

The entry ships hidden: turn on **Extension panels** in Settings › Interface Layout, in the toolbar or in the ⋯ menu.

### Conversations it cannot read

Persona keeps conversations with personal information (health, finance and others) from extensions until you allow it. The panel then says that it cannot read the conversation, not that it is empty. To allow it, open the Artifacts extension in Settings and look under **Personal information it may read**.

## Upgrading from 0.2

- The Artifacts page in the main navigation, the type tabs, the conversation drop-down, "From" lines and folded pictures are gone.
- Pins and removals are kept, since they are stored by file. A file removed before removals had a date stays removed, also when it is handed over again, until **Restore all**. A pinned file shows beside the conversation that made it, and nowhere else.
- The saved index of all conversations (`index`) is no longer read, and the extension no longer has access to it. The hub keeps the old value, so a rollback to 0.2 still has it, until the extension is uninstalled with its data.

## Requirements

- A Persona build that opens side panels from a conversation (`contributes.ui[].conversation`). Older hubs refuse this manifest.
- Local previews need the extension program to read files on the hub's machine. The official market runs extensions with the sandbox off. A package installed from a local file starts sandboxed, and the sandbox hides the home directory. The panel then still lists everything, never marks a file as removed, and explains in the detail view why there is no preview. To turn previews on, switch the sandbox off for this extension on the hub's machine, or on the admin page under **Extensions › Artifacts › Network and isolation**:

  ```sh
  personad extension sandbox artifacts off
  ```

  With the sandbox off the program can read whatever the hub's system user can. Artifacts itself reads only listed deliverables that pass the path policy below, and never writes to them. `personad extension sandbox artifacts on` turns the sandbox back on; the list, pins and removed items stay the same.

## Permissions

Every requested permission is read-only (plus the extension's own preference and metadata storage):

| Permission | Scope / Key | Why it is needed |
| --- | --- | --- |
| `assistant.read` | Hub RPC | Learn whether you let this extension read the Persona conversation beside the panel. |
| `agents.read` | Hub HTTP | Read the Agent session beside the panel, and be told when it ends. For a Persona conversation, read its replies and find the files its own tool calls wrote. |
| `machines.read` | Hub HTTP | Tell files on the hub's computer from files on other computers, and name those. |
| `storage` | Key `prefs` | Keep pins and removed files. |

## How it reads

- Only the conversation beside the panel is read, and only while the panel is open. The first time it is read from its first line to its last, 500 lines a page and up to 8 pages at the same time; after that, only what is new. Up to 64 conversations stay in memory.
- Over a restart or an upgrade, the last 64 conversations read are kept for up to 30 days in the extension's `cache/` folder on the hub's computer: file paths and names, when and how the conversation wrote or named them, and how far it was read. No messages are kept. The kept list shows only after the hub gives the conversation again and its lines are still the same ones; a conversation that was deleted, cleared or closed to this extension never shows it, and an archived one is read from its start. Once a day a conversation is read from its start again, in the background.
- For a Persona conversation the hub is asked for its words first, every time. When Persona keeps them from this extension, nothing else about it is asked for: neither what was said, nor what its tools did, nor how long it is. The same goes for a question that fails or gets no answer.
- When the hub or a computer is away for a moment, the list stays and is read again by itself.
- When pins and removals cannot be read, the list shows without them for the moment and asks again within seconds. A change made meanwhile is not saved, and the panel says so; what was kept before is never written over.
- A conversation is read again after 45 seconds at the earliest, or when the Agent session ends. **Refresh** reads it from the start, so files of messages that were taken back go away.
- What is known shows at once. A conversation nothing is known of waits up to 1.7 seconds. Then the panel shows the files found so far and how much of the conversation has been read, and fills in as it reads.

## Unified path policy and local preview security

Both artifact discovery and local file preview share the exact same hidden-directory and credential policy:

- **Catalog-ID lookup only**: UI state and actions carry opaque artifact IDs (`art_<hash>`). Arbitrary file paths supplied by a client are never accepted.
- **Home-alias deduplication**: Symlinked home paths (such as `/home/<user>` and `/data00/home/<user>`, plus `~/`) normalize to one canonical path and deduplicate into a single entry. The sandbox cannot resolve that symlink, so there `/<mount>/home/<user>` is taken for `/home/<user>`.
- **Symlink resolution before validation**: Local preview resolves `filepath.EvalSymlinks` and enforces the full policy on both the original path and the resolved real path.
- **Default-deny hidden directories with explicit deliverable allowlist**:
  - All dot-prefixed segments are blocked by default.
  - Only Persona's explicit deliverable folders are allowed: ordinary files and `.scratch/` under `<home>/.persona/assistant/`, `<home>/.persona/scratch/`, and project-level `<non-hidden-dir>/.scratch/`.
  - Any other hidden directory inside those folders, any other location under `~/.persona/` (`hub.json`, `operator.json`, `data/`, etc.), any credential/key filename (`.env*`, `*secret*`, `*token*`, `*credential*`, `*.pem`, `*.key`, `id_rsa*`), system roots (`/etc`, `/proc`, `/sys`, `/dev`), non-regular files, and non-deliverable extensions remain strictly blocked.
- **Size bounds**: Local text/CSV reads are capped at 2 MiB (text excerpts capped at 19,900 characters; tables capped at 8 columns × 80 rows), and raster image reads are capped at 4 MiB with magic-byte validation.

## Current limitations (V1)

- **What the app's viewer cannot show**: whether a file on another computer can be read is up to that computer being connected. A file the path policy above keeps out, such as a link to a credential, is not opened; its path can still be copied.
- **Files nobody hands over**: a file a command wrote is not listed when no reply names it. One that is named, but was neither written with a file tool nor named in a command, needs a `file:` line.
- **Files told from commands**: which files a command wrote is worked out from its text. For a Persona conversation, a command that does not say which folder a file is in counts only when the file was last written while that command ran, on the hub's computer. So a file that a script wrote without naming it, or that was changed again later, can be missing. In an Agent's session, such a file needs a `file:` line.
- **Persona conversations no longer in the hub's list**: their tool calls cannot be read, so nobody can tell which files they made, and the panel says so.
- **Very long replies**: the hub shortens them for extensions, and a `file:` line past the cut is not seen.
