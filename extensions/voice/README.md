# Realtime voice (实时语音)

[简体中文](README.zh-CN.md) · [Extension development](../../docs/development.md) · [Installation](../../docs/installation.md)

Full-duplex voice conversations with Persona in the apps, and meeting transcription on the hub, over **your own GPT-Live-compatible realtime service**. This is the official package of the hub's former built-in `voice` extension (`personad voice`, the hub's `server/internal/modules/voice`): the same id, contributions, secrets and settings, as a program built with the official Go SDK. It needs a hub at build `202611281613` or later (`engines.persona`), which hands an existing form-configured built-in `voice` over to this package in place, and gives the package the scoped hub access and the `agent.changed` event it runs on (nwverse/persona#17859, #17856, #17894).

| Extension point | Contribution | Behavior |
| --- | --- | --- |
| `voice` | `voice` | The apps' calls: `GET /ws` (the call wire, protocol 1 and 2), `GET /info` (its features: target, runs, asks, resume, suspend, speak, meeting, dictation…), `GET /models`, `GET /voices`, `POST /speak`. |
| `transcription` | `gpt-live` | Meeting transcription jobs on the hub (`GET /transcription/gpt-live/ws`, `…/info`), live and replay. |
| `events` | `runs` | Subscribes to `agent.changed`: a content-free "this conversation changed, or its turn ended" that wakes a call's runs at once. |

The apps pick the running `voice` extension by kind, so no client changes.

## Setup

1. Have a GPT-Live-compatible realtime endpoint (`wss://<host>/v1/live`; the `codex` and OpenAI `realtime` dialects work too) and its API key.
2. Install the extension, set **服务地址** (the address) and paste the key into **API Key**. The key is a required secret: until it is saved the hub shows the extension as needing setup and does not start it.
3. Optionally set a streaming TTS endpoint (`tts_url`, OpenAI-compatible `…/v1/audio/speech`) and its own key (`tts_key`).
   Requests carry `"stream": true` (dropped for the call if the endpoint refuses it), and the sample rate is also read from an audio `Content-Type` (`audio/L16; rate=22050`). A voice that synthesizes slower than real time, one request at a time, still plays without stop-start. The extension keeps one piece queued ahead and sends a piece that brought no audio once more. It holds a reply until the measured speed says the rest will arrive in time (at most 20 s), so such a voice starts a little later. Each reply logs one numbers-only line (`tts pieces (turn N): …`).

Each key is bound to its address: changing the host of `url` (or of `tts_url`) clears its key, and a key cannot be saved while its address is empty. The hub keeps this for the official package as for the built-in.

## Permissions

No full hub token (`hub_api`). The program asks for five named scopes and nothing more:

| Scope | What for |
| --- | --- |
| `kb.read` | `search_knowledge` (`GET /api/v1/kb-search`) |
| `agents.read` | the bound conversation, its transcript, cards and the triage switches; the `agent.changed` event |
| `agents.control` | sending a delegated task, answering a card, Stop |
| `machines.read` | the computer's name and whether it is online |
| `assistant.ask` | the main conversation (where it runs, starting one) |

Outbound network: only the addresses you write in `url` and `tts_url` (`config:url:http`, `config:tts_url:http`: `ws://` and `http://` allowed for a service on your own network).

## Differences from the built-in

The package runs on an extension's token, so it sees what every extension sees:

1. Conversations in a space (such as the health space) cannot be called, and private cards are neither announced nor answered by voice.
2. What a call says to the main conversation no longer counts as your own input for recovering a reply that went missing.
3. When a turn arrives from elsewhere, only the built-in Lark bot is named; any other channel is "another channel" (the hub's channel list is not open to extensions).
4. **1.0.0 writes no call archive.** `archive_machine` and `archive_dir` stay in the form (marked "需要 1.1.0") so an upgrade and a rollback keep them; a hub whose built-in has an archive computer set is not offered the upgrade and keeps the built-in. Archives come with 1.1.0 through the hub's create-only file delivery.
5. Only the settings form configures it: hub.json's upstreams, `ssh`, `key_file`, `key_command`, the `fake` dialect and a quota gateway's upstream stay with the built-in (a hub with any of them is not offered the upgrade).
6. A meeting call checks its room by the session row (`origin` `meeting`, `origin_ref` the recording); a room whose meeting ended (`409 meeting_ended`) ends the call as "not a meeting's room".
7. Changes reach a call through `agent.changed`, with the built-in's 5-second look kept as the fallback; a conversation on another manager's computer is followed by the look alone.
8. The owner's language is the one the hub gave at start (`initialize`'s locale); the settings form is Chinese, with the TTS fields also in English and Japanese, as the built-in's.
9. Missing key: the package shows "needs setup" and does not start; the built-in ran and said so in `/info`.

## How the port is kept honest

The program is the built-in's code. `tools/portcheck/check.sh` checks it against the persona revision in `port.json`: 57 files are the hub's as they are (imports rewritten), the minimal copies of the hub's private packages (`internal/{channel,transcript,compat,nodeproto,prompts,i18n,lazyre}`) are its declarations byte for byte, `internal/hubapi` is the hub's `proto` types cut down to the fields read (checked to be exactly that), the templates and catalogs are copied byte for byte, and every other file is listed with what changed and why. `tools/portcheck/extract.sh` regenerates the copies; `tools/portcheck/hub-fixtures.sh` regenerates `testdata/hub`, the hub's own encoding of the types read, which `TestHubTypesDecodeHubFixtures` decodes.

## Development

```sh
go -C extensions/voice test -race ./...
extensions/voice/tools/portcheck/check.sh   # fetches persona at port.json's revision, or pass a checkout
scripts/package.sh voice
```
