# Security Policy

## Supported Versions

Security fixes are applied to `main` and released on the latest `v0.1.x` minor/patch line.

| Version | Supported |
|---|---|
| `v0.1.x` (latest) | Yes |
| Earlier snapshots | No |

## Security Model

Inbox is a local-first watcher that invokes AI CLIs you already installed and signed in to:

- **No cloud relay or telemetry**: Task files, receipts, and state stay on your local disk (`~/inbox` by default).
- **Local-only IPC**: Client Interface v1 listens only on a per-workspace Unix domain socket (macOS/Linux) or `127.0.0.1` loopback with an ephemeral bearer token in `.inbox/state/api.json`.
- **Inherited credentials**: Harnesses run with your local CLI credentials and sandbox settings (`native_config_mode` defaults to `"inherit"`). Never commit `.inbox/` state or task receipts containing secrets.

## Reporting a Vulnerability

**Please do not report security vulnerabilities in public GitHub Issues or Discussions.**

Instead, report them privately via [GitHub Private Vulnerability Reporting](https://github.com/inbox-dev/inbox/security/advisories/new) on `inbox-dev/inbox`.

Please include:

- A clear description of the vulnerability and potential impact
- Minimal reproduction steps or proof-of-concept
- Affected version (`inbox version`) and operating system

We aim to acknowledge reports within 72 hours and coordinate a fix before public disclosure.
