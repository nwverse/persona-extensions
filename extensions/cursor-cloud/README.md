# Cursor Cloud Agents

Launch and follow [Cursor](https://cursor.com) cloud agents from Persona: the assistant, the
**Cursor 云端代理** page and an Overview card. A cloud agent clones a GitHub repository on
Cursor's machines, works on a task (code changes, fixes, translation and i18n work) and can
push a branch and open a pull request when it is done.

This Go extension uses the public [Cloud Agents API v0](https://cursor.com/docs/cloud-agent/api/endpoints)
at `https://api.cursor.com` and the Persona SDK. See the [guide](../../docs/extensions/cursor-cloud.md)
for tools, settings, safety boundaries and verification.

## Set up

1. Create an API key in the Cursor dashboard (**API Keys**), or use a service account key.
2. Paste it into **Settings › Extensions › Cursor Cloud Agents** as **Cursor API Key**.
   Keep it out of chat and tool arguments.

The key reaches the program through the hub's encrypted extension-secret flow and is sent
only as HTTP Basic authentication (`Authorization: Basic base64(<key>:)`) to
`https://api.cursor.com`. Redirects are refused, and the key is scrubbed from errors,
status and page text.

## Verify

```sh
go -C extensions/cursor-cloud test -race ./...
scripts/package.sh cursor-cloud
```

Tests run against an `httptest` fake of the API with synthetic fixtures only.
