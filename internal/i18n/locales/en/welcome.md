Welcome to **Inbox** — *Maildir for AI Agents*.

This workspace separates daily execution from long-term project history:
- **Work View** (`new.md`, `action/`, `doing/`, `done/`, and `later/` when needed; on Windows use `inbox list` / `inbox show`): write freely in `new.md` or run `inbox submit` without picking a project first.
- **Projects View** (`projects/`): closed tasks, deliverables (`artifacts/`), and knowledge (`knowledge/`) are organized automatically by project with `INDEX.md` timelines.
- **Hidden Store** (`.inbox/`): canonical task records and daemon state stay out of your way.

**Try it now**:
1. Start `inbox run`, then type a message under `## Your reply` below and save (or run `inbox reply welcome "hello"`) to continue this conversation in place.
2. Or type `close` and save (or run `inbox close welcome`) — watch this task leave the work view and archive automatically under `projects/{{.DefaultProject}}/` and `INDEX.md`.