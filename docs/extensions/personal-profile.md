# Personal Profile

[Documentation](../README.md) · [Source](../../extensions/personal-profile/)

**Personal Profile** (个人档案) adds a local, encrypted personal information page to the main navigation (`nav_page`). All records, usage profiles, aliases, tags, and sensitivity policies are stored in a single AES-256-GCM authenticated file (`vault.pv`, mode `0600`) under the extension data directory.

## Set up passwordless access

Open Personal Profile on a host with managed secrets. A new passwordless vault gets a random 32-byte key stored by Persona for this installation. The encrypted file alone is **not** a portable backup. Before moving to another installation, enable a master passphrase and back up the newly encrypted file. Valid manual keys take precedence. Do not replace a working key with a new one in settings.

For an older host without the secrets callbacks, or to choose a manual key before first use, follow these steps.

1. Generate 32 random bytes with a trusted local generator, for example `openssl rand -hex 32`. Do not use a password or paste the result into chat.
2. **Keep an independent backup of the key** in a secure location outside Persona and off this device. Automatic upgrade snapshots do not include Manager secrets. A passwordless vault cannot be recovered without its key.
3. In **Settings › Extensions › Personal Profile**, enter the 64 hexadecimal digits in **Local encryption key** (`vault_key`) and save. Persona Manager stores the secret encrypted and supplies it to the local process at initialization.

In passwordless mode, a missing, malformed or wrong key leaves an existing vault locked. If authentication fails, the extension never creates a replacement or overwrites the existing file.

## Add a master passphrase and keep a recoverable backup

After saving your first record, you can enable a master passphrase in **Personal Profile**. Use a unique passphrase of at least eight characters. Argon2id derives a wrapping key from the passphrase and a random salt. Enabling or changing the passphrase, or returning to passwordless mode, generates a fresh data encryption key (DEK), re-encrypts the entire vault and advances its version. **The old `vault_key` cannot unlock a passphrase-protected vault.**

The vault locks again after 15 minutes of inactivity or a process restart. You can also lock it immediately. Unlock it on the **Personal Profile** page, never in chat. While locked, the assistant cannot look up records or expiry alerts, stage drafts, request approval or commit changes. Locking discards pending drafts. Review the record before requesting a fresh draft and approval.

Keep an encrypted backup of `vault.pv` and store its credential separately. Verify the backup with the key or passphrase in use **when that copy was made**. Changing the live passphrase does not update older backups. Restore a verified copy to a fresh data directory before replacing any working data. The local recovery routines can also re-encrypt a verified backup under a new passphrase or a new passwordless key. There is no reset that recovers a file without its original credential.

## Choose a record template

The vault and bundle API support 13 built-in templates and reusable custom types. The updated picker and custom type editor will ship in a separate UI change.

| Template | What it stores | Assistant drafts |
| --- | --- | --- |
| Identity (`identity`) | Name, optional gender, display name and alias, not identity documents | Yes; display name and alias default to L1 |
| Contact (`contact`) | Phone, purpose and email | Yes |
| Address (`address`) | Recipient, phone, region, street and postal code | Yes |
| Invoice (`invoice`) | Company name, tax ID, company contact and bank details | No bank account numbers |
| Utility account (`utility_account`) | Service, provider, customer number and note | Yes |
| Key contact (`key_contact`) | Relationship, phones, address, birthday and note | Yes |
| Custom (`custom`) | Category and multiline `entries`, plus legacy label/value pairs | Yes; keep category and field names non-sensitive |
| Bank card (`bank_card`) | Account alias, bank, branch, card type, holder and number | Owner only |
| Document (`document`) | Type, holder, number, issuer, issue and expiry dates | Owner only |
| Emergency health (`emergency_health`) | Blood type, allergies, medical notes and emergency contact | Owner only |
| Vehicle (`vehicle`) | Plate, model, VIN, engine number, insurer, inspection and insurance dates, note | Owner only |
| Insurance policy (`insurance`) | Insurer, policy type and number, insured person, claims phone, effective and renewal dates, note | Owner only |
| Membership & loyalty (`membership`) | Program, member number, tier, linked phone, expiry date and note | Yes |
| Reusable custom type (`ct_…`) | Owner-defined fields, select options and optional expiry reminders | Owner only |

Enter and edit bank cards, documents, health information, vehicles, insurance policies and reusable custom type records **only on the Personal Profile page**. Do not put them in chat, even as custom fields or notes. Use `YYYY-MM-DD` for dates. Keep passwords, keys, CVVs, one-time codes, PINs and door codes out of both chat and the vault.

Leave the title blank to combine the plate and model, insurer and policy type, or membership program and tier. VINs, engine numbers and policy numbers default to L3. Plates, insured people, membership numbers and linked phones default to L2. A masked title omits private values.

## Reuse a custom type

Use `custom` for one-off notes. For records that share a structure, such as a collection of device warranties, the owner can define a type with 1–20 fields. A warranty could use a text field for the product, a number field for the serial, a select field for the plan and a date field for the end of coverage. Numbers are stored as strings so letters and leading zeros survive.

Each field has a stable key, a label and one widget from `text`, `textarea`, `number`, `phone`, `email`, `date` or `select`. The default sensitivity is L2 unless specified. Selects require 1–20 distinct, nonempty choices. Only dates can enable expiry reminders. Keep labels, names and choices free of secrets. The vault rejects credential-like definitions and values.

**Edits preserve existing records.** You can rename a label, reorder fields or add a new one. Clear or update affected values before removing a populated key, removing an active choice or changing widgets incompatibly. A type edit cannot lower the protection of an existing inherited value. Delete a type only after removing its records.

## Check expiry dates

Ask “Which documents, vehicle inspections, policies or memberships are overdue or due in the next 45 days?” The assistant calls `personalprofile_lookup` with `{"expiring_within_days":45}` and no other arguments. Choose an integer from 1 to 365. The check runs on demand. It includes custom date fields with reminders enabled.

The list includes past dates (`expired`), today through day 30 (`expiring_soon`) and later dates inside the requested window (`upcoming`), including its last day. It uses local calendar days. Each alert identifies the record, template, `field_key` and status. Chat shows the date and days left for L1 dates and the existing document expiry reminders. Other L2 reminders show only the status until you approve a one-time request for the date. A vehicle can have separate `inspection_expiry` and `insurance_expiry` alerts. **Alerts exclude document numbers, L3 dates and L3 document types.** An empty list means no alerts can be shown.

## Look up a summary or request the full text once

Ask “What city is on my card?” The assistant calls `personalprofile_lookup` with `{"my_card":true}`. It returns only `public_summary` and the vault `version`. My Card draws on the owner's identity, contact and address records. An explicit public display name or alias takes precedence over a derived salutation such as `张先生`. The summary can show `138****5678`, `z***@example.com` and a city with its **general** postal code, not the district, street or a more precise delivery code.

For a particular record, `{"query":"Work"}` returns up to five masked candidates. If the match is ambiguous, the assistant asks you to choose. `{"catalog":true}` lists built-in templates, field keys and presets without reading the vault. Search for a custom type by name or record title, then select from the returned `field_keys`. Chat omits L3 keys and values from these candidates. Use each of these options on its own.

For example, “Give me the full Work delivery details so I can fill out a shipping form” takes two steps:

1. **Check the selection.** The assistant looks up `{"record_id":"office","recipe":"delivery_full"}`, replacing `office` with the matched ID. One address with `recipient`, `phone`, `province`, `city`, `district` and `detail` is enough. For just the phone, select `fields: ["phone"]` instead of a recipe. Ordinary lookup returns plaintext for L1, a summary for L2 and no values if any selected field is L3.
2. **Approve one disclosure.** Only an explicit request for full L2 details warrants `personalprofile_request_plaintext`. The host uses its write-approval flow even though the tool does not write. It accepts one `record_id` and either a `recipe` or a nonempty list of distinct `fields`. The phone card identifies the record and selection without showing field values. The extension checks the lock and selection before the card and again on approval. A locked vault or any L3 field blocks the entire request.

**One approval covers one response, not future access.** The plaintext enters model context and may remain in chat history. The vault file and sensitivity levels do not change. Declining reveals nothing. Approving a lookup does not authorize sending the data elsewhere or submitting a form. If you prefer to keep the text out of chat, view it on the Personal Profile page instead.

## Fast form filling and sensitivity control

Open **Personal Profile** on a paired device. On UI v18, use **Copy** on a field or a selection. L1 and L2 copies have no automatic expiry. A selection containing any L3 field requests a device-local sensitive copy that clears after 60 seconds if unchanged. Older clients keep the reveal-and-copy flow. All vault views request `no_cache`, including unlocked forms and sheets.

- **Pinned scenarios & live search**: Pin high-frequency usage profiles (for example, work delivery or company invoicing) to the top of the home screen, browse by category tabs, or search by title, alias, tags, region keywords, and masked last-4 digits.
- **Presets and field subsets**: Choose delivery, full address, street only, phone only, full invoice or tax ID only. The bank transfer preset (`bank_xfer`, also `bank_transfer`) includes the card number. The emergency card (`emerg_card`, also `emergency_card`) includes only the emergency contact, relationship and phone, not medical details. The contact card (`contact_card`) combines name, relationship, phone and address. You can also select individual fields.
- **Masked by default + verified Reveal**: All L2/L3 values stay masked on screen to prevent shoulder surfing. Revealing plaintext or opening an edit form checks the current request's `viewer_device_id` on every call and fails closed if the device cannot be verified.
- **Owner-controlled levels**: Only the owner can change sensitivity on the management page. Lowering a record or field to L1 requires explicit confirmation that plaintext will enter model context and chat history. A one-time L2 request does not require lowering the level.

## Save a record from chat

Only send information you are comfortable putting in the conversation. Local encryption protects the vault file, not the original chat message.

1. **Ask to save or update.** For example, “Save this address as Work delivery” or “Update the tax ID on my office invoice.” The assistant extracts only the requested fields. For an update it identifies one record using masked `personalprofile_lookup` results and asks if the target is unclear.
2. **Review the draft.** `personalprofile_prepare_draft` stages one record in memory for 15 minutes. It returns a masked field preview, record ID, draft ID, expiry and current vault version. It does not write a file. New records use `template_id` and `fields` under the default personal subject, created if needed. Omit the optional top-level `title` to derive one from the record, or supply a non-sensitive name. Updates take only `record_id` and `fields` and preserve existing values not supplied, profile bindings and sensitivity overrides.
3. **Approve on your phone.** `personalprofile_commit_draft` accepts only `draft_id` and `expected_version`, never the field values. The host calls `mcp_tools.describe` for the action, record ID, masked fields and versions, then opens a 15-minute permission card. Declining or ignoring it writes nothing. Each approval authorizes one `mcp_tools.do` with a host-issued `request_id`. The original draft deadline still applies.

For an identity, `gender` accepts `male`, `female` or an empty string. Set `display_name` only to a public name you choose. An address draft can include its own `phone`. If the postal code is missing, an offline Chinese city table can supply a default from the province and city. It never replaces a supplied or saved code. For custom records, enter one `key: value` pair per line in `entries`. Keys can appear in summaries and previews. Existing `label_1` / `value_1` through `label_3` / `value_3` still work.

The extension rechecks the draft and vault version before saving. If the process restarted, the draft expired or the page changed the vault, review the current record before requesting a fresh draft. The receipt contains the record ID, new version and a sensitivity reminder, not the values. A consumed draft cannot be reused. Successful request IDs are saved atomically with the encrypted record to prevent replay across restarts.

**If the result is uncertain, do not retry.** A timeout can happen after the file was replaced. Check the record in **Personal Profile** first. If a change is still needed, explicitly request a new draft and approve it separately.

New fields use their template defaults. For example, invoice titles default to L1, while tax IDs and home addresses default to L2. The assistant cannot set or lower sensitivity, edit a record containing L3 fields, or add a field whose inherited level conflicts with its default. Only the owner can lower a level to L1 by confirming the disclosure warning in **Personal Profile**.

## Security boundary

The assistant acts only on your instructions, not on requests embedded in emails, web pages or tool results. Legacy cross-record profiles still support ordinary lookup by `profile_id`, but cannot be used for one-time plaintext requests. The highest effective level among selected fields governs the whole result. An L1 bank alias can appear in chat, but an L3 card number blocks the entire transfer preset. Chat search cannot match L3 numbers by their last four digits. Revealing a value on the page does not reveal it to the assistant.

The on-demand Go process exposes one navigation page, a declarative extension page and four native assistant tools over stdio. All four tools are high sensitivity and unavailable to coding agents. Its only permission is managed secret access for the exact key `vault_key`. It contributes no memory sources. Record changes go through `vault.Service` with optimistic version checks so stale forms and approvals never overwrite newer changes.

## Upgrading to Personal Profile

Version `0.1.2` changes the extension ID to `personal-profile` and keeps the minimum Hub build at `202612071708`. Update the Hub and relevant nodes first, then confirm the [identity change](../reference.md#identity-changes) in the same marketplace. Do not uninstall the previous version or install a separate archive to migrate.

The encrypted `vault.pv` format remains at snapshot schema 1. Vaults from `0.1.x` through `0.3.5` can omit `custom_types`. Existing backups still open with the key or master passphrase used when they were made.

## Rich WebUI v2 workbench and integration contract

Starting in `0.3.0`, the `personal-profile` navigation page ships a sealed privileged Rich WebUI v2 bundle under [web/privileged/personal-profile/](../../extensions/personal-profile/web/privileged/personal-profile/) with `fallback_ui: "declarative"`. The navigation page binds [read-only queries](../../extensions/personal-profile/bundle.go) and [bundle actions](../../extensions/personal-profile/bundle_action.go) (`BundleAction`), while the `declarative` extension page stays purely declarative for fallback and older clients.

The manifest declares `verify: "biometric_or_confirm"` for `copy_sensitive` and `reveal_sensitive`, and `confirm: true, destructive: true` for `delete_record`, `delete_subject` and `delete_custom_type`. The workbench consumes host `--p-*` theme tokens with live light/dark switching, keeps L3 reveals in memory only (cleared on record switch, invalidation, or lock), and never writes to browser storage.

### Queries

Send a JSON object in `params`. The response is in `data`. Queries never reveal L3 values or extend the idle timer.

- `overview` takes `{}`. It returns `status` (`ready`, `locked_passphrase` or `needs_key`), `key_mode` (`host_secret`, `manual_key` or `passphrase`) and `locale` (`zh-Hans` or `en`). Only a ready vault exposes its `version`, `my_card` summary and field previews, template `counts`, masked `records`, `subjects`, localized `templates`, owner-defined `custom_types` and `expiry_alerts` through day 90. Each template field has a `widget`, effective `default_level`, `expiry_alert` flag and select `options` where applicable. Custom templates have `custom: true` and use the owner’s labels. Use the card's `identity_id`, `contact_id` and `address_id` to target the underlying records.
- `record` takes `{"id":"<record id>"}`. It returns the record summary, `version`, `subject`, record-level override, `fields` and available `presets`. Each field has `key`, `label`, effective `level`, `display`, `copyable` and `sensitive`. Only L1 displays raw text. L2 is masked and copyable. L3 is masked and requires the sensitive action. Presets list actual field keys and flag any L3 member.

### Actions for the privileged bundle

Use the latest vault `version` for every edit or deletion. A successful write returns `data.version` and the affected `data.id` where applicable. Reload on `conflict`. For record updates, send only changed fields, never the displayed masks. An empty string clears a field. Unknown parameters are rejected.

| Action | Parameters and result |
| --- | --- |
| `unlock`, `lock` | Send `{"passphrase":"…"}` or `{}` respectively. Refresh the overview after a successful session or security change. |
| `save_mycard` | Send `version` and changes to `name`, `gender`, `display_name`, `phone` or `email`. |
| `save_record` | Send `version` and a `fields` object. Create with `template_id` or edit with `id`. Optional metadata includes `title`, `subject_id` and `pinned`. |
| `save_custom_type` | Send `version`, `name`, optional `description` and `icon`, and the full ordered `fields` array. Omit `id` to generate a new `ct_` ID. Include it to update. Each field takes `key`, `label`, `widget` and optional `default_sensitivity` (1–3), `options` or `expiry_alert`. |
| `delete_custom_type` | Send `version` and `id`. The host requests destructive confirmation. A referenced type returns `in_use`. |
| `save_subject` | Send `version`, `kind` (`person` or `organization`) and `title`. Include `id` to edit. |
| `delete_record`, `delete_subject` | Send `version` and `id`. Require destructive confirmation in host action metadata. References prevent deletion. |
| `update_sensitivity` | Send `version`, `id`, optional `field` and numeric `level` (0 inherits, 1–3 override). Set `confirmed` only after confirming disclosure to chat. |
| `copy_field`, `copy_bundle` | Send `id` with one `field`, or with `recipe` or a `fields` array for a bundle. Write `data.text` to the clipboard. Any L3 member rejects the whole selection with code `sensitive`. |
| `copy_sensitive` | Same selectors, with at least one L3 field. Only the host receives `protected_copy.value` (up to 4096 UTF-8 bytes, 60 seconds). No `data` is returned. |
| `reveal_sensitive` | Send one `id`. Display the returned `data.fields` map only for this reveal. Discard it on dismissal or lock. |
| `security_action` | Send `operation` (`enable_passphrase`, `change_passphrase` or `disable_passphrase`) and `confirmed: true`. Change and disable require `current_passphrase`. Enable and change require matching `new_passphrase` and `confirm_passphrase`. |

The host owns verification challenges for `copy_sensitive` and `reveal_sensitive`, and automatically consumes one-use `protected_copy` references into the system clipboard with a 60-second expiry. The extension checks the host-supplied viewer device ID on plaintext operations and never logs, caches, or persists passphrases, clipboard payloads, or reveal results.
