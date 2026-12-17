# persona-alipan

A Persona connector extension for
[Aliyun Drive (阿里云盘 / Alipan)](https://www.alipan.com/). Agents can log in
with a QR code, list directories, create directories, upload folders
recursively and create private permanent shares with extraction codes — without
driving the changing web UI through browser clicks.

**Login talks only to Alibaba endpoints.** The QR flow uses the same public
passport protocol as the Aliyun Drive web app
(`passport.aliyundrive.com/newlogin/qrcode/generate.do` and `query.do`); the
confirmed `bizExt` payload returns the official access/refresh tokens directly.
There is **no third-party token relay** (the earlier tickstep relay design was
removed after the owner rejected relay-based login). One App scan and confirm is
enough.

File operations (`ls`, `mkdir`, `upload`, `share`) use the user-installed
[`tickstep/aliyunpan`](https://github.com/tickstep/aliyunpan) CLI when present
(found on `PATH` or via `alipan_path`); its data directory is the extension's
private config dir. The extension never bundles the binary. The upstream CLI is
Apache-2.0 licensed; this extension invokes it as an external program and does not
redistribute it. A native direct-API file backend is planned so the CLI becomes
optional.

## Tools

| Tool | Kind | Description |
| --- | --- | --- |
| `personaalipan_doctor` | read | Binary presence/version, login state, install guidance |
| `personaalipan_login_start` | read/start | Create a QR PNG in the data dir + authorize URL |
| `personaalipan_login_poll` | read | Poll QR status and finish token exchange |
| `personaalipan_whoami` | read | Active account nickname / user id |
| `personaalipan_ls` | read | Parsed remote directory listing |
| `personaalipan_share_list` | read | Existing shares (URL, name, expiry, status, code) |
| `personaalipan_audit` | read | Recent audit records (no tokens/codes) |
| `personaalipan_mkdir` | write | Create a remote directory |
| `personaalipan_upload` | write | Recursive local file/folder upload; counts + bytes |
| `personaalipan_share_create` | write | Private, permanent share with 4-char code |

There is deliberately **no delete, move, rename or overwrite tool** in v1.
Uploads use the CLI's `-skip` mode, so same-name files are skipped rather than
overwritten or moved to the recycle bin.

## Installing the required CLI

The extension does not install aliyunpan itself. On Linux amd64:

```sh
curl -L -o /tmp/aliyunpan.zip \
  https://github.com/tickstep/aliyunpan/releases/download/v0.4.0/aliyunpan-v0.4.0-linux-amd64.zip
unzip -o /tmp/aliyunpan.zip -d /tmp/alipan
install -m 0755 /tmp/alipan/aliyunpan-v0.4.0-linux-amd64/aliyunpan ~/.local/bin/aliyunpan
aliyunpan -v
```

Other platforms are available on the
[upstream releases page](https://github.com/tickstep/aliyunpan/releases). If the
binary is outside `PATH`, set `alipan_path` in the extension configuration.

## Login and token storage

- `login_start` calls the official Alibaba passport QR endpoints directly and
  renders the returned `codeContent` as a local PNG. `login_poll` queries the
  same official endpoint; on `CONFIRMED` it decodes `bizExt` and stores the
  official tokens in `official-token.json` (`0600`) under the data directory.
- Login sends no request to `api.tickstep.com` or any third-party relay.
- Tokens never appear in tool results or audit records. Command output is
  redacted before storage/return.
- Share extraction codes are returned to the caller in the create/list result
  only; they are never written to the JSONL audit log.

## Notes on the upstream CLI

- The v0.4.x release builds hide the `sharew` command (which includes
  `share list`) behind the compile-time flag `IsSupportNoneOpenApiCommands`,
  enabled at runtime by `ALIYUNPAN_NONE_OPENAPI=1`. The extension sets that
  variable for every invocation, so `personaalipan_share_list` works with the
  stock release binary.
- Private/public shares are only supported on the resource drive (资源库); the
  CLI prints a hint when the active drive is the backup drive.
- Aliyun Drive does not allow sharing archive files; share folders instead.
- `share_create` uses the OpenAPI `share set -mode 1 -time 0` path (private,
  permanent), which works with the stock binary.

## Configuration

- `alipan_path`: absolute path to `aliyunpan` (default: `PATH` lookup).
- `require_confirmation`: approval card for write tools (default `true`).
- `command_timeout_seconds`: timeout for quick commands (default 60).
- `upload_timeout_seconds`: timeout for recursive uploads (default 1800).

## Development

```sh
go -C extensions/persona-alipan test -run 'TestParse|TestRedact|TestAudit|TestConfig|TestValidate|TestListDir|TestShare|TestMkdir|TestDoctor|TestTools'
gofmt -l extensions/persona-alipan
git diff --check
python3 -I scripts/manifest.py check
python3 -I scripts/check-layout.py
python3 -I scripts/test-icons.py
scripts/package.sh persona-alipan
```

Full repository tests and `scripts/ci.sh` are left to CI.

## License

The extension code in this directory is MIT-licensed as part of
`nwverse/persona-extensions`. It invokes but does not include
[tickstep/aliyunpan](https://github.com/tickstep/aliyunpan), which is
Apache-2.0; upstream copyright and license terms apply to that external program.
The icon is an original flat geometric drawing generated by
`tools/draw_icon.go`; it is not the mark of Alibaba or Alipan.
