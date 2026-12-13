# Personal Profile

[Documentation](../README.md) · [Source](../../extensions/personal-profile/)

**Personal Profile** (个人档案) adds a local, encrypted personal information page to the main navigation (`nav_page`). All records, usage profiles, aliases, tags, and sensitivity policies are stored in a single AES-256-GCM authenticated file (`vault.pv`, mode `0600`) under the extension data directory.

## Set up passwordless access

1. Generate 32 random bytes with a trusted local generator, for example `openssl rand -hex 32`. Do not use a password or paste the result into chat.
2. **Keep an independent backup of the key** in a secure location outside Persona and off this device. Automatic upgrade snapshots do not include Manager secrets. A passwordless vault cannot be recovered without its key.
3. In **Settings › Extensions › Personal Profile**, enter the 64 hexadecimal digits in **Local encryption key** (`vault_key`) and save. Persona Manager stores the secret encrypted and supplies it to the local process at initialization.

In passwordless mode, a missing, malformed or wrong key leaves an existing vault locked. If authentication fails, the extension never creates a replacement or overwrites the existing file.

## Add a master passphrase and keep a recoverable backup

After saving your first record, you can enable a master passphrase in **Personal Profile**. Use a unique passphrase of at least eight characters. Argon2id derives a wrapping key from the passphrase and a random salt. Enabling or changing the passphrase, or returning to passwordless mode, generates a fresh data encryption key (DEK), re-encrypts the entire vault and advances its version. **The old `vault_key` cannot unlock a passphrase-protected vault.**

The vault locks again after 15 minutes of inactivity or a process restart. You can also lock it immediately. Unlock it on the **Personal Profile** page, never in chat. While locked, the assistant cannot look up records or expiry alerts, stage drafts, request approval or commit changes. Locking discards pending drafts. Review the record before requesting a fresh draft and approval.

Keep an encrypted backup of `vault.pv` and store its credential separately. Verify the backup with the key or passphrase in use **when that copy was made**. Changing the live passphrase does not update older backups. Restore a verified copy to a fresh data directory before replacing any working data. The local recovery routines can also re-encrypt a verified backup under a new passphrase or a new passwordless key. There is no reset that recovers a file without its original credential.

## Choose a record template

| Template | What it stores | Assistant drafts |
| --- | --- | --- |
| Identity (`identity`) | Name and alias, not identity documents | Yes |
| Contact (`contact`) | Phone, purpose and email | Yes |
| Address (`address`) | Recipient, region, street and postal code | Yes |
| Invoice (`invoice`) | Company name, tax ID, company contact and bank details | No bank account numbers |
| Utility account (`utility_account`) | Service, provider, customer number and note | Yes |
| Key contact (`key_contact`) | Relationship, phones, address, birthday and note | Yes |
| Custom (`custom`) | Category and up to three label/value pairs | Yes; category and labels default to L1 |
| Bank card (`bank_card`) | Account alias, bank, branch, card type, holder and number | Owner only |
| Document (`document`) | Type, holder, number, issuer, issue and expiry dates | Owner only |
| Emergency health (`emergency_health`) | Blood type, allergies, medical notes and emergency contact | Owner only |

Enter and edit bank cards, documents and health information **only on the Personal Profile page**. Do not put them in chat, even as custom fields or notes. Use `YYYY-MM-DD` for dates. Keep passwords, keys, CVVs, one-time codes, PINs and door codes out of both chat and the vault.

## Check document expiry dates

Ask “Which documents have expired or will expire in the next 45 days?” The assistant calls `personalprofile_lookup` with `{"expiring_within_days":45}` and no other arguments. Choose an integer from 1 to 365. This is an on-demand check, not a scheduled notification.

The list includes past dates (`expired`), today through day 30 (`expiring_soon`) and later dates inside the requested window (`upcoming`), including its last day. It uses local calendar days. Each alert identifies the record and template, expiry date, days left and status, plus the document type when safe. **Alerts never include document numbers.** An L3 expiry date suppresses the alert; an L3 document type is omitted. An empty list means no alerts can be shown.

## Fast form filling and sensitivity control

Open **Personal Profile** on a paired device with Hub build `202612071708` or later:

- **Pinned scenarios & live search**: Pin high-frequency usage profiles (for example, work delivery or company invoicing) to the top of the home screen, browse by category tabs, or search by title, alias, tags, region keywords, and masked last-4 digits.
- **Presets and field subsets**: Choose delivery, full address, street only, phone only, full invoice or tax ID only. The bank transfer preset (`bank_xfer`, also `bank_transfer`) includes the card number. The emergency card (`emerg_card`, also `emergency_card`) includes only the emergency contact, relationship and phone, not medical details. The contact card (`contact_card`) combines name, relationship, phone and address. You can also select individual fields.
- **Masked by default + verified Reveal**: All L2/L3 values stay masked on screen to prevent shoulder surfing. Revealing plaintext or opening an edit form checks the current request's `viewer_device_id` on every call and fails closed if the device cannot be verified.
- **Owner-controlled L1 / L2 / L3 levels**: Every record and field starts with conservative defaults (**L1** chat plaintext, **L2** masked summary in chat, **L3** local only / never enters model context). Only the owner can change levels in the management page, and lowering any L2/L3 record or field to **L1** requires explicit confirmation warning that plaintext will enter model context and chat history.

## Save a record from chat

Only send information you are comfortable putting in the conversation. Local encryption protects the vault file, not the original chat message.

1. **Ask to save or update.** For example, “Save this address as Work delivery” or “Update the tax ID on my office invoice.” The assistant extracts only the requested fields. For an update it identifies one record using masked `personalprofile_lookup` results and asks if the target is unclear.
2. **Review the draft.** `personalprofile_prepare_draft` stages one record in memory for 15 minutes. It returns a masked field preview, record ID, draft ID, expiry and current vault version. It does not write a file. A new record uses the default personal subject, created with the record if needed. An update preserves omitted fields, metadata, profile bindings and sensitivity overrides. Addresses and phone numbers use separate templates: approve the first before preparing the next.
3. **Approve on your phone.** `personalprofile_commit_draft` accepts only `draft_id` and `expected_version`, never the field values. The host calls `mcp_tools.describe` for the action, record ID, masked fields and versions, then opens a 15-minute permission card. Declining or ignoring it writes nothing. Each approval authorizes one `mcp_tools.do` with a host-issued `request_id`. The original draft deadline still applies.

The extension rechecks the draft and vault version before saving. If the process restarted, the draft expired or the page changed the vault, review the current record before requesting a fresh draft. The receipt contains the record ID, new version and a sensitivity reminder, not the values. A consumed draft cannot be reused. Successful request IDs are saved atomically with the encrypted record to prevent replay across restarts.

**If the result is uncertain, do not retry.** A timeout can happen after the file was replaced. Check the record in **Personal Profile** first. If a change is still needed, explicitly request a new draft and approve it separately.

New fields use their template defaults. For example, invoice titles default to L1, while tax IDs and home addresses default to L2. The assistant cannot set or lower sensitivity, edit a record containing L3 fields, or add a field whose inherited level conflicts with its default. Only the owner can lower a level to L1 by confirming the disclosure warning in **Personal Profile**.

## Security boundary

`personalprofile_lookup` accepts `{"catalog":true}` for the static template and preset list, or a `query` for up to five masked candidates. To read values, pair one `record_id` or `profile_id` with either `fields` or `recipe`. The highest effective level among the selected fields governs the whole result. An L1 bank alias can appear in chat, an L2 contact card yields only a masked summary, and an L3 card number blocks the entire transfer preset. Chat search cannot match L3 numbers by their last four digits. Revealing a value on the page does not reveal it to the assistant.

The on-demand Go process exposes one navigation page and three native assistant tools over stdio. All three tools are high sensitivity and unavailable to coding agents. The extension requests no network, storage or Hub permissions and contributes no memory sources. Record changes go through `vault.Service` with optimistic version checks so stale forms and approvals never overwrite newer changes.

## Upgrading to Personal Profile

Version `0.1.2` changes the extension ID to `personal-profile` and keeps the minimum Hub build at `202612071708`. Update the Hub and relevant nodes first, then confirm the [identity change](../reference.md#identity-changes) in the same marketplace. Do not uninstall the previous version or install a separate archive to migrate.

The encrypted `vault.pv` format is unchanged. Existing backups still open with the key or master passphrase used when they were made.
