# Macro Radar

[Documentation](../README.md) · [Installation](../installation.md) · [Extension manifest](../../extensions/macro-radar/persona-extension.json)

Macro Radar (`macro-radar`) brings a structured macroeconomic calendar and five-market annotated trend charts into Persona using public feeds only (no sign-in or API keys):

- **Navigation page (`macro-radar`)**:
  - **7-column monthly calendar** with month navigation (`prev` / `next` / `today`), region & search filters, clickable day tiles, and daily agendas showing scheduled times, actual vs. forecast/previous values, and theme tags.
  - **Five-market real-axis arrow charts (`1280×720` PNG via `ui.image`, tap to zoom)**: plots the actual closing curve (US 10Y Treasury Yield `^TNX`, S&P 500 `^GSPC`, COMEX Gold `GC=F`, Hang Seng Index `^HSI`, or Shanghai Composite `000001.SS`) on the Y-axis and overlays directional macro impact arrows (bullish/upward and bearish/downward) with collision-avoided event labels.
  - **Historical & forward modes**: the current month shows both historical released events on the left of the `"today"` divider and upcoming catalysts on the right; navigating to a previous month switches the chart to a full-month historical review with that month's actual curve and released surprises.
  - **Custom catalysts & recurring schedules**: add one-off policy/earnings/event catalysts or monthly recurring rules (such as PBOC LPR on the 20th with weekend shift, and China Official PMI at month-end), pin or mute individual items, and optionally calibrate manual five-market impact scores (`-3.0` to `+3.0`).
- **Overview card (`macro-radar-today`)**: highlights today's and upcoming high-impact catalysts with quick access to the calendar page.
- **Inbox connector (`macroradar`)**:
  - Pre-event reminders (`macro_reminder`) within `remind_days` before high-impact or pinned events.
  - Post-release updates (`macro_release`) within 48 hours of actual prints or Federal Reserve monetary policy press releases.
  - Read-only assistant tools: `macroradar_upcoming`, `macroradar_recent`, `macroradar_detail`, `macroradar_impact_trend`, and `macroradar_status`.
- **Daily briefing (`routine_facts` / `macro-brief`)**: contributes today's releases, upcoming 7-day focus catalysts, and recently published actuals to Persona's scheduled briefings.
- **Assistant skill & gated local API (`assistant/gate.json`)**: lets the assistant query, trigger syncs (`POST /sync`), and—with user confirmation—create, update, archive events (`POST /events`, `POST /events/<id>/archive`) or manage recurring rules (`POST /recurring`) over the extension's authenticated Unix socket.

## Public data sources and network allowlist

All requests originate from the hub inside the extension sandbox and are restricted to four public HTTPS hosts:

| Host | Purpose |
| --- | --- |
| `api-one-wscn.awtmt.com` | Primary structured macroeconomic calendar (US, China, Eurozone, Hong Kong, Japan, UK). Syncs three contiguous windows (≤26 days each) covering the past ~38 days through at least the end of the current month / next 26 days, including actual, forecast, and previous values. |
| `nfs.faireconomy.media` | Optional weekly ForexFactory JSON supplement and fallback for overseas macro events. |
| `www.federalreserve.gov` | Optional official Federal Reserve monetary policy press releases RSS feed (FOMC statements and minutes). |
| `query1.finance.yahoo.com` | Six months of daily benchmark closes for `^GSPC` (S&P 500), `TLT` (US Treasury ETF), `^TNX` (10Y US Treasury Yield), `GC=F` (COMEX Gold Futures), `^HSI` (Hang Seng Index), and `000001.SS` (Shanghai Composite). |

## Configuration

| Key | Default | Description |
| --- | --- | --- |
| `regions` | `["US","CN","EU","HK"]` | Region codes retained during automatic sync (`US`, `CN`, `EU`, `HK`, `JP`, `UK`). |
| `min_importance` | `3` | Minimum star rating (`1`–`4`) kept from automatic feeds; 2-star items matching `watch_themes` are also kept. |
| `remind_days` | `3` | Days ahead (`0`–`14`) to send pre-event inbox reminders. |
| `sync_interval_minutes` | `60` | Background sync cadence (`15`–`720` minutes). |
| `watch_themes` | `["美债与利率","美股与科技","黄金与贵金属","港股与中概","A股与内需","能源与大宗"]` | Themes that elevate matching events in the calendar and inbox priority. |
| `triage_rules` | `""` | Optional custom inbox triage instructions for macro alerts; empty falls back to global inbox rules. |
| `enable_faireconomy_fallback` | `true` | Enable the weekly ForexFactory fallback feed. |
| `enable_fed_rss` | `true` | Enable the Federal Reserve official monetary policy RSS feed. |

## Storage and privacy

- All calendar state, custom catalysts, recurring rules, and cached market closes are persisted atomically to `<data_dir>/macro-radar.json` (with 90-day historical retention for auto-synced items; custom and pinned items are kept until archived).
- Corrupt data files fail safely without overwriting existing state.
- Chart PNGs are rendered in-process in pure Go (`CGO_ENABLED=0`) using system CJK fonts when available and falling back cleanly to embedded Go fonts.
