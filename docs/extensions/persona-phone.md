# Persona Phone Control

[Documentation](../README.md) · [Source](../../extensions/persona-phone/)

`persona-phone` lets the assistant operate a paired Android phone. The extension runs on the hub and never talks to the phone directly: it finds phones and sends them one step at a time over the hub's generic device relay, on the channel `phone_control`. The phone executes each step with its accessibility service and enforces its own safety gates.

## Requirements

- **Hub**: a build with the generic device relay (`device.relay.devices`, `device.relay.call`, `device.relay.cancel`), multimodal `model.complete` image parts and `UIParams.viewer_device_id` (nwverse/persona#25071, #24863); the manifest asks for hub build `>=202612070714`.
- **Android**: a Persona Android app that registers the `phone_control` relay channel, with **Settings › Connectors › This Phone › Remote screen control** turned on and Accessibility granted (notification access and the overlay permission for verification codes and the status overlay). The Android side is being added to `nwverse/persona` as a PR series that starts with nwverse/persona#28888 (device relay client transport). Until an app with that channel is paired, `personaphone_list_devices` reports no online phone and tasks fail with that reason; nothing else on the hub is affected.
- **Model**: a model configured on the hub for `extension.persona-phone` (or listed in `preferred_models`). Image input is optional: without it the runner stays on the accessibility tree and records the text-only fallback in the task's steps.

## Permissions

| Hub permission | Why |
| --- | --- |
| `device.relay:phone_control` | List phones advertising `phone_control`, send them steps and cancel in-flight steps. Named grant: no other relay channel. |
| `models` | Plan each step with the hub's model providers. |
| `assistant.events` | Post task progress and completion back to the conversation that started the task. |

The extension declares no network access.

## Tools

| Tool | What it does |
| --- | --- |
| `personaphone_list_devices` | Online phones on `phone_control`, with readiness, permissions and the phone's safety policy (read only). |
| `personaphone_doctor` | Checks the relay, permissions and model configuration for one phone. |
| `personaphone_device_state` | Screen, lock and permission state of one phone. |
| `personaphone_screenshot` | A read-only screenshot to check the current screen. |
| `personaphone_run_task` | Starts a multi-step task from a natural-language goal; `request_id` makes it idempotent, `max_steps` overrides the default. |
| `personaphone_wait_task`, `personaphone_task_status` | Wait for or read a task's state. |
| `personaphone_answer`, `personaphone_steer_task`, `personaphone_cancel_task` | Answer the task's question, add guidance, or stop it. |
| `personaphone_list_tasks`, `personaphone_export_task` | History and a redacted step export. |

With `require_confirmation` on (the default), starting, answering, steering and cancelling a task go through the hub's approval card.

## Choosing a phone

Without a `device` argument a task goes to, in order: the phone the request came from (when the assistant was reached from an Android client), the configured `default_device` (a device id or a unique name/model match), then the first ready online phone. The control panel (**Settings › Extensions › Persona Phone**) shows the phones, their status and the current default.

## Safety

- Phone-side gates are configured only on the phone and are read only here: verification-code auto-fill from notifications, blocking real payments, and always handing biometric prompts, graphic captchas and system PIN screens to the user. A step that hits a gate pauses the task as `waiting_on_phone`; it resumes only from the phone, never from a remote answer.
- Goals and planned actions that carry a URI scheme or deep link are refused; the planner navigates by normal taps.
- Verification codes are filled on the phone and redacted from task answers, events and exports.

## Configuration

| Key | Default | Meaning |
| --- | --- | --- |
| `default_device` | empty | Preferred phone (device id or a unique name/model keyword). |
| `default_wait_seconds` | 25 | Default wait for `personaphone_wait_task` (1–50). |
| `default_max_steps` | 40 | Steps per task (10–60). |
| `require_confirmation` | true | Approval card for task writes. |
| `preferred_models` | empty | Comma-separated model ids to try first. |
| `handover_timeout_s` | 300 | How long a task waits for the user on the phone (60–900). |

## Tests

```bash
go -C extensions/persona-phone vet ./...
go -C extensions/persona-phone test -race ./...
scripts/ci-pkg.sh persona-phone
```

The tests use an in-memory fake hub and fake phones: relay discovery and routing, step planning with and without image input, safety-gate pauses, handback and cancellation. No real phone, account or network is used.
