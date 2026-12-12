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

## Security boundary

The on-demand Go process exposes one navigation page over stdio. It requests no network, storage, or Hub permissions and contributes no memory sources. All mutations go through `vault.Service` with optimistic version checks so stale forms never overwrite newer changes.

## Release compatibility

The current development manifest (`0.1.0`) keeps the compatible top-level shape without `upgrade` for pre-#14833 Hubs. Before publishing the first persistent release to the signed catalog, the release manifest will raise the minimum Hub build in `engines.persona` and declare `upgrade.backup: "required"`.
