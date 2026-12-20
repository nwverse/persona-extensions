# RayNeo daily memory

[Documentation](../README.md) · [Source](../../extensions/persona-rayneo/)

This extension imports RayNeo daily memory transcripts on a schedule through the official RayNeo memory portal, without
switching phone bindings. It also supports optional transcript import from a paired device, summaries, a 30-day
timeline page, glasses short cards and read-only voice Q&A. All features are off by default.

The extension does not control recording or create to-dos.

## Requirements and permissions

- A hub that supports the extension's UI pages and device relay. The read-only preview page requires UI version 18 on a
  web or desktop hub.
- Hub scopes: `device.relay:wearable`, `kb.write` and `models`.
- Network permission: `memory-mcp.rayneo.cn`.
- The `gateway_token` secret is stored in the hub's encrypted secret field. Obtain it from the RayNeo app: open 小雷 →
  主页 → 记忆（分组） → 记忆传送门 and authorize only 全天智记. Enter only the token value, without a prefix or the whole
  connection description, in the encrypted secret field, not in ordinary configuration or chat.
- The extension has no `inbox.read` or `inbox.write` permission, cannot read inbox policy and cannot verify external
  policy changes.

## Setup for the official memory portal (optional)

The existing phone and glasses features work independently. Each extension instance is bound to one RayNeo account.

1. **Authorize only daily memory.** In the RayNeo app, open 小雷 → 主页 → 记忆（分组） → 记忆传送门. Put the token value
   in the encrypted secret field of this extension. Do not paste it into ordinary settings or chat.
2. **Verify the connection.** Keep official import off, save the secret and select "Verify official connection" on the
   extension page. Verification reads only one page with at most one fragment and does not save transcript text.
3. **Set the start time and trial import.** Enter a start time with a time zone, enable official import and save.
   Check the sensitive knowledge-base documents and the timeline with "Import official daily memory now". Disable device
   transcript import to avoid importing the same segment through both paths.
4. **Scheduled checks.** Enable scheduled import and the official daily memory schedule. Disabling the schedule stops
   scheduled checks only; locally stored copies and knowledge-base documents remain.
5. **Read-only preview.** Preview works even with official import, writing and scheduled checks off. After setting a
   start time with a time zone and saving an existing encrypted token, the owner opens "Today's official verbatim
   preview" on the extension page of a UI18-capable web or desktop hub. It shows today's source text read-only, does
   not cache it, does not write to the knowledge base, timeline or inbox, and does not call a model.
6. **Read-only preview and the old inbox switch.** The old official daily memory inbox switch remains disabled: it is
   retained for configuration compatibility but does not enable delivery. The extension page's "Today's official
   verbatim preview" shows today's source text read-only without enabling official import, without saving or caching,
   and without writing to the knowledge base, timeline or inbox. Existing device follow-up continues under its own
   settings.

## Optional whole-record summaries

With official import enabled, confirm whole-record summaries on the extension page to start a new consent period.
The extension records a baseline of existing clips. Only newly observed or changed clips after consent are eligible.
After a successful import or a manual request, the extension can send eligible text to the configured model for
analysis. It replaces detected credentials first. Cloud processing may incur fees. Check the summary against the
original transcript in the session details before relying on it. Automatic analysis skips quarantined or oversized
sessions and sessions with any clip outside the confirmed import window. If a known credential is still present
after filtering, the extension withholds the record from analysis, including during a historical trial.

Inbox delivery also requires the tagged release, separate inbox consent and active sync prerequisites described
below. Each eligible record has one updatable inbox card. After a restart or interrupted sync, summary cards wait
for a successful import to confirm the current window and eligible records. Pausing delivery stops new submissions. Resuming does
not backfill unauthorized clips. Turning off whole-record summaries clears private summary state and cancels
pending work. It preserves the original transcripts and knowledge-base documents and cannot recall copies already
delivered.

The separate historical trial requires its own confirmation. It can send one existing record of up to 64 clips
and 16 KiB to the configured model, which may incur fees. The extension displays the result in memory only and
leaves ongoing consent unchanged.

## Inbox delivery and consent

The old `gateway_inbox` and `gateway_context_inbox` switches are retained for configuration compatibility and remain
disabled. They cannot enable any new path. The only inbox paths are separately opted in and off by default.

### Independent verbatim-clause consent (may be incomplete, off by default)

This path takes effect only after explicit consent and is independent of the old inbox switches. It offers only
minimal contiguous source clauses produced after consent takes effect, plus time and a source-document pointer.
Clauses may not be the complete original wording; when a whole clause cannot be kept safely, the extension abstains.

Clauses may be processed by a configured cloud triage model and may incur fees. They may also trigger notifications,
external watch/alert delivery, task links, host tag policies, automatic processing or agent handoff. The verbatim
clause path does not call a model, reply, create to-dos or execute content. The plugin cannot guarantee inbox-only
delivery through a generic field. Prompt text and reply suppression cannot stop host actions.

Before a clause first enters the inbox, an ambiguous cancellation or rescheduling postpones the affected old clauses;
an explicitly unrelated subject stays independent, and later new commitments can still be collected. Copies already
delivered into the inbox or handed off cannot be recalled, and the extension does not claim they can be recalled.
Turning the consent off does not recall copies already in the inbox, and turning it back on does not backfill earlier
records.

### Two-stage tagged inbox path (off by default)

Stage 1 (`gateway_tag_setup`) sends only a fixed non-personal setup status item through inbox collection: it uses an
independent setup thread, fixed `fyi` tier and a fixed dedicated chat tag. Its fixed card says only that the card sets
up an inbox rule and contains no transcript text; delivery state is shown on the extension settings page, and the card
does not claim a live delivery state. The item contains no official transcript text, personal information, link, reply
target or ownership claim.

An authorized external supervisor must verify that setup item and create or read back a policy with exact values
`source=rayneo`, the fixed dedicated chat tag value, `twin=never`, `auto_agent=manual` and an empty tier. A failed save
or a conflict with the same target must stop rather than silently overwrite.

Stage 2 requires enabling the separate `gateway_tagged_inbox` consent first, then enabling `gateway_tag_release`
after supervisor confirmation. The extension has no `inbox.read` or `inbox.write` permission, cannot read the policy
and cannot make the administrator check and later collection atomic. Only after release does it send new clauses with
the same dedicated tag. Real rows carry no fixed tier, link or ownership claim.

The settings page shows one mutually exclusive state: not established, waiting for release, missing sync
prerequisite, paused, or released. It does not show a stale "not started" hint.

Disabling any switch, changing configuration, a failure, restart or rollback never automatically releases earlier
content. Disabling does not recall copies already in the inbox or handed off. The same consent cautions apply: clauses
may be incomplete, may incur cloud triage fees, and may trigger notifications, external watch/alert delivery, task
links, host tag policies, automation or host handoff; the plugin cannot block those host actions, and prompt text or
reply suppression cannot prevent them. Already delivered or handed-off copies cannot be recalled.

For rollback, stop delivery first and keep existing policy protections. Record whether the policy was newly created or
reused. Policies that already existed, were reused, were later modified, have uncertain ownership or still have
leftover entries exposing risk must not be deleted. Only a policy confirmed to be newly created by this run, unmodified
and with no leftover entries exposing risk may be considered for targeted deletion by its exact read-back ID.

## Configuration

All features default to off. The extension has 16 configuration properties:

| Property | Default | Purpose |
| --- | --- | --- |
| `gateway_since` | empty | Official import start time, inclusive, with a time zone such as `2026-12-15T14:00:00+08:00`. RayNeo returns its authorized window; fragments earlier than the start are filtered in memory. Changing the start does not delete imported material. |
| `gateway_enabled` | `false` | Allow importing official daily memory. Writes to the sensitive knowledge base and keeps up to 30 days of local plaintext timeline. Importing alone does not call a model or create to-dos. |
| `gateway_periodic` | `false` | Check official daily memory every 5 minutes after official import is enabled; requires the official daily memory schedule. Invalid authorization pauses; verify again after updating the secret. |
| `gateway_inbox` | `false` | Retained legacy switch; stays disabled even if enabled and cannot enable the new independent consent. |
| `gateway_context_inbox` | `false` | Retained legacy verbatim-clause switch; stays disabled and cannot enable the two-stage tagged path. |
| `gateway_tag_setup` | `false` | Stage 1: send the fixed non-personal setup status item only. Off by default; requires explicit consent. |
| `gateway_tag_release` | `false` | Stage 2: release tagged real clauses after setup exists, separate consent is on and an authorized external supervisor has verified the inbox policy. Off by default. |
| `gateway_tagged_inbox` | `false` | Independent consent for tagged real clauses (minimal contiguous source clauses, possibly incomplete). Off by default; requires setup and supervisor verification before release. |
| `push_enabled` | `false` | Allow glasses short cards to the selected paired phone's currently connected glasses. The phone must also authorize separately. |
| `voice_enabled` | `false` | Allow native voice Q&A from the selected paired Android device; also requires enabling on the phone. |
| `voice_model` | empty | Optional candidate model for native voice Q&A; blank follows the extension's model settings. |
| `import_enabled` | `false` | Allow importing device transcripts from a selected online paired device. |
| `summarize_enabled` | `false` | Generate summaries for new transcripts through Persona's extension model purpose (default follows information processing and may use cloud services and incur fees). Summaries are saved separately as sensitive documents; a model failure keeps the source text and creates no to-do. |
| `triage_rules` | empty | Triage rules for RayNeo follow-up candidates; blank uses the inbox's global rules. |
| `review_enabled` | `false` | Extract device memory clues and inbox candidates from likely self-authored fragments after summaries and phone speaker separation are enabled. |
| `periodic_enabled` | `false` | Automatically sync device transcripts every 5 minutes while import is allowed. Each device batch pulls at most 10 consecutive records, up to 12 batches (120 records) or about 100 seconds per run. |

The encrypted secret `gateway_token` is optional at the schema level but required for official portal features.

## Timeline, devices and other features

- The sidebar 「智记」 page shows sessions, summaries, chapters and verbatim lines for the last 30 days.
- Official transcript source text is stored in the extension's private directory. The device timeline can be cleared
  separately.
- Device transcript import reads from a paired online device selected on the extension page; summaries are optional.
- The glasses short card is independent of transcript import and sends only to the selected phone's currently connected
  glasses; the phone must also authorize, and cards may be seen by bystanders or retained by the glasses.
- Native voice Q&A accepts short questions from the selected paired Android device, answers through the extension's
  model purpose without writing to the daily memory or acting for the owner, and also requires phone-side opt-in.
- The extension never controls recording or creates to-dos.
