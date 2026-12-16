# 2D Avatar (avatar2d)

[Documentation](../README.md) · [Source](../../extensions/avatar2d/)

This extension (id `avatar2d`) gives the [Realtime Voice](../../extensions/voice/README.md) extension an avatar service that runs on the hub's own CPU. It draws a talking 2D character from a character pack: a base picture plus eye and mouth sprites, with small mesh warps for breathing and head motion. During a call it reads the reply audio, picks mouth shapes from it, adds blinks, idle motion and expressions, and publishes the video into the call's LiveKit room as the avatar participant. It needs no GPU and no cloud service.

This page describes version 0.2.0. When the manifest shown in the install preview disagrees with this page, the manifest wins.

| Extension point | Contribution | Behavior |
| --- | --- | --- |
| `ui` | `packs` (角色包), `extension_page` | The engine's state, the character library with the active pack, a pack's details (activate, delete), and how to upload a pack and connect the voice extension. |
| `mcp_tools` | `avatar2d_status`, `avatar2d_packs` | Read-only tools for the assistant and coding Agents: the engine's state and the library. They return names, numbers and plain sentences, never a picture or a key. |

## Before you use it

- **Sandbox off.** The voice extension connects to the avatar service at a loopback address on the hub's machine, and the engine joins the LiveKit room over WebRTC. Inside the sandbox neither works: on Linux the sandbox has a network namespace of its own whose loopback is not the hub's, on macOS its profile allows no network but the egress proxy, and the proxy carries no WebRTC media. Installed from the official market, the sandbox is off by default. A package installed from a file, a URL or another market starts sandboxed; turn it off on the hub's machine with `personad extension sandbox avatar2d off`, or under Network and isolation on the extension's page in the admin UI. The voice extension needs its sandbox off for the avatar too (its own guide says so).
- **System.** Use Linux (glibc 2.28 or newer and the standard C++ runtime) or macOS, on x86-64 or arm64. The Go executable contains the engine and pack importer.
- **OpenH264 Video Codec provided by Cisco Systems, Inc.** The binary is not included. With `openh264_enabled` on, the first start fetches the matching [Cisco 2.7.0 release](https://github.com/cisco/openh264/releases/tag/v2.7.0) directly from `ciscobinary.openh264.org` over HTTPS and checks the archive and library SHA-256. Later starts verify and reuse the library. The owner can disable or re-enable it in settings. See the [complete binary licence](../../extensions/avatar2d/assets/OPENH264.txt), including limits on covered uses.
- **Offline.** Obtain the matching file directly from Cisco, decompress it and set `openh264_path` to its absolute path. A configured file must pass the same library check; there is no network fallback. Without a working codec, `/health` and `avatar2d_status` show the reason and calls return 503.
- **Same machine as the voice extension.** The service listens on loopback only, so the voice extension must run on the same hub.

## Connect the voice extension

1. Install this extension, turn its sandbox off if it is on, and wait until its page shows 运行中.
2. Get the service key. On a device with full access, ask the hub:

   ```sh
   curl -H "Authorization: Bearer <device token>" https://<hub address>/api/v1/extensions/avatar2d/service
   ```

   The answer is `{"url": "http://127.0.0.1:18790/launch", "key": "…"}`. On the hub's machine the same key is in the extension's data directory, `keys/service.key`. The engine creates it on first start (32 random bytes, hex, mode 0600) and never logs it.
3. In the voice extension's settings, set:
   - **数字人服务** (`avatar_url`): `http://127.0.0.1:18790/launch` (the `url` above; it follows **服务地址** here).
   - **数字人服务 Key** (`avatar_key`): the `key` above.
   - **LiveKit 服务器** (`avatar_room_url`) and its API key and secret, as the voice extension's guide describes. A LiveKit server on the same machine keeps the media local.
   - Leave **数字人形象 ID** (`avatar_id`) empty to use the active pack, or put a pack's id to always use that pack.
4. Start a call in the app. The poster (the character at rest) shows first and the live video fades in over it.

A call the service cannot take (more calls than **同时通话数**, the engine not running) goes on with voice only, as the voice extension does without an avatar.

## Upload a character pack

The app's own file picker for extension pages is a pending Persona change. Until it lands, upload a pack's zip through the hub from a device with full access, as the raw request body:

```sh
curl -X POST -H "Authorization: Bearer <device token>" -H "Content-Type: application/zip" \
  --data-binary @mypack.zip "https://<hub address>/api/v1/extensions/avatar2d/packs?name=mypack.zip&activate=1"
```

- `activate=1` makes the pack the active one once it is imported (from the next call). Without it the active pack stays as it was; choose later on the page or with `PUT /api/v1/extensions/avatar2d/active` `{"pack": "<id>"}`. Until the first upload the library holds a placeholder of plain geometric shapes, so a call always has something to show.
- `as=new_version` (the default) adds a version when the library already has a pack with that id; `as=new_pack` imports it beside the existing one.
- A zip holds either a ready pack (`pack.json` with its pictures, at the root or in one top-level folder) or parts: `base.png`, the eye and mouth sprites, and a `rects.json` with their positions (`{"eyes": [x, y, w, h], "mouth": [x, y, w, h]}`), from which the engine builds the pack.
- The answer is `201` with the pack, its version and any warnings, or `422` with `errors` and `warnings`. Each problem says in plain Chinese what is wrong, what happens because of it and how to fix it, for example 「眼睛图是 200×80，位置框是 180×80，两者要一样大。」. Errors block the import; warnings do not.

On the page, tap a pack for its details: 设为当前 makes it active from the next call, 删除这个角色 deletes it with every kept version after a confirmation. The active pack cannot be deleted.

**本机角色包目录** (`pack_path`) uses a pack directory already on the hub's machine instead of the library, read where it is. The setting is checked before it is saved: the directory must exist, hold a `pack.json` of format `rig2d-pack` version 1 and stay within the size limits below, and every picture it names must load at the size it declares. While it is set, calls use that pack and the library's active choice waits: the engine refuses to switch packs (`PUT /active` answers `409`), so the page offers no 设为当前 and says to clear the setting first. The directory shows in the library as 本机目录; it is changed or removed only through the setting.

## Settings

| Setting | Default | Meaning |
| --- | --- | --- |
| **本机角色包目录** (`pack_path`) | empty | A pack directory on the hub's machine, used instead of the library. |
| **服务地址** (`listen`) | `127.0.0.1:18790` | Where the contract service listens: `127.0.0.1` or `localhost` with a port from 1024 to 65535, nothing else. Change the voice extension's **数字人服务** with it. When another program already holds the port, the engine is not started: the page names the address and the extension tries again on its backoff. |
| **同时通话数** (`max_sessions`) | 4 | At most this many calls get an avatar at once (1 to 8). |
| **画面** (`quality`) | `auto` | The size of calls that ask for no size: square `512`, `720`, or `auto`, which picks `720` when the CPU self-test at start estimates it within the budget below, otherwise `512`. A call that asks for a size (below) gets that size instead. |
| **启用 OpenH264 视频编码** (`openh264_enabled`) | on | Enable or disable OpenH264 Video Codec provided by Cisco Systems, Inc. |
| **本机 OpenH264 动态库路径** (`openh264_path`) | empty | Absolute path to a verified Cisco 2.7.0 library instead of downloading it. |

A change restarts the extension, and with it the engine; a call in progress ends with voice only.

Automatic upgrades do not interrupt calls. From the launch of a call until it ends, also when it fails, the extension tells the hub how many calls it serves (`host.busy`), and the hub holds automatic upgrades while that number is above zero. The extension repeats the number every 5 minutes during a call, since the hub forgets it after 30 minutes. An upgrade or restart the owner starts goes ahead at once. Hubs that predate the signal ignore it.

### Picture size

The launch request's `video` object may carry `width` and `height` (multiples of 16) next to `max_side`, `fps` and `codec`. With both, the call is rendered and encoded at exactly that size, for example 448 × 768 (portrait, 7:12): a crop of the character's canvas at that aspect, framed by the pack's `poster.crop`, scaled to the size. Without them the call is square as before (the size above, or `max_side` when smaller). The answer says what will be sent: `"video": {"width": 448, "height": 768}`. When the size had to change it adds `"capped": {"from": [w, h], "reason": …}`: `multiple_of_16` (rounded down) or `max_size` (a side above 2048). The CPU budget never makes a call smaller than it asked for.

The start-up self-test renders, converts and encodes 16 frames of a reply (mouth shapes, head motion, a nod and a blink) at 25 frames a second for 448 × 768 and each square size. It paces them like a call: between frames the CPU idles, and a frame then costs far more than in a tight loop. The budget is the extension's 2 cores shared by **同时通话数** calls, half a core each at 4 calls. A size whose estimate is over it is listed in `/health` as `video.over_budget` and in `/status` as `quality.over_budget`, and the log says so at start. A call launched over the budget still gets its size; the launch is logged and counted in `over_budget_calls`, and its entry in `stats/calls.jsonl` carries `over_budget_ms`. The poster takes the same `?width=&height=` and is then the first frame of such a call, pixel for pixel; without them it is square. 448 × 768 and the square size are prepared when the engine starts, so the first call at either size starts as fast as any other.

## Listening motions (listen.v1)

While the user speaks, the voice extension can drive the avatar too: after each thing the user says, a listen-only realtime model picks one nonverbal reaction (a nod, a glance away, a soft smile) and the voice extension sends it to the engine. The engine declares this with `"extensions": ["listen.v1"]` in the `controls` object of its launch answer and of `/health`, next to the controls v1 fields (`version`, `expressions`, `variants`, `variant`), and the voice extension sends motions only to an engine that declares it.

A motion is the LiveKit RPC `persona.avatar.motion` with a JSON payload:

```json
{"channel": "head", "action": "nod", "intensity": 0.6, "duration_ms": 800, "source": "listener"}
```

`intensity` (0.1 to 1, default 0.6), `duration_ms` (300 to 5000) and `source` (informational) are optional. Like `persona.avatar.expression` and `persona.avatar.variant`, only the call's agent participant may call it (otherwise `not_allowed`), and the three share one rate limit per call (otherwise `busy`). The vocabulary:

| Channel | Actions |
| --- | --- |
| `face` | `neutral`, `soft_smile`, `smile`, `surprised`, `eyes_wide`, `thinking`, `concerned`, `shy` |
| `head` | `nod`, `double_nod`, `shake_soft`, `tilt_left`, `tilt_right`, `lean_in`, `pull_back`, `look_down` |
| `gaze` | `center`, `avert_up_right`, `avert_up_left`, `avert_down`, `avert_side`, `glance_away` |
| `blink` | `blink`, `slow_blink` |
| `gesture` | `hand_chin`, `wave_soft`, `hands_clasp`, `shrug_soft` |

The engine takes each motion through these steps:

1. **Correction.** The channel and action are trimmed and lower-cased. Known mistakes are mapped first: `gaze.look_down`, `gaze.down` and `head.avert_down` become `gaze.avert_down`. An action that is not in its channel, or comes with an unknown channel, moves to the one channel that has it (`face.nod` becomes `head.nod`). Anything else is `unknown_motion`; a payload without a channel or an action is `bad_request`.
2. **Cap.** The intensity is clamped to 0.1 up to the character's `intensity_max`, the duration to 300 to 5000 ms. Without a duration the expression keeps its own.
3. **Compile.** The 2D engine animates the controls v1 expressions only, so each motion maps to a list of them, best first (table below). The first one the pack has is shown, its intensity multiplied by the factor given. A motion the pack can show with none of its expressions, and `gaze.center` always, is not shown (`unsupported`).
4. **Cooldown.** A motion shown less than 4 seconds ago in the same call, after correction, is not shown again (`cooldown`). A motion that is not shown does not restart the cooldown.
5. **Gate.** The listen-only model reacts to every utterance, and a quiet character should let some of them pass without moving: the motion is shown with the probability `react` of the character's temperament, otherwise not (`gated`).

| Motion | Shown as (else) |
| --- | --- |
| `face.neutral` | `neutral`: releases every expression |
| `face.soft_smile`, `face.smile` | `smile` × 0.55, `smile` |
| `face.surprised` | `surprised` (else `eyes_wide` × 0.9) |
| `face.eyes_wide` | `eyes_wide` (else `surprised` × 0.8) |
| `face.thinking` | `thinking` (else `tilt` left × 0.5) |
| `face.concerned` | `thinking` × 0.5 (else `tilt` left × 0.4) |
| `face.shy` | `smile` × 0.4 (else `tilt` right × 0.4) |
| `head.nod`, `head.double_nod` | `nod`; two nods 400 ms apart |
| `head.shake_soft` | `tilt` left × 0.45 |
| `head.tilt_left`, `head.tilt_right` | `tilt` left, `tilt` right |
| `head.lean_in`, `head.pull_back`, `head.look_down` | `nod` × 0.45, `surprised` × 0.45, `thinking` × 0.4 |
| `gaze.avert_up_right`, `gaze.avert_up_left` | `thinking` × 0.6 |
| `gaze.avert_down`, `gaze.avert_side`, `gaze.glance_away` | `thinking` × 0.4, × 0.5, × 0.45 |
| `gaze.center` | nothing (`unsupported`) |
| `blink.blink`, `blink.slow_blink` | `blink` |
| `gesture.hand_chin` | `thinking` × 0.75 |
| `gesture.wave_soft` | `smile` × 0.7 (else `nod` × 0.5) |
| `gesture.hands_clasp`, `gesture.shrug_soft` | `nod` × 0.4, `tilt` right × 0.65 |

The answer is a JSON string: `{"ok": true, "shown": true, "channel": "head", "action": "nod"}` with the corrected channel and action, `{"ok": true, "shown": false, "reason": "cooldown"}` (or `gated`, `unsupported`) for a valid motion that is not shown, and `{"ok": false, "error": "bad_request"}` (or `unknown_motion`, `not_allowed`, `busy`) for one that is refused. A shown motion starts at the next frame, whether or not a reply is playing. An interruption (`lk.clear_buffer`) drops the motions that have not started and fades out the others, as it does with expressions. Each call's entry in `stats/calls.jsonl` counts them under `motions`: `shown`, `cooldown`, `gated` and `unsupported`.

The temperament comes from the character pack, an optional top-level `listen` object in `pack.json` (or in the `rects.json` of an upload built from parts):

```json
"listen": {"temperament": "lively", "react": 0.8, "intensity_max": 0.7}
```

| Key | Meaning |
| --- | --- |
| `temperament` | `quiet` (react 0.5, intensity_max 0.45) or `lively` (react 1, intensity_max 0.85). Default `quiet`, also for a pack without a `listen` object. |
| `react` | The chance from 0 to 1 that a motion past the cooldown is shown. Overrides the temperament's. A lively character at 1 is never gated. |
| `intensity_max` | The highest intensity of a motion, from 0.1 to 1, before the factor in the table above. Overrides the temperament's. |

Other keys and values out of range are rejected when the pack is imported or checked, like any other error in `pack.json`, for example `pack.json: listen.react: expected a number in [0, 1], got 1.5`.

## Status and the assistant

`avatar2d_status` answers the extension's state (`installing`, `starting`, `ready`, `error` with the reason), the codec version and availability, and once the engine runs: the active pack and version, the calls in progress, the output size and the library's size. `avatar2d_packs` lists the library (`versions: true` adds every kept version) and says whether **本机角色包目录** is in force (`pack_path_in_use`). Both are read-only, offered to coding Agents too, and leave out any field named like a key or token.

Through the hub, a device with full access also reaches the engine's management API at `/api/v1/extensions/avatar2d/<path>`: `GET /health`, `GET /status`, `GET /packs`, `GET /packs/{id}`, `POST /packs`, `PUT /active`, `DELETE /packs/{id}`, `GET /service`, `GET /calls`, `POST /launch`, `DELETE /launch/{sid}`, `GET /launch/poster`. Other callers get `403`. During codec preparation or startup, `GET /health` answers the state and every other path `503` with the reason. Send the LiveKit token inside the JSON launch body, not as a query parameter. Use the device authorization header for hub routes. The direct loopback listener instead requires the service key.

## Data and limits

Everything lives in the extension's data directory (`~/.persona/extensions/data/avatar2d/` with the built-in manager), with no symbolic links:

| Path | What |
| --- | --- |
| `packs/<id>/<version>/` | Imported packs, unchanged once imported. |
| `state.json` | The active pack, version and look. |
| `imports/` | Uploads being checked; removed after 24 hours. |
| `keys/service.key` | The contract service's key. |
| `local_state.json` | Selected variant of a local pack. |
| `stats/calls.jsonl` | The most recent 50 calls: timings, counts, pack ID and a hashed call ID. `end` is `ended` for a call the voice side ends, also while the avatar is still joining the room, and `error` when the avatar failed. |
| `openh264/` | Verified Cisco library. Scaled views are cached in memory. |

Limits: an upload up to 200 MB; a pack up to 300 MB and 2,000 files unpacked, pictures up to 4,096 pixels a side (larger than 2,048 are scaled to 2,048 for drawing); the whole library up to 1 GiB, with a warning at 800 MB, so that an upgrade's data snapshot can always be restored; the newest 3 versions of each pack are kept.

Uninstalling deletes the data directory, packs included, unless you keep the data. Afterwards clear the voice extension's avatar settings, or calls try a service that is gone and go on with voice only. Install the extension on the hub the apps use (the center of linked hubs): each hub keeps its own library.

## Privacy

- The bundled example is a geometric placeholder. Imported characters are private and never published.
- Pictures leave the hub only to the owner's devices: the poster and the video go through the voice extension's call to devices with full access; the management API answers devices with full access only.
- Nothing goes to a model: the assistant tools return no picture bytes and no keys.
- The contract service listens on loopback only and requires its key, so other programs on the machine cannot start sessions or read the poster.
- Logs and statistics hold numbers and opaque ids, never pack names, text, addresses or keys.

## Troubleshooting

| Symptom | What to do |
| --- | --- |
| OpenH264 cannot be downloaded | Check access to `ciscobinary.openh264.org` and retry, or set the absolute path to a library downloaded from Cisco. |
| SHA-256 mismatch | Do not load the file. Check platform and version, replace the invalid local copy or remove the bad cached file and restart. |
| Calls have no avatar | Check that this page says 运行中, that the voice extension's **数字人服务** matches **服务地址** here and its key is the current `service.key`, that both extensions have the sandbox off, and that **同时通话数** is not used up. |
| The library cannot load | Check the system architecture and Linux C++ runtime. Other libraries and unsupported platforms cannot be substituted. |
| The page says the service address is taken | Another program listens on **服务地址**'s port. Pick another port here (and in the voice extension's **数字人服务**), or stop that program; restart the extension. |
| OpenH264 disabled | Turn it on in settings to resume video calls. |
