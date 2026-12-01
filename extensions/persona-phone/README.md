# Persona Phone Control (`persona-phone`)

> **Draft / RFC status:** This extension depends on upstream Persona Hub & Android capabilities currently proposed in Draft PRs `nwverse/persona#19091` (generic `device.relay:<channel>` RPCs and multimodal `model.complete` image parts) and `nwverse/persona#19092` (Android phone-control execution shell). It is published here as a Draft / RFC for design review only.

`persona-phone` is a native Go Persona extension that lets the assistant discover paired Android phones over Persona Hub's `device.relay:phone_control` channel and run multi-step UI automation tasks with on-demand visual grounding and phone-side safety gates.

## Key capabilities

- **Multi-device discovery & 4-tier routing:** Automatic routing across paired Android devices (explicit device argument > originating Android client device > configured `default_device` > first online ready device).
- **Hub-hosted step runner (`model.complete`):** Runs low-latency accessibility-tree steps by default and escalates on demand to a 720px screenshot (`wire.ModelContentPartTypeImage`) for stagnant screens, custom date pickers, or sparse WebViews, with automatic text-only fallback if the configured model does not support image input.
- **Non-intrusive human handover & safety gates:** Sensitive actions (payments, biometrics, captchas, `FLAG_SECURE` screens) stay gated on the phone side; the extension never forces the user's foreground away for normal login or text entry and resumes automatically once the user hands control back.
- **Tools:** `personaphone_list_devices`, `personaphone_doctor`, `personaphone_device_state`, `personaphone_screenshot`, `personaphone_run_task`, `personaphone_wait_task`, `personaphone_task_status`, `personaphone_answer`, `personaphone_steer_task`, `personaphone_cancel_task`, `personaphone_list_tasks`, `personaphone_export_task`.

## Local verification

```bash
go -C extensions/persona-phone vet ./...
go -C extensions/persona-phone test -race ./...
scripts/package.sh persona-phone
```
