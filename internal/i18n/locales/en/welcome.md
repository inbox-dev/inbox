Welcome to **Inbox** — *Maildir for AI Agents*.

### What You Can Do

- **Async multi-tasking**: Write a request in `new.md` and save (or run `inbox submit`). Inbox runs your local AI CLI in the background while you keep working — override `project`, `engine`, `model`, or `effort` in the YAML frontmatter anytime.
- **Native editor workflow**: `action/`, `doing/`, `done/`, and `later/` are standard folders (hard-linked to `.inbox/`), so VS Code, Obsidian, and Neovim work out of the box. Paste images or long text with the optional editor plugin to auto-attach files.
- **Auto-organized projects**: Closed tasks archive automatically under `projects/<project>/archive/` with `INDEX.md` timelines, alongside deliverables (`artifacts/`) and project notes (`knowledge/`).
- **Schedules & CLI**: Add recurring Markdown prompts under `settings/schedules/`, or use `inbox list`, `inbox search`, `inbox doctor`, and `inbox service install`.

### Reply Commands

Write under `## Reply` in any task receipt and save:

| Reply | Action |
|---|---|
| *(any text)* | Follow up in the same session (interrupts if a round is running) |
| `next: <text>` | Queue a follow-up to run automatically after the current round finishes |
| `stop` | Stop the currently running round |
| `later` / `now` | Defer to `later/` or bring back to active view |
| `close` | Close and archive to `projects/<project>/archive/` |
| `restore` | Reopen an archived task |

### Try It Now

1. Run `inbox run`, write a message under `## Reply` below, and save (or run `inbox reply welcome "hello"`) to continue this thread in place.
2. When you want tasks to run inside a local repo (with its `AGENTS.md` loaded on Turn 1), run `inbox projects import` (migrates from Codex / VS Code / Cursor) or `inbox projects add <repo-path>`.
3. Or write `close` and save (or run `inbox close welcome`) — watch it leave the work view and archive under `projects/{{.DefaultProject}}/` and `INDEX.md`.
