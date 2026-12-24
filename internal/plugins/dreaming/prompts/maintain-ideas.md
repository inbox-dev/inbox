# Dreaming · Trigger Ideas & Standing Pins Maintenance Guide

Keep `projects/ideas.md` fresh and accurate without manual cleanup, while protecting user-pinned long-term anchors in `projects/pins.md` from automatic removal.

## Workflow

1. **Trigger Ideas (`projects/ideas.md`)**:
   - Run `inbox plugin dreaming ideas list` to inspect active cards. If `count` is `0`, skip idea reconciliation.
   - Compare active cards against the tasks in `dreaming-batch.json` and any updated project knowledge pages:
     - **Shipped / completed / superseded / abandoned**: retire the card to `projects/ideas-cold.md`:
       `inbox plugin dreaming ideas retire --id <id> --status graduated` (use `obsolete` if abandoned or `merged` if folded into another card or permanent rule).
     - **Meaningful progress or narrowed scope**: update the card in place while keeping its original `created` and `matched_count`:
       `inbox plugin dreaming ideas update --id <id> --what "<concise updated status>" [--when "<updated trigger>"] [--source "/.inbox/tasks/<task-id>/receipt.md"]`.
     - **No clear evidence**: leave the card untouched; never guess completion.
   - Run `inbox plugin dreaming ideas prune` to retire idea cards past TTL (60 days) or the active cap (30 cards).

2. **Standing Pins (`projects/pins.md`)**:
   - Run `inbox plugin dreaming pins list` to inspect user-pinned long-term anchors. If `count` is `0`, skip this step.
   - **NEVER delete, retire, or expire any pin** — pins remain active until the user explicitly removes them.
   - Only when closed task receipts show concrete milestone progress on a pinned goal, optionally refresh `--what` in place:
     `inbox plugin dreaming pins update --id <id> --what "<concise updated summary>"`.
   - Do not broaden or shrink `--scope` unless the user explicitly decided a scope change.

## Guardrails

- Prefer `inbox plugin dreaming ideas|pins` subcommands over hand-editing `projects/ideas.md`, `projects/ideas-cold.md`, or `projects/pins.md`.
- Only retire an idea card when closed task receipts or verified knowledge pages show concrete evidence that it is done or obsolete.
