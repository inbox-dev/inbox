# Why Files? — Maildir for AI Agents

Inbox is a local-first, file-driven workspace for delegating work to AI coding agents. If you already know **[Unix Maildir](https://cr.yp.to/proto/maildir.html)**, **Git**, or an **Obsidian Vault**, you already understand Inbox.

## 1. The Mental Model

| Familiar concept | How Inbox uses it |
|---|---|
| **Unix Maildir** | Every AI task is a self-contained directory (`.inbox/tasks/<id>/`). No database lock-in, atomic handoffs, safe crash recovery. |
| **Git's `.git/`** | Internal state, queues, and raw task storage live quietly inside `.inbox/`. Your workspace root stays readable and calm. |
| **Database Views** | Because canonical task files never move, Inbox projects **two orthogonal views** on top of the exact same data: a daily **Work View** and a long-term **Projects View**. |
| **Local-First Markdown** | Requests, receipts, replies, project indexes, and knowledge are plain Markdown files. Use VS Code, Obsidian, Neovim, or `cat` — zero vendor lock-in. |

## 2. Two Views, One Source of Truth

Most task tools fail because they force one hierarchy to serve two conflicting brain modes:

- **Work View (top-level `new.md`, `action/`, `doing/`, `done/`, `later/`)**
  - Answers: *"What needs my attention right now?"*
  - Naturally ordered **`action` → `doing` → `done` → `later`** with zero numeric prefixes (`0-`, `1-`, `2-`). Empty `later/` hides itself automatically.
  - **Zero-friction capture**: write freely in `new.md` and save — you do not have to pick a project or folder up front.
- **Projects / Review View (`projects/`)**
  - Answers: *"What did we ship for this project? Where is that receipt or report from last month?"*
  - Naturally sorts right below the Work View (**P** follows **A → D → L**).
  - Inbox classifies tasks automatically and projects closed tasks, long-term deliverables, and Dreaming knowledge under one roof:
    ```text
    projects/
    ├── INDEX.md                      # Cross-project overview + recent 30 archives
    └── <project>/
        ├── INDEX.md                  # Active tasks, asset links, and archive timeline
        ├── archive/YYYY-MM/<DD>-*.md # Human-readable hardlinks to closed receipts
        ├── artifacts/                # Durable deliverables
        └── knowledge/                # Dreaming consolidated notes
    ```
  - Reclassifying a task costs zero file moves: edit `project:` in frontmatter and Inbox moves the archive hardlink automatically.

## 3. Why Not Just a Chat UI?

1. **Asynchronous by default**: delegate five tasks in parallel, close your laptop, come back to clean Markdown receipts waiting in `action/` and `done/`.
2. **Interruptible & durable**: type a reply under `## Your reply` and save — whether the agent is still running or finished hours ago, the reply is atomically queued and resumes the exact session.
3. **Composable with any tool**: `git`, `ripgrep`, VS Code, Obsidian, shell scripts, and local HTTP+SSE (`Client Interface v1`) all work natively on the same workspace.
