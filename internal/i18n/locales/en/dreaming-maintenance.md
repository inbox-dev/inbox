Run Dreaming nightly consolidation:
1. `inbox plugin dreaming collect --require-clean --out TASK/scratch/dreaming-batch.json`
2. `inbox plugin dreaming audit-artifacts --out-json TASK/scratch/artifacts-audit.json --out-md TASK/scratch/artifacts-suggestions.md`
3. Consolidate changed topics in `projects/<project>/knowledge/` following `inbox plugin dreaming prompts consolidate-topic` (mark AI-summarized notes as unreviewed by the user).
4. Reconcile `projects/ideas.md` (`ideas list|update|retire|prune`) and refresh progress summaries in `projects/pins.md` (`pins list|update`; never delete or retire pins) following `inbox plugin dreaming prompts maintain-ideas`.
5. Validate with `inbox plugin dreaming validate` and finalize with `inbox plugin dreaming commit --batch-json TASK/scratch/dreaming-batch.json`.
