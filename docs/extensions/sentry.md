# Sentry

[Documentation](../README.md) · [Source](../../extensions/sentry/)

Sends the errors and crashes of every part of Persona to your Sentry project, so problems show up there grouped, with their stack traces, releases and how often they happen.

| Extension point | Contribution | Behavior |
| --- | --- | --- |
| `error_reports` | `sentry`, all sources | Each report the hub gives (`error_reports.deliver`) becomes one Sentry event posted to the project's envelope endpoint. |

Needs a hub with the `error_reports` extension point (Persona #5533).

## What it sends, and what it never sees

The hub scrubs every report before an extension gets it: no message text, tokens, user names in paths, machine names, IP addresses or URL hosts and queries (see Persona's `docs/extensions.md`, "Error reports"). The hub also deduplicates retries, folds the same problem within 10 minutes into one report with a count, and rate limits each source.

Each event carries:

- `event_id`: derived from the report's source and id, so a report sent twice is one event;
- `release` `persona-<source>@<version>+<build>` and `dist` `<build>`, `environment` from the settings;
- `platform` by source (`go` for the hub, the manager and each computer's node, `javascript` for the web, `java` for Android, `cocoa` for Apple);
- tags `source` and `kind` (`exception`, `crash`, `anr`, `panic`, `log`), plus the report's own tags;
- the exceptions with their stack traces (innermost cause first, as Sentry lists them), breadcrumbs, the OS and the device model;
- native crashes (iOS): each frame's `instruction_addr` and its image as `package`, and the report's images as `debug_meta.images` (`macho`, the image UUID as `debug_id`, `image_addr`, `image_size`, `code_file`, `arch`; nwverse/persona#34818). With the app's debug symbols uploaded to the same project (Persona's release script does it when configured, nwverse/persona#34878), Sentry turns these frames into function names and lines; without them the frames stay as `<image> + <offset>`;
- `fingerprint`: the hub's, so Sentry groups by the same problem the hub folds by;
- `extra`: `count` (how many the hub folded into it), `previous_launch`, `received_at`.

No `server_name` and no user are set, and `sdk.settings.infer_ip` is `never`, so Sentry doesn't store the sending address (the hub's) as the user's IP. Sentry may still look up a coarse location (country, region, city) from that address and show it as the user's geo, even with the project setting "Prevent Storing of IP Addresses" on.

## Settings

| Setting | Default | |
| --- | --- | --- |
| DSN (secret, required) | — | The project's client key: Settings › Projects › your project › Client Keys (DSN). https, or http with `allow_http` on. |
| `environment` | `production` | The events' environment. |
| `sample_rate` | `1` | 0 to 1: the share of reports sent, at random. |
| `include_log_lines` | on | The hub's and the manager's log lines that read as errors (`kind: log`). Off: only exceptions, crashes, ANRs and panics. |
| `allow_http` | off | Also take an `http://` DSN, for a self-hosted instance that serves plain http. The DSN's public key and every report then travel unencrypted: anyone on the network path can read them and use the key to send events to the project. Turn it on only on a network you trust. With it off, an http DSN is refused and the extension doesn't start. |

Without a DSN the hub does not start the extension, the `error_reports` feature stays off, and nothing is collected by the hub or the apps.

## Limits and network

- At most 60 events a minute, and a queue of 200; beyond that reports are dropped (the hub has its own limits before).
- Sentry's rate limits are honored (`X-Sentry-Rate-Limits`, `Retry-After` on 429): reports until then are skipped, not queued.
- `permissions.network` is `*.sentry.io`, which covers the ingest hosts of sentry.io (`o<org>.ingest.sentry.io`, `o<org>.ingest.us.sentry.io`). A self-hosted Sentry on another domain is reachable only while the extension's sandbox is off (the default for the official marketplace).
- Proxies: requests follow the standard `HTTPS_PROXY` / `HTTP_PROXY` / `NO_PROXY` of the extension's environment. With the sandbox off, the extension has the manager's environment; if that sets a proxy that can't reach a self-hosted instance, add the instance's host to `NO_PROXY` there. The extension doesn't bypass proxies by itself: with the sandbox on, the hub's egress proxy is its only way out.
- Its log says each event id it sent (`sentry: sent event <id>`), never the DSN's key.
