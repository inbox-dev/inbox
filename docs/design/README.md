# Design Notes

First-principles notes on how Inbox is shaped, why it chooses plain files and local harnesses over chat-tab UIs, and the trade-offs behind each architectural decision.

## Essays

| # | Essay | Focus |
|---|---|---|
| 01 | [Why Files? — Maildir for AI Agents](why-files.md) | Why plain Markdown, immutable Maildir task directories, and a dual-view workspace (`Work View` + `Projects View`) outlast chat-window sprawl. |

## Planned Topics

New essays drop straight into `docs/design/` as standalone Markdown files as ideas solidify:

- **Dual-View Workspace** — splitting daily execution (`action` → `doing` → `done` → `later`) from long-term project review (`projects/`), and dropping numeric `0-/1-/2-` folder prefixes.
- **Harness & Receipt Contract** — treating local AI CLIs as interchangeable harnesses with atomic `.run/next-receipt.md` handoffs.
- **Async Inbox Over Chat Tabs** — why long-running coding work fits an interruptible asynchronous inbox better than synchronous multi-tab chat.
- **Thin, Zero-Patch Clients** — keeping plain text as the ground truth while exposing Client Interface v1 for optional VS Code, Obsidian, and custom adapters.
