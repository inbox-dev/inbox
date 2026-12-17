# Dreaming · Trigger Ideas Maintenance Guide

Keep `projects/ideas.md` fresh and accurate without manual cleanup by reconciling active trigger cards against newly closed tasks and updated knowledge pages.

## Workflow

1. Run `inbox plugin dreaming ideas list` to inspect active cards. If `count` is `0`, skip this step.
2. Compare active cards against the tasks in `dreaming-batch.json` and any updated project knowledge pages:
   - **Shipped / completed / superseded / abandoned**: retire the card to `projects/ideas-cold.md`:
     `inbox plugin dreaming ideas retire --id <id> --status graduated` (use `obsolete` if abandoned or `merged` if folded into another card or permanent rule).
   - **Meaningful progress or narrowed scope**: update the card in place while keeping its original `created` and `matched_count`:
     `inbox plugin dreaming ideas update --id <id> --what "<concise updated status>" [--when "<updated trigger>"] [--source "/.inbox/tasks/<task-id>/receipt.md"]`.
   - **No clear evidence**: leave the card untouched; never guess completion.
3. Run `inbox plugin dreaming ideas prune` to retire cards past TTL (60 days) or the active cap (30 cards).

## Guardrails

- Prefer `inbox plugin dreaming ideas update|retire|prune` over hand-editing `projects/ideas.md` or `projects/ideas-cold.md`.
- Only retire a card when closed task receipts or verified knowledge pages show concrete evidence that it is done or obsolete.
