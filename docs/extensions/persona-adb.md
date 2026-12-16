# Persona ADB direct

`persona-adb` lets the assistant operate an Android phone over ADB from a
Persona **node on the same LAN** as the phone (typically the owner's Mac). The
hub extension never reaches the phone network: it forwards tool calls through
the hub's `nodes.call` channel to the node program, which execs the local
`adb` binary. Pairing keys stay on the node.

It is the fast, low-latency alternative to `persona-phone`'s accessibility +
planner loop: atomic commands are tens of milliseconds on a good Wi-Fi link,
and the generic shell channel can write into custom-drawn fields that reject
accessibility text actions.

## Requirements

- A Persona node (Mac or Linux) online in the extension's `machines` setting,
  on a network that can reach the phone's wireless ADB endpoint.
- `adb` (Android platform-tools) installed on that node and discoverable on
  `PATH`, or an absolute `adb_path` in the extension configuration.
- The phone paired with wireless debugging (`adb pair` once; the pairing code
  is short-lived and is entered on the node terminal by the owner). USB works
  too.

The extension declares no direct network permission: the node process talks
to `adbd` through the node's own adb server.

## Tools

| Tool | Read/write | What it does |
| --- | --- | --- |
| `personaadb_devices` | read | `adb devices -l` rows: serial, state, model, transport. |
| `personaadb_doctor` | read | Node reachability, adb path/version, devices and allow-list. |
| `personaadb_screenshot` | read | `exec-out screencap -p`; saves the PNG in the extension data dir. |
| `personaadb_ui_tree` | read | `uiautomator dump` + `cat`; XML for bounds and labels. |
| `personaadb_shell` | write | One `adb shell` command line or exact `argv` array. No filter. |
| `personaadb_tap` / `personaadb_swipe` / `personaadb_key` | write | Deterministic `input` actions. |
| `personaadb_text` | write | UTF-8 input via clipboard → long-press → system Paste menu, with keyevent/ADBKeyboard fallbacks. |
| `personaadb_install` | write | `adb install` of an APK path on the node. |
| `personaadb_disconnect` | write | `adb disconnect` and lease reset (emergency stop). |
| `personaadb_audit` | read | Recent local audit records. |

Write tools are listed under `actions.*` and go through the hub approval card
when `require_confirmation` is on (the default). With cards disabled they are
listed in `tools.list` and called directly; every call is still audited.

## Chinese text into custom-drawn fields

On the tested Xiaomi/HyperOS listing screen, `input text` cannot emit Chinese
and `input keyevent 279` (`KEYCODE_PASTE`) is a no-op on the custom-drawn
description field. The verified path is:

1. write the text to the phone clipboard (`cmd clipboard set`);
2. tap the field to focus it;
3. long-press the same point (~0.8–1.2 s);
4. dump the UI tree and locate the system **粘贴 / Paste** menu item by label
   and bounds (coordinates are always read at runtime, never hard-coded);
5. tap the menu center and verify the field contents.

`personaadb_text` implements this as one call with a step trace, one menu
retry, and optional ADBKeyboard base64-broadcast fallback. The owner installs
and selects ADBKeyboard once if that fallback is needed.

## Safety

There is deliberately **no command blacklist**: the owner asked for an
unfiltered ADB channel. The guards are:

- Coarse intent classification for the approval card: uninstall, `pm clear`,
  recursive delete, `settings put secure` / grants / IME changes, install,
  reboot. Unmatched commands still run; the card shows the full command.
- Passwords, PINs, OTP codes, biometrics/captchas and final payment
  confirmation are always left to the owner; the shipped skill forbids
  automating them. This is a policy/skill boundary, not a technical block,
  because a generic shell can technically type anything.
- JSONL audit log in the hub data directory: time, tool, argv, confirmation
  mode, result, output byte count and SHA-256. Full outputs are not stored by
  default.
- `allowed_serials` restricts control to listed devices; empty means every
  `state=device` device the node sees.
- An in-process per-serial lease serializes writes from this hub. There is no
  cross-extension lock yet; the skill requires choosing one backend per task.

## Coexistence with `persona-phone`

The two extensions are independent and may both be installed. They can drive
the same physical phone, so a task must use one backend at a time: prefer
`persona-adb` for speed and custom-field Chinese input while the LAN node is
online; fall back to `persona-phone` (hub device relay) when the Mac/node is
offline or the phone left the LAN.

## Connection management

The owner pairs once with `adb pair <ip:pair-port>` using the six-digit code
from Developer options. The main wireless-debug port and IP can change after
restart or network change; the node rediscovers endpoints with
`adb mdns services` and retries `adb connect`. USB is a stable fallback. There
is no cross-network tunneling by design.

## Configuration

| Key | Default | Meaning |
| --- | --- | --- |
| `machines` | empty | One Persona machine id running the node program. |
| `adb_path` | empty | Absolute adb path on the node; empty uses `PATH`. |
| `require_confirmation` | true | Approval cards for write/action tools. |
| `allowed_serials` | empty | Serial allow-list; empty allows all authorized devices. |
| `command_timeout_seconds` | 30 | Bounded adb timeout for ordinary commands. |

## Tests

```sh
go -C extensions/persona-adb test ./...
```

Node tests drive a POSIX fake `adb` script under
`internal/adbnode/testdata/`; they cover device parsing, bounded output, PNG
capture validation, Paste-menu XML parsing and the full menu→tap text flow.
No real device or network is used.
