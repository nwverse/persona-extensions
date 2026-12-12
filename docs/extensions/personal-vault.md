# Personal Vault

[Documentation](../README.md) · [Source](../../extensions/personal-vault/)

**Personal Vault** (个人资料库) adds a local, encrypted personal information page to the main navigation (`nav_page`). All records, usage profiles, aliases, tags, and sensitivity policies are stored in a single AES-256-GCM authenticated file (`vault.pv`, mode `0600`) under the extension data directory.

## Set up the local encryption key

1. Generate 32 random bytes with a trusted local generator, for example `openssl rand -hex 32`. Do not use a password or paste the result into chat.
2. **Keep an independent backup** in a secure location outside Persona and off this device. Automatic upgrade snapshots do not include Manager secrets. Losing every copy of the key makes `vault.pv` unrecoverable.
3. In **Settings › Extensions › Personal Vault**, enter the 64 hexadecimal digits in **Local encryption key** (`vault_key`) and save. Persona Manager stores the secret encrypted and supplies it to the local process at initialization.

If `vault.pv` already exists when `vault_key` is missing, malformed, wrong, or the ciphertext fails verification, the page stays locked (fail-closed) and never creates a replacement or overwrites the existing file.

## Fast form filling and sensitivity control

Open **Personal Vault** on a paired device with Hub build `202612070714` or later:

- **Pinned scenarios & live search**: Pin high-frequency usage profiles (for example, work delivery or company invoicing) to the top of the home screen, browse by category tabs, or search by title, alias, tags, region keywords, and masked last-4 digits.
- **Presets & custom field subsets**: Switch between built-in presets (full delivery, full address, street only, phone only, full invoice, tax ID only) or pick any custom subset of fields to generate a clean plain-text code block ready to copy.
- **Masked by default + verified Reveal**: All L2/L3 values stay masked on screen to prevent shoulder surfing. Revealing plaintext or opening an edit form checks the current request's `viewer_device_id` on every call and fails closed if the device cannot be verified.
- **Owner-controlled L1 / L2 / L3 levels**: Every record and field starts with conservative defaults (**L1** chat plaintext, **L2** masked summary in chat, **L3** local only / never enters model context). Only the owner can change levels in the management page, and lowering any L2/L3 record or field to **L1** requires explicit confirmation warning that plaintext will enter model context and chat history.

## Save a record from chat

Only send information you are comfortable putting in the conversation. Local encryption protects the vault file, not the original chat message. Never send bank account numbers, identity documents, keys, CVVs, one-time codes, PINs, door codes or passwords. Keep credentials in a password manager.

1. **Ask to save or update.** For example, “Save this address as Work delivery” or “Update the tax ID on my office invoice.” The assistant extracts only the requested fields. For an update it identifies one record using masked `personalvault_lookup` results and asks if the target is unclear.
2. **Review the draft.** `personalvault_prepare_draft` stages one record in memory for 15 minutes. It returns a masked field preview, record ID, draft ID, expiry and current vault version. It does not write a file. A new record uses the default personal subject, created with the record if needed. An update preserves omitted fields, metadata, profile bindings and sensitivity overrides. Addresses and phone numbers use separate templates: approve the first before preparing the next.
3. **Approve on your phone.** `personalvault_commit_draft` accepts only `draft_id` and `expected_version`, never the field values. The host calls `mcp_tools.describe` for the action, record ID, masked fields and versions, then opens a 15-minute permission card. Declining or ignoring it writes nothing. Each approval authorizes one `mcp_tools.do` with a host-issued `request_id`. The original draft deadline still applies.

The extension rechecks the draft and vault version before saving. If the process restarted, the draft expired or the page changed the vault, review the current record before requesting a fresh draft. The receipt contains the record ID, new version and a sensitivity reminder, not the values. A consumed draft cannot be reused. Successful request IDs are saved atomically with the encrypted record to prevent replay across restarts.

**If the result is uncertain, do not retry.** A timeout can happen after the file was replaced. Check the record in **Personal Vault** first. If a change is still needed, explicitly request a new draft and approve it separately.

New fields use their template defaults. For example, invoice titles default to L1, while tax IDs and home addresses default to L2. The assistant cannot set or lower sensitivity, edit a record containing L3 fields, or add a field whose inherited level conflicts with its default. Only the owner can lower a level to L1 by confirming the disclosure warning in **Personal Vault**.

## Security boundary

The on-demand Go process exposes one navigation page and three native assistant tools over stdio. All three tools are high sensitivity and unavailable to coding agents. The extension requests no network, storage, or Hub permissions and contributes no memory sources. All mutations go through `vault.Service` with optimistic version checks so stale forms and approvals never overwrite newer changes.

## Release compatibility

The current development manifest (`0.1.0`) keeps the compatible top-level shape without `upgrade` for pre-#14833 Hubs. Before publishing the first persistent release to the signed catalog, the release manifest will raise the minimum Hub build in `engines.persona` and declare `upgrade.backup: "required"`.
