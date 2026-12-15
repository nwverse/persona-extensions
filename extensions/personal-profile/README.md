# Personal Profile

Personal Profile (个人档案) stores ten types of personal records in a single local file (`vault.pv`) encrypted with AES-256-GCM. Starting in `0.3.0`, the main navigation page ships a privileged Rich WebUI v2 workbench (`web/privileged/personal-profile/`) with a physical My Card hero, one-tap L1/L2 copy, host-verified L3 protected copy with 60-second clipboard expiry, and automatic fallback to the `declarative` UI v18 page. Ask for a My Card summary, look up a delivery address or check document expiry dates.

`personalprofile_lookup` returns L1 text or an L2 summary, such as a salutation, a city and its general postal code, or masked contact details. A single address can include the recipient and phone for `delivery_full`. If you explicitly ask for the full L2 details, `personalprofile_request_plaintext` requires a fresh phone approval. The response enters chat without changing the saved sensitivity. **L3 stays out of chat.**

For edits, `personalprofile_prepare_draft` stages one record in memory. You can omit the title, let the extension fill a missing city postal code offline, or supply multiple custom entries. Review the masked preview and approve `personalprofile_commit_draft` on your phone to save it.

Persona automatically provisions a key for a new passwordless vault on supported hosts. For manual setup or older hosts, configure `vault_key` in the extension settings as 32 random bytes encoded in 64 hexadecimal digits. Keep an independent backup outside Persona and off the device. Never put the key in chat.

- [Setup, security boundaries and usage](../../docs/extensions/personal-profile.md)
- [Installation](../../docs/installation.md)
- [Development and tests](../../docs/development.md)
- [Manifest](persona-extension.json)
