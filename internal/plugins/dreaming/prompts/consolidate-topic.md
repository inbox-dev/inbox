# Dreaming · Narrow-Context Topic Consolidation Guide

Process one project topic at a time. Read only `<project>/README.md`, the single relevant topic page, and the incremental items assigned to that project in `dreaming-batch.json`.

## Allowed Mutations (No Append-Only Logs)

For each candidate task, apply exactly one of the following primitives:

1. **`UPSERT_RULE`**: Overwrite superseded rules in place and delete contradicted statements. Record significant rule transitions as a single dated line in `<project>/changelog.md` with a source link.
2. **`UPSERT_FACT`**: Merge stable technical facts or boundary constraints into the relevant topic page; delete obsolete facts.
3. **`UPDATE_ACTIVE` / `RETIRE_ACTIVE`**: Keep transient in-flight work in `<project>/README.md` (`<= 10` items). Remove items once merged, closed, or inactive past TTL (14 days).
4. **`UPDATE_DUE`**: Track dated follow-up reminders in `due.md`; archive items overdue beyond 7 days.
5. **`SKIP`**: One-off troubleshooting or unconfirmed proposals with no lasting rule or boundary — do not edit knowledge pages; `dreaming commit` records the digest automatically.

## Guardrails

- When updating a topic page, scan the entire page (and `<project>/README.md`) for any workspace/log path, model name, schedule time, or rule contradicted by the new batch and overwrite or delete the stale text in place — never leave old and new facts coexisting on the same page.
- Skip consolidating any task whose actual repository or domain clearly contradicts its recorded project bucket.
- Refresh the page header `Last updated` timestamp only when that page's body actually changes.
- Preserve source links using portable relative paths or `file:///` URIs.
- Never label unconfirmed AI summaries as user-approved decisions.
- Always run `inbox plugin dreaming validate` before `inbox plugin dreaming commit`.
