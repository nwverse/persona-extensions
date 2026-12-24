# CLAUDE.md

> [!IMPORTANT]
> **This repository is deprecated for extension development and kept for historical reference only.**
>
> - **Do not edit code, make commits, or open new pull requests in `nwverse/persona-extensions`.**
> - All extension development, bug fixes, and pull requests have moved to **[`nwverse/persona`](https://github.com/nwverse/persona)** under **[`extensions/`](https://github.com/nwverse/persona/tree/main/extensions)**.
> - Follow the current instructions in the main repository ([`CLAUDE.md`](https://github.com/nwverse/persona/blob/main/CLAUDE.md), [`AGENTS.md`](https://github.com/nwverse/persona/blob/main/AGENTS.md), and [`extensions/README.md`](https://github.com/nwverse/persona/blob/main/extensions/README.md)) for all work.

This file is preserved alongside [`AGENTS.md`](AGENTS.md) so AI agents and contributors landing in this legacy repository immediately redirect to [`nwverse/persona`](https://github.com/nwverse/persona).

## Public repository privacy and security constraints

This is a public repository. Even for historical reference or exceptional maintenance authorized by a maintainer, never expose or commit any file, fixture, screenshot, commit message, or pull request text that leaks:

- **Company-internal data:** internal systems and services, internal addresses (intranet domains, IPs, URLs, host names), internal APIs and their endpoints or schemas, internal tools and the data they return, private or internal repository and project names, and employee or organization information (names, departments, org charts, office locations).
- **Personal data:** real names, email addresses, phone numbers, accounts and user IDs, tokens, passwords, API keys, private keys and key identifiers, and any real message, document, or link.

Extensions in the public monorepo use public services and protocols only, and do not depend on company accounts, private networks, or internal tools. Private or internal extensions belong in a separate private extension repository, not in any public repository. Use synthetic fixtures and placeholders (`<hub address>`, `me@example.com`), keep environment-specific values in configuration, and handle secrets through the hub's encrypted secret flow.

Never hand-edit or hand-sign `persona-extensions.json` here; market catalog signatures are produced only by automated signing workflows.

## Language

Use English for public documentation, code comments, commit messages, and pull request text.
