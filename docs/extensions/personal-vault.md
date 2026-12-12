# Personal Vault

[Documentation](../README.md) · [Source](../../extensions/personal-vault/)

Version 0.1.0 adds **Personal Vault** (个人资料库) to the main navigation. It checks setup only. It cannot store, encrypt or recover personal records yet.

## Set up the local encryption key

1. Generate 32 random bytes with a trusted local generator, for example `openssl rand -hex 32`. Do not use a password or paste the result into chat.
2. **Keep an independent backup** in a secure location outside Persona and off this device. Automatic upgrade snapshots do not include Manager secrets. Once encrypted storage is available, losing every copy of the key will make the vault unrecoverable.
3. In **Settings › Extensions › Personal Vault**, enter the 64 hexadecimal digits in **Local encryption key** (`vault_key`) and save. Persona Manager stores the secret encrypted and supplies it to the local process at initialization. Leave it blank to see the setup guide.

## Check the page and clipboard

Open the page on a paired device with Hub build `202612070714` or later. A missing or malformed `viewer_device_id` blocks the preview even with a correctly formatted key. **Check again** rechecks the current request, not an identity saved by the page.

**Key ready** confirms the format, not the randomness of the key or a successful decryption. Try copying the two-line sample into a scratch note. Check that `VAULT-DEMO` and `Sample A / Box 42` appear on separate lines. Selection and copy controls depend on the client.

## Security boundary

The on-demand Go process exposes one read-only page over stdio. It requests no network, storage or Hub permissions and contributes no memory sources or assistant tools. It never opens `vault.pv` or writes local data.

The planned engine will encrypt the whole vault. Each record and field will have a user-selected sensitivity level with conservative defaults: **L1** allows plaintext in chat, **L2** limits chat to safe summaries, and **L3** keeps values out of model context. Only the owner will be able to change levels in the extension UI. Moving private data to L1 will require explicit confirmation. Assistant tools cannot lower sensitivity.

## Release compatibility

Version 0.1.0 has no persistent data, so it omits `upgrade` to meet the [first-release compatibility rules](../releases.md#compatible-releases) for pre-#14833 Hubs. Once 0.1.0 is in the signed catalog, the first release with persistent storage will raise the minimum Hub build in `engines.persona` and set `upgrade.backup` to `"required"`.

The planned storage layer will use a portable, encrypted `vault.pv` file. If that file exists but the key is missing, the vault will stay locked. The extension will not create a replacement or overwrite the ciphertext.
